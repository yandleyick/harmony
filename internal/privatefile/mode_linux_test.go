package privatefile

import (
	"encoding/binary"
	"testing"
)

// Construct Linux POSIX access ACLs in memory. This needs no real service
// account, privileged mount, systemd instance or installed ACL tools.
func TestUnitACL(t *testing.T) {
	const uid, unset = uint32(1001), ^uint32(0)
	entry := func(tag, mask uint16, id uint32) []byte {
		b := binary.LittleEndian.AppendUint16(nil, tag)
		b = binary.LittleEndian.AppendUint16(b, mask)
		return binary.LittleEndian.AppendUint32(b, id)
	}
	for _, perm := range []uint16{4, 5} { // file, directory
		acl := func(entries ...[]byte) []byte {
			b := binary.LittleEndian.AppendUint32(nil, 2)
			b = append(b, entry(1, perm, unset)...)
			for _, item := range entries {
				b = append(b, item...)
			}
			b = append(b, entry(16, perm, unset)...)
			return append(b, entry(32, 0, unset)...)
		}
		user, group := entry(2, perm, uid), entry(4, 0, unset)
		valid := acl(user, group)
		if !matchACL(valid, perm, uid) {
			t.Fatalf("valid unit ACL rejected for permissions %o", perm)
		}
		for name, bad := range map[string][]byte{
			"extra user":        acl(user, entry(2, perm, uid+1), group),
			"wrong user":        acl(entry(2, perm, uid+1), group),
			"extra group":       acl(user, group, entry(8, perm, uid)),
			"named group":       acl(user, entry(8, 0, uid)),
			"wrong group ID":    acl(user, entry(4, 0, uid)),
			"group read access": acl(user, entry(4, 4, unset)),
			"user write access": acl(entry(2, 6, uid), group),
			"missing entry":     valid[:len(valid)-8],
			"truncated":         valid[:3],
		} {
			if matchACL(bad, perm, uid) {
				t.Errorf("accepted %s with permissions %o", name, perm)
			}
		}
	}
}
