package privatefile

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
)

// systemd LoadCredential can expose mode 0440 on a read-only tmpfs. Its
// group bit is an ACL mask for this unit's UID. Never accept a regular
// group-readable file, an alternate user/group, or a writable mount.
func protectedCredential(f *os.File, info os.FileInfo) bool {
	if f == nil {
		return false
	}
	d := os.Getenv("CREDENTIALS_DIRECTORY")
	if filepath.Dir(d) != "/run/credentials" || filepath.Clean(d) != d || filepath.Dir(f.Name()) != d || filepath.Clean(f.Name()) != f.Name() {
		return false
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 || owner.Gid != 0 {
		return false
	}
	directory, err := os.Lstat(d)
	if err != nil || !directory.IsDir() || directory.Mode().Perm() != 0550 {
		return false
	}
	root, ok := directory.Sys().(*syscall.Stat_t)
	if !ok || root.Uid != 0 || root.Gid != 0 || root.Dev != owner.Dev {
		return false
	}
	var mount syscall.Statfs_t
	const tmpfsMagic = 0x01021994
	const readOnly = 1
	if syscall.Fstatfs(int(f.Fd()), &mount) != nil || mount.Type != tmpfsMagic || mount.Flags&readOnly == 0 {
		return false
	}
	return unitACL(d, 5) && unitACL(f.Name(), 4)
}

func unitACL(path string, perm uint16) bool {
	// Linux POSIX ACL xattrs have a LE version field followed by entries
	// of type, permissions, and id. Require owner and the service only.
	var acl [4 + 5*8]byte
	n, err := syscall.Getxattr(path, "system.posix_acl_access", acl[:])
	return err == nil && n == len(acl) && matchACL(acl[:], perm, uint32(os.Geteuid()))
}

func matchACL(acl []byte, perm uint16, uid uint32) bool {
	le := binary.LittleEndian
	if len(acl) != 4+5*8 || le.Uint32(acl) != 2 {
		return false
	}
	for i, tag := range []uint16{1, 2, 4, 16, 32} {
		entry := acl[4+8*i:]
		access := perm
		id := ^uint32(0)
		if tag == 2 {
			id = uid
		}
		if tag == 4 || tag == 32 {
			access = 0
		}
		if le.Uint16(entry) != tag || le.Uint16(entry[2:]) != access || le.Uint32(entry[4:]) != id {
			return false
		}
	}
	return true
}
