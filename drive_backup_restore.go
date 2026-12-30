package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/yandleyick/harmony/driveapi"
	bolt "go.etcd.io/bbolt"
)

// Restores never write to cloud storage. Only Stat is needed for remote
// attachments. An operator can provide an offline copy of encrypted originals.
type backupStat interface {
	Stat(context.Context, string) (int64, string, error)
}

func restoreDrive(ctx context.Context, encryptedPath, destDir, agePath, identityPath string, dst driveStore, localFiles ...string) error {
	return restoreSnapshot(ctx, encryptedPath, destDir, agePath, identityPath, dst, false, localFiles...)
}
func restoreDriveSalvage(ctx context.Context, encryptedPath, destDir, agePath, identityPath string, dst driveStore, localFiles ...string) error {
	return restoreSnapshot(ctx, encryptedPath, destDir, agePath, identityPath, dst, true, localFiles...)
}

type backupRestore struct {
	ctx                        context.Context
	remote                     backupStat
	local, output              *os.Root
	salvage                    bool
	lostMessages, lostProfiles int
	used                       int64
	owners                     int
	phase                      int
	policies                   bool
	driveRoot                  string
	profileOwner               string
	skipProfile                bool
	chat, previous             string
	members                    []string
	states                     []summary
}

// The destination directory is claimed exclusively, including for retries.
// The sanitized bbolt database is the output itself. No plaintext export,
// staging database or old directory is opened for writing.
func restoreSnapshot(ctx context.Context, encryptedPath, destDir, agePath, identityPath string, dst backupStat, salvage bool, originals ...string) error {
	if len(originals) > 1 || identityPath == "" || identityPath == "-" || !(filepath.IsAbs(agePath) || agePath == "age") {
		return backupPathError
	}
	var err error
	destDir, err = filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err = backupPathCheck(filepath.Dir(destDir)); err != nil {
		return err
	}
	if _, err = os.Lstat(destDir); !errors.Is(err, os.ErrNotExist) {
		return errors.New("restore requires a new, nonexistent destination directory")
	}
	encryptedPath, err = filepath.Abs(encryptedPath)
	if err != nil {
		return err
	}
	if err = backupPathCheck(filepath.Dir(encryptedPath)); err != nil {
		return err
	}
	src, err := os.OpenRoot(filepath.Dir(encryptedPath))
	if err != nil {
		return err
	}
	defer src.Close()
	archive, info, err := backupRegular(src, filepath.Base(encryptedPath))
	if err != nil {
		return err
	}
	defer archive.Close()
	sum, err := checkBackupFile(ctx, archive, info.Size())
	if err != nil {
		return err
	}
	if !backupObject(driveapi.Object{ID: info.Name(), Name: info.Name(), SHA256: sum, Size: info.Size()}) {
		return errors.New("unexpected backup name or SHA-256 mismatch")
	}
	if _, err = archive.Seek(0, io.SeekStart); err != nil {
		return err
	}

	restore := &backupRestore{ctx: ctx, remote: dst, salvage: salvage}
	if len(originals) == 1 && originals[0] != "" {
		dir, err := filepath.Abs(originals[0])
		if err != nil {
			return err
		}
		if err = backupPathCheck(dir); err != nil {
			return err
		}
		restore.local, err = os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer restore.local.Close()
	}
	if err = os.Mkdir(destDir, 0700); err != nil {
		return fmt.Errorf("create fresh destination: %w", err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(destDir)
		}
	}()
	root, err := os.OpenRoot(destDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.Mkdir("files", 0700); err != nil {
		return err
	}
	defer func() {
		if !complete {
			_ = root.Remove("harmony.db")
			_ = root.RemoveAll("files")
		}
	}()
	restore.output, err = root.OpenRoot("files")
	if err != nil {
		return err
	}
	defer restore.output.Close()
	db, err := bolt.Open(filepath.Join(destDir, "harmony.db"), 0600, &bolt.Options{
		OpenFile: func(_ string, flags int, perms os.FileMode) (*os.File, error) {
			return root.OpenFile("harmony.db", flags|os.O_EXCL, perms)
		},
		NoSync: true,
	})
	if err != nil {
		return err
	}
	err = restore.decrypt(db, archive, agePath, identityPath)
	if err == nil {
		err = db.Sync()
	}
	closeErr := db.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	complete = true
	if restore.lostProfiles+restore.lostMessages > 0 {
		log.Printf("SALVAGE: skipped %d messages and %d profiles with missing encrypted originals", restore.lostMessages, restore.lostProfiles)
	}
	return nil
}

func (r *backupRestore) decrypt(db *bolt.DB, in *os.File, age, identity string) error {
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	cmd := backupAge(ctx, age, "--decrypt", "--identity", identity)
	cmd.Stdin = in
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		out.Close()
		return fmt.Errorf("start age: %w", err)
	}
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 32<<10), 512<<10)
	err = r.readSnapshot(db, scan)
	if err != nil {
		cancel()
	}
	_ = out.Close()
	waitErr := cmd.Wait()
	if r.ctx.Err() != nil {
		return r.ctx.Err()
	}
	if err != nil && !errors.Is(err, backupInvalid) {
		return err
	}
	if waitErr != nil {
		return errors.New("age could not authenticate the entire backup, check the identity and encrypted file")
	}
	return err
}

var missingOriginal = errors.New("encrypted attachment missing, supply its original files directory or choose explicit salvage")

// Resolve every file in a record before copying either half of a profile.
// A network error, changed checksum or truncated file is never a salvage case.
func (r *backupRestore) restoreLinks(tx *bolt.Tx, links []backupLink) error {
	var sources [2]*os.File
	if len(links) > len(sources) {
		return backupInvalid
	}
	absent := false
	for i, link := range links {
		entry, ref := link.File, link.Remote
		fid, size := entry.File.ID, entry.File.Size
		if !validID(fid) || size <= 16 || size > maxFile || size != entry.Offset || tx.Bucket([]byte(files)).Get([]byte(fid)) != nil {
			return backupInvalid
		}
		if ref != nil {
			if !validBackupRef(*ref) {
				return backupInvalid
			}
			if r.remote != nil {
				n, sum, err := r.remote.Stat(r.ctx, ref.ID)
				if err == nil {
					if n != size || sum != ref.Hash {
						return errors.New("remote attachment checksum or size mismatch")
					}
					continue
				}
				if !errors.Is(err, driveapi.ErrNotFound) {
					return fmt.Errorf("check remote attachment: %w", err)
				}
			}
		}
		if r.local == nil {
			absent = true
			continue
		}
		src, info, err := backupRegular(r.local, fid+".bin")
		if errors.Is(err, os.ErrNotExist) {
			absent = true
			continue
		}
		if err != nil {
			return err
		}
		defer src.Close()
		if info.Size() != size {
			return errors.New("local attachment size mismatch")
		}
		sources[i] = src
	}
	if absent {
		return missingOriginal
	}
	for i, link := range links {
		entry := link.File
		fid := entry.File.ID
		// The archive budget applies to the metadata stream. A small database
		// can reference many terabytes of independently hosted ciphertext.
		if entry.File.Size > math.MaxInt64-r.used {
			return backupInvalid
		}
		if src := sources[i]; src != nil {
			dst, err := r.output.OpenFile(fid+".bin", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			hash := sha256.New()
			n, err := io.Copy(io.MultiWriter(dst, hash), backupReader{r.ctx, io.LimitReader(src, entry.File.Size+1)})
			if err == nil {
				err = dst.Sync()
			}
			closeErr := dst.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			if n != entry.File.Size || link.Remote != nil && hex.EncodeToString(hash.Sum(nil)) != link.Remote.Hash {
				return errors.New("local attachment checksum or size mismatch")
			}
		} else if err := put(tx, driveLocations, fid, *link.Remote); err != nil {
			return err
		}
		if err := put(tx, files, fid, entry); err != nil {
			return err
		}
		r.used += entry.File.Size
	}
	return nil
}

func (r *backupRestore) readSnapshot(db *bolt.DB, scan *bufio.Scanner) error {
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{meta, accounts, names, sessions, invites, conversations, summaries, uploads, files, garbage, profiles, profileKeys, groupRecords, groupSets, groupRoster, groupTransfers, driveLocations, blocks} {
			if _, err := tx.CreateBucket([]byte(name)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	// Commit bounded batches to keep the import independent of DB size.
	// No server is running on this private, exclusively created directory.
	for scan.Scan() {
		if err := db.Update(func(tx *bolt.Tx) error {
			n := 0
			for {
				if err := r.ctx.Err(); err != nil {
					return err
				}
				data := scan.Bytes()
				if err := r.apply(tx, data); err != nil {
					return err
				}
				n += len(data)
				if n >= 1<<20 || !scan.Scan() {
					return nil
				}
			}
		}); err != nil {
			return err
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if r.phase != snapshotDone {
		return backupInvalid
	}
	return nil
}

const (
	snapshotAccounts = 1 + iota
	snapshotGroups
	snapshotBlocks
	snapshotProfiles
	snapshotLobby
	snapshotChats
	snapshotDone
)

// Temporarily banned accounts still own their read cursors and profile keys.
// A restore must preserve them until the administrator lifts the ban.
func backupMember(tx *bolt.Tx, uid string) bool {
	a, err := get[account](tx, accounts, uid)
	return err == nil && !a.User.Revoked
}

func (r *backupRestore) apply(tx *bolt.Tx, line []byte) error {
	var row backupRecord
	if err := json.Unmarshal(line, &row); err != nil {
		return backupInvalid
	}
	if r.phase == 0 {
		if !backupHash(row.Key) {
			return backupInvalid
		}
		r.policies = row.Kind == policyBackupVersion
		if !r.policies && row.Kind != backupVersion && row.Kind != publicBackupVersion {
			return backupInvalid
		}
		if row.Kind == backupVersion && row.Enrollment != "" || row.Kind == publicBackupVersion && row.Enrollment == "" {
			return backupInvalid
		}
		if row.Enrollment != "" {
			if row.Enrollment != enrollmentOpen && row.Enrollment != enrollmentPaused {
				return backupInvalid
			}
			if err := tx.Bucket([]byte(meta)).Put([]byte(enrollmentKey), []byte(row.Enrollment)); err != nil {
				return err
			}
		}
		if row.DriveRoot != "" && (len(row.DriveRoot) > 256 || !encoded(row.DriveRoot)) {
			return backupInvalid
		}
		r.driveRoot = row.DriveRoot
		r.phase = snapshotAccounts
		return tx.Bucket([]byte(meta)).Put([]byte("authSalt"), []byte(row.Key))
	}
	if r.phase == snapshotDone {
		return backupInvalid
	}
	switch row.Kind {
	case "account":
		var a account
		if r.phase != snapshotAccounts || json.Unmarshal(row.Body, &a) != nil || !validID(row.Key) || a.User.ID != row.Key ||
			!key32(a.User.PublicKey) || a.User.Name == "" || a.User.Owner && a.User.Revoked || tx.Bucket([]byte(accounts)).Get([]byte(row.Key)) != nil {
			return backupInvalid
		}
		restricted := a.Banned || a.Muted || a.Deafened
		if a.User.Admin || a.User.Banned || a.User.ServerMuted || a.User.ServerDeafened ||
			(a.Admin || restricted) && (!r.policies || a.User.Revoked) ||
			restricted && (a.Admin || a.User.Owner) {
			return backupInvalid
		}
		if a.User.Revoked {
			a.Hash = nil
			a.Backup = ""
			a.User.Profile = ""
		} else if len(a.Hash) == 0 || !encoded(a.Backup) {
			return backupInvalid
		}
		a.User.Online = false
		if a.User.Owner {
			r.owners++
		}
		key := []byte(nameKey(a.User.Name))
		namesB := tx.Bucket([]byte(names))
		if namesB.Get(key) != nil {
			return backupInvalid
		}
		if err := namesB.Put(key, []byte(row.Key)); err != nil {
			return err
		}
		return put(tx, accounts, row.Key, a)
	case "group":
		var g groupRecord
		if r.phase > snapshotGroups || json.Unmarshal(row.Body, &g) != nil || !validGroupID(g.ID) || g.ID != row.Key ||
			len(g.Members) < 3 || len(g.Members) > 4 || !slices.IsSorted(g.Members) || tx.Bucket([]byte(groupRecords)).Get([]byte(g.ID)) != nil {
			return backupInvalid
		}
		r.phase = snapshotGroups
		for i, uid := range g.Members {
			if !validID(uid) || i > 0 && g.Members[i-1] == uid || tx.Bucket([]byte(accounts)).Get([]byte(uid)) == nil {
				return backupInvalid
			}
			if err := tx.Bucket([]byte(groupRoster)).Put([]byte(uid+g.ID), []byte{1}); err != nil {
				return err
			}
		}
		set := []byte(strings.Join(g.Members, ""))
		if tx.Bucket([]byte(groupSets)).Get(set) != nil {
			return backupInvalid
		}
		if err := tx.Bucket([]byte(groupSets)).Put(set, []byte(g.ID)); err != nil {
			return err
		}
		return put(tx, groupRecords, g.ID, g)
	case "block":
		b := tx.Bucket([]byte(blocks))
		if !r.policies || r.phase > snapshotBlocks || !validBackupBlock(tx, row.Key) || b.Get([]byte(row.Key)) != nil {
			return backupInvalid
		}
		r.phase = snapshotBlocks
		return b.Put([]byte(row.Key), []byte{1})
	case "profile":
		if r.phase > snapshotProfiles {
			return backupInvalid
		}
		r.phase = snapshotProfiles
		return r.restoreProfile(tx, row)
	case "grant":
		if r.phase != snapshotProfiles || r.profileOwner == "" || !backupMember(tx, row.Key) || !encrypted(row.Wrap, 1024) {
			return backupInvalid
		}
		if r.skipProfile {
			return nil
		}
		grants, err := tx.Bucket([]byte(profileKeys)).CreateBucketIfNotExists([]byte(r.profileOwner))
		if err != nil {
			return err
		}
		return grants.Put([]byte(row.Key), []byte(row.Wrap))
	case "lobby":
		if r.phase >= snapshotLobby || r.owners != 1 || row.Sequence == ^uint64(0) {
			return backupInvalid
		}
		b, err := tx.CreateBucket([]byte(lobbyPosts))
		if err != nil {
			return err
		}
		r.phase = snapshotLobby
		r.previous = ""
		return b.SetSequence(row.Sequence)
	case "lobby-post":
		b := tx.Bucket([]byte(lobbyPosts))
		if r.phase != snapshotLobby || b == nil || row.Key <= r.previous || validateLobbyRecord(tx, row.Key, row.Body, b.Sequence()) != nil {
			return backupInvalid
		}
		r.previous = row.Key
		return b.Put([]byte(row.Key), row.Body)
	case "chat", "end":
		if r.owners != 1 {
			return backupInvalid
		}
		if r.phase == snapshotChats {
			for i, uid := range r.members {
				if !backupMember(tx, uid) {
					continue
				}
				if err := put(tx, summaries, uid+backupPeer(r.chat, r.members, i), r.states[i]); err != nil {
					return err
				}
			}
		}
		if row.Kind == "end" {
			if _, err := readInviteBook(tx); err != nil {
				return backupInvalid
			}
			r.phase = snapshotDone
			// Keep the original Drive identity only while remote links exist.
			// Restoring from a complete offline copy leaves a local-only DB.
			if key, _ := tx.Bucket([]byte(driveLocations)).Cursor().First(); key != nil {
				if r.driveRoot == "" {
					return backupInvalid
				}
				if err := put(tx, meta, "driveRoot", r.driveRoot); err != nil {
					return err
				}
			}
			return put(tx, meta, "bytes", r.used)
		}
		r.phase = snapshotChats
		members, err := backupReaders(tx, row.Key)
		if err != nil || len(members) != len(row.Read) {
			return backupInvalid
		}
		r.chat, r.previous, r.members = row.Key, "", members
		r.states = make([]summary, len(members))
		for i, uid := range members {
			if tx.Bucket([]byte(accounts)).Get([]byte(uid)) == nil || row.Read[i] != "" && !validID(row.Read[i]) {
				return backupInvalid
			}
			r.states[i].Read = row.Read[i]
		}
		b, err := tx.Bucket([]byte(conversations)).CreateBucket([]byte(row.Key))
		if err != nil {
			return err
		}
		return b.SetSequence(row.Sequence)
	case "message":
		if r.phase != snapshotChats {
			return backupInvalid
		}
		return r.restoreMessage(tx, row)
	default:
		return backupInvalid
	}
}

func (r *backupRestore) restoreProfile(tx *bolt.Tx, row backupRecord) error {
	var p mediaProfile
	a, err := get[account](tx, accounts, row.Key)
	if err != nil || a.User.Revoked || json.Unmarshal(row.Body, &p) != nil || !validID(p.Revision) || p.Revision != a.User.Profile ||
		tx.Bucket([]byte(profiles)).Get([]byte(row.Key)) != nil {
		return backupInvalid
	}
	r.profileOwner, r.skipProfile = "", false
	index := 0
	for _, slot := range []struct{ name, id string }{{"avatar", p.Avatar}, {"banner", p.Banner}} {
		if slot.id == "" {
			continue
		}
		if index >= len(row.Links) {
			return backupInvalid
		}
		f := row.Links[index].File
		if f.File.ID != slot.id || f.From != row.Key || f.To != "" || f.Profile != slot.name || f.Audience != "" {
			return backupInvalid
		}
		index++
	}
	if index != len(row.Links) || index > 0 && (p.Avatar == p.Banner || len(p.Box) > maxProfileBox || !strings.HasPrefix(p.Box, "p1.") || !encoded(p.Box[3:])) || index == 0 && p.Box != "" {
		return backupInvalid
	}
	if p.Box != "" {
		r.profileOwner = row.Key
	}
	if err := r.restoreLinks(tx, row.Links); err != nil {
		if !r.salvage || !errors.Is(err, missingOriginal) {
			return err
		}
		// The profile envelope authenticates both slots together.
		r.skipProfile = true
		r.lostProfiles++
		a.User.Profile = ""
		return put(tx, accounts, row.Key, a)
	}
	return put(tx, profiles, row.Key, p)
}

func (r *backupRestore) restoreMessage(tx *bolt.Tx, row backupRecord) error {
	var m message
	if json.Unmarshal(row.Body, &m) != nil || !validID(m.ID) || m.ID <= r.previous || !slices.Contains(r.members, m.From) ||
		string(conversationKey(m.From, m.To)) != r.chat {
		return backupInvalid
	}
	if m.Audience != "" && (!r.policies || !validGroupID(m.To)) {
		return backupInvalid
	}
	if r.policies && validGroupID(m.To) {
		recipients, err := groupEnvelopeRecipients(m.Text)
		if err != nil || !slices.Contains(recipients, m.From) {
			return backupInvalid
		}
		for _, uid := range recipients {
			if !slices.Contains(r.members, uid) {
				return backupInvalid
			}
		}
		if m.Audience != audienceForGroup(tx, m.To, recipients) {
			// Pre-0.4 posts can omit permanently revoked members, but
			// never a member who could sign in again after an unban.
			if m.Audience != "" {
				return backupInvalid
			}
			for _, uid := range r.members {
				if !slices.Contains(recipients, uid) && backupMember(tx, uid) {
					return backupInvalid
				}
			}
		}
	}
	b := tx.Bucket([]byte(conversations)).Bucket([]byte(r.chat))
	seq, err := strconv.ParseUint(m.ID[:16], 16, 64)
	if err != nil || seq == 0 || seq > b.Sequence() {
		return backupInvalid
	}
	r.previous = m.ID
	if m.File != nil {
		if len(row.Links) != 1 {
			return backupInvalid
		}
		f := row.Links[0].File
		if f.File != *m.File || f.From != m.From || f.To != m.To || f.Profile != "" || f.Audience != m.Audience {
			return backupInvalid
		}
		if err := r.restoreLinks(tx, row.Links); err != nil {
			if !r.salvage || !errors.Is(err, missingOriginal) {
				return err
			}
			r.lostMessages++
			return nil
		}
	} else if len(row.Links) != 0 {
		return backupInvalid
	}
	for i, uid := range r.members {
		if hiddenGroupPost(tx, uid, &m) {
			continue
		}
		r.states[i].Last = &m
		if uid != m.From && m.ID > r.states[i].Read {
			r.states[i].Unread++
		}
	}
	return b.Put([]byte(m.ID), row.Body)
}
