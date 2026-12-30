package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	bolt "go.etcd.io/bbolt"
)

// A logical export avoids copying free bbolt pages, deleted records, live
// sessions, invites, owner setup, staging jobs, credentials or stale indexes.
// One record at a time is passed directly from this read transaction to age.
type backupRecord struct {
	Kind       string          `json:"kind"`
	Key        string          `json:"key,omitempty"`
	DriveRoot  string          `json:"driveRoot,omitempty"`
	Enrollment string          `json:"enrollment,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
	Links      []backupLink    `json:"files,omitempty"`
	Sequence   uint64          `json:"sequence,omitempty"`
	Read       []string        `json:"read,omitempty"`
	Wrap       string          `json:"wrap,omitempty"`
}
type backupLink struct {
	File   fileEntry
	Remote *driveRef `json:",omitempty"`
}

const backupVersion = "harmony-snapshot-v1"

// Older readers lack public account provenance and the saved pause switch.
// Give public snapshots a distinct header so those readers reject them.
const publicBackupVersion = "harmony-snapshot-v2"

// Pre-0.4 readers must reject a restore rather than silently dropping bans,
// voice restrictions, blocks, or the audience of a post sent during a ban.
const policyBackupVersion = "harmony-snapshot-v3"

var errBackupPending = errors.New("backup waiting for published files to finish synchronization")

func validBackupBlock(tx *bolt.Tx, key string) bool {
	if len(key) != 64 || key[:32] == key[32:] || !validID(key[:32]) || !validID(key[32:]) {
		return false
	}
	people := tx.Bucket([]byte(accounts))
	return people.Get([]byte(key[:32])) != nil && people.Get([]byte(key[32:])) != nil
}

func backupReaders(tx *bolt.Tx, key string) ([]string, error) {
	if validGroupID(key) {
		group, err := get[groupRecord](tx, groupRecords, key)
		if err != nil {
			return nil, err
		}
		return group.Members, nil
	}
	if len(key) != 64 || !validID(key[:32]) || !validID(key[32:]) || key[:32] >= key[32:] {
		return nil, backupInvalid
	}
	return []string{key[:32], key[32:]}, nil
}
func backupPeer(key string, members []string, i int) string {
	if validGroupID(key) {
		return key
	}
	return members[1-i]
}
func validBackupRef(ref driveRef) bool {
	return len(ref.ID) <= 256 && encoded(ref.ID) && backupHash(ref.Hash)
}

func (s *server) snapshotLink(tx *bolt.Tx, fid, owner, peer, slot string) (backupLink, error) {
	var link backupLink
	if !validID(fid) {
		return link, backupInvalid
	}
	entry, err := get[fileEntry](tx, files, fid)
	if err != nil || entry.File.ID != fid || entry.From != owner || entry.To != peer || entry.Profile != slot ||
		entry.File.Size <= 16 || entry.File.Size > maxFile || entry.File.Size != entry.Offset {
		return link, backupInvalid
	}
	link.File = entry
	if tx.Bucket([]byte(driveLocations)) != nil {
		ref, err := get[driveRef](tx, driveLocations, fid)
		if err != nil && !errors.Is(err, missing) {
			return link, err
		}
		if ref.Hash != "" {
			if !validBackupRef(ref) {
				return link, backupInvalid
			}
			link.Remote = &ref
			return link, nil
		}
	}
	// A cloud worker could evict this local original as soon as the snapshot
	// finishes. Require its verified remote mapping in this same transaction.
	if s.driveEnabled() {
		return link, errBackupPending
	}
	info, err := os.Lstat(s.filePath(fid))
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.File.Size {
		return link, errors.New("published media has no committed remote mapping or matching local ciphertext, retry after synchronization")
	}
	return link, nil
}

func (s *server) writeBackup(ctx context.Context, tx *bolt.Tx, out io.Writer) error {
	settings := tx.Bucket([]byte(meta))
	if settings.Get([]byte("owner")) != nil {
		return errors.New("finish owner registration before taking a backup")
	}
	salt := string(settings.Get([]byte("authSalt")))
	if !backupHash(salt) {
		return backupInvalid
	}
	root, err := get[string](tx, meta, "driveRoot")
	if err != nil && err != missing {
		return err
	}
	if err == nil && (len(root) > 256 || !encoded(root)) {
		return backupInvalid
	}
	if root == "" && s.driveEnabled() {
		return errBackupPending
	}
	enc := json.NewEncoder(out)
	emit := func(row backupRecord) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return enc.Encode(row)
	}
	header := backupRecord{Kind: policyBackupVersion, Key: salt, DriveRoot: root}
	if settings.Get([]byte(enrollmentKey)) != nil {
		book, err := readInviteBook(tx)
		if err != nil || book.owner == "" {
			return backupInvalid
		}
		header.Enrollment = book.enrollment
	}
	if err := emit(header); err != nil {
		return err
	}
	for _, b := range []struct{ bucket, kind string }{{accounts, "account"}, {groupRecords, "group"}} {
		if err := tx.Bucket([]byte(b.bucket)).ForEach(func(k, v []byte) error {
			return emit(backupRecord{Kind: b.kind, Key: string(k), Body: v})
		}); err != nil {
			return err
		}
	}
	if err := tx.Bucket([]byte(blocks)).ForEach(func(k, v []byte) error {
		if len(v) != 1 || v[0] != 1 || !validBackupBlock(tx, string(k)) {
			return backupInvalid
		}
		return emit(backupRecord{Kind: "block", Key: string(k)})
	}); err != nil {
		return err
	}
	if err := tx.Bucket([]byte(profiles)).ForEach(func(k, v []byte) error {
		var p mediaProfile
		if err := json.Unmarshal(v, &p); err != nil {
			return err
		}
		row := backupRecord{Kind: "profile", Key: string(k), Body: v}
		for _, slot := range []struct{ name, id string }{{"avatar", p.Avatar}, {"banner", p.Banner}} {
			if slot.id == "" {
				continue
			}
			media, err := s.snapshotLink(tx, slot.id, row.Key, "", slot.name)
			if err != nil {
				return err
			}
			row.Links = append(row.Links, media)
		}
		if err := emit(row); err != nil {
			return err
		}
		if p.Box == "" {
			return nil
		}
		grants := tx.Bucket([]byte(profileKeys)).Bucket(k)
		if grants == nil || grants.Get(k) == nil {
			return backupInvalid
		}
		return grants.ForEach(func(reader, wrap []byte) error {
			return emit(backupRecord{Kind: "grant", Key: string(reader), Wrap: string(wrap)})
		})
	}); err != nil {
		return err
	}
	if err := exportLobby(tx, emit); err != nil {
		return err
	}
	chats := tx.Bucket([]byte(conversations))
	if err := chats.ForEach(func(k, v []byte) error {
		b := chats.Bucket(k)
		if b == nil {
			return backupInvalid
		}
		key := string(k)
		members, err := backupReaders(tx, key)
		if err != nil {
			return err
		}
		row := backupRecord{Kind: "chat", Key: key, Sequence: b.Sequence()}
		for i, uid := range members {
			state, err := loadSummary(tx, uid, backupPeer(key, members, i))
			if err != nil {
				return err
			}
			row.Read = append(row.Read, state.Read)
		}
		if err := emit(row); err != nil {
			return err
		}
		return b.ForEach(func(mid, data []byte) error {
			var m message
			if err := json.Unmarshal(data, &m); err != nil || m.ID != string(mid) {
				return backupInvalid
			}
			row := backupRecord{Kind: "message", Body: data}
			if m.File != nil {
				media, err := s.snapshotLink(tx, m.File.ID, m.From, m.To, "")
				if err != nil {
					return err
				}
				if media.File.File != *m.File || media.File.Audience != m.Audience {
					return backupInvalid
				}
				row.Links = []backupLink{media}
			}
			return emit(row)
		})
	}); err != nil {
		return err
	}
	return emit(backupRecord{Kind: "end"})
}
