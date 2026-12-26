package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Offline preflight only. Never open a server, create buckets, clean up
// uploads, contact a provider, or print keys, paths, names or message bodies.
type migrationReport struct {
	Ready          bool  `json:"ready"`
	DatabaseBytes  int64 `json:"databaseBytes"`
	Accounts       int   `json:"accounts"`
	Owners         int   `json:"owners"`
	Profiles       int   `json:"profiles"`
	Groups         int   `json:"groups"`
	Messages       int   `json:"messages"`
	LobbyMessages  int   `json:"lobbyMessages"`
	LocalFiles     int   `json:"localFiles"`
	LocalBytes     int64 `json:"localBytes"`
	RemoteFiles    int   `json:"remoteFiles"`
	RemoteBytes    int64 `json:"remoteBytes"`
	PendingUploads int   `json:"pendingUploads"`
	PendingBytes   int64 `json:"pendingBytes"`
	PendingWritten int64 `json:"pendingWritten"`
	PendingDeletes int   `json:"pendingDeletes"`
	DriveJobs      int   `json:"driveJobs"`
	RequiresDrive  bool  `json:"requiresDrive"`
	MissingFiles   int   `json:"missingFiles"`
	MissingBytes   int64 `json:"missingBytes"`
	CountersMatch  bool  `json:"countersMatch"`
	InvalidRecords int   `json:"invalidRecords"`
}

var migrationInvalid = errors.New("migration check failed: check database structure and required local files before cutover")

func openInspection(command string, args []string) (*bolt.DB, string, int64, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("data", "", "existing stopped or snapshot data directory")
	if flags.Parse(args) != nil || flags.NArg() != 0 || !filepath.IsAbs(*dir) {
		return nil, "", 0, errors.New("usage: harmony " + command + " -data ABSOLUTE_DATA_DIRECTORY")
	}
	path := filepath.Join(*dir, "harmony.db")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return nil, "", 0, errors.New("inspection needs an existing, nonempty regular Harmony database")
	}
	db, err := bolt.Open(path, 0, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return nil, "", 0, errors.New("cannot open database read-only: use a stopped service or a consistent snapshot copy")
	}
	return db, *dir, info.Size(), nil
}

func migrationCheck(args []string, output io.Writer) error {
	db, dir, size, err := openInspection("migration-check", args)
	if err != nil {
		return err
	}
	defer db.Close()
	report := migrationReport{DatabaseBytes: size}
	err = db.View(func(tx *bolt.Tx) error {
		// Drain the checker completely. Its diagnostics can contain keys.
		for range tx.Check() {
			report.InvalidRecords++
		}
		if report.InvalidRecords > 0 {
			return migrationInvalid
		}
		for _, required := range []string{meta, accounts, names, conversations, uploads, files} {
			if tx.Bucket([]byte(required)) == nil {
				return migrationInvalid
			}
		}
		if !backupHash(string(tx.Bucket([]byte(meta)).Get([]byte("authSalt")))) {
			return migrationInvalid
		}
		if err := report.inspectMembership(tx); err != nil {
			return err
		}
		return report.inspectFiles(tx, dir)
	})
	if err != nil && report.InvalidRecords == 0 {
		report.InvalidRecords++
	}
	report.Ready = report.Owners == 1 && report.InvalidRecords == 0 && report.CountersMatch && report.MissingFiles == 0
	if err = json.NewEncoder(output).Encode(report); err != nil {
		return errors.New("cannot write migration summary")
	}
	if !report.Ready {
		return migrationInvalid
	}
	return nil
}

// Read only the envelope and attachment references needed for compatibility.
// The credential index must work after the move without a new owner setup.
func (r *migrationReport) inspectMembership(tx *bolt.Tx) error {
	if tx.Bucket([]byte(meta)).Get([]byte("owner")) != nil {
		return migrationInvalid
	}
	if _, err := readInviteBook(tx); err != nil {
		return migrationInvalid
	}
	if err := tx.Bucket([]byte(accounts)).ForEach(func(k, v []byte) error {
		var a account
		if json.Unmarshal(v, &a) != nil || !validID(string(k)) || a.User.ID != string(k) || !key32(a.User.PublicKey) ||
			string(tx.Bucket([]byte(names)).Get([]byte(nameKey(a.User.Name)))) != a.User.ID ||
			!a.User.Revoked && (len(a.Hash) == 0 || !encoded(a.Backup)) {
			return migrationInvalid
		}
		r.Accounts++
		if a.User.Owner && !a.User.Revoked {
			r.Owners++
		}
		if a.User.Profile != "" {
			if tx.Bucket([]byte(profiles)) == nil || !validID(a.User.Profile) || a.User.Revoked {
				return migrationInvalid
			}
			p, err := get[mediaProfile](tx, profiles, a.User.ID)
			if err != nil || p.Revision != a.User.Profile {
				return migrationInvalid
			}
			if p.Avatar == "" && p.Banner == "" {
				if p.Box != "" {
					return migrationInvalid
				}
				return nil // A cleared profile retains a revision.
			}
			if !strings.HasPrefix(p.Box, "p1.") || !encoded(p.Box[3:]) || tx.Bucket([]byte(profileKeys)) == nil ||
				!encrypted(profileWrap(tx, a.User.ID, a.User.ID), 1024) {
				return migrationInvalid
			}
			for slot, fid := range map[string]string{"avatar": p.Avatar, "banner": p.Banner} {
				if fid != "" {
					if _, err := profileFile(tx, files, a.User.ID, slot, fid); err != nil {
						return migrationInvalid
					}
				}
			}
			r.Profiles++
		}
		return nil
	}); err != nil {
		return err
	}
	if groups := tx.Bucket([]byte(groupRecords)); groups != nil {
		if err := groups.ForEach(func(k, v []byte) error {
			var g groupRecord
			if json.Unmarshal(v, &g) != nil || !validGroupID(string(k)) || g.ID != string(k) || len(g.Members) < 3 || len(g.Members) > 4 {
				return migrationInvalid
			}
			for i := 1; i < len(g.Members); i++ {
				if g.Members[i-1] >= g.Members[i] {
					return migrationInvalid
				}
			}
			if _, err := activeRoster(tx, g); err != nil {
				return migrationInvalid
			}
			r.Groups++
			return nil
		}); err != nil {
			return err
		}
	}
	if b := tx.Bucket([]byte(lobbyPosts)); b != nil {
		if err := b.ForEach(func(k, v []byte) error {
			if validateLobbyRecord(tx, string(k), v, b.Sequence()) != nil {
				return migrationInvalid
			}
			r.LobbyMessages++
			return nil
		}); err != nil {
			return err
		}
	}
	chats := tx.Bucket([]byte(conversations))
	return chats.ForEach(func(k, v []byte) error {
		b := chats.Bucket(k)
		if b == nil || validGroupID(string(k)) && tx.Bucket([]byte(groupRecords)) == nil {
			return migrationInvalid
		}
		readers, err := backupReaders(tx, string(k))
		if err != nil {
			return migrationInvalid
		}
		for _, uid := range readers {
			if tx.Bucket([]byte(accounts)).Get([]byte(uid)) == nil {
				return migrationInvalid
			}
		}
		return b.ForEach(func(key, raw []byte) error {
			// Deliberately omit Text. No decryption or message export.
			var m struct {
				ID, From, To string
				File         *attachment
			}
			if json.Unmarshal(raw, &m) != nil || m.ID != string(key) || !validID(m.ID) ||
				!slices.Contains(readers, m.From) || string(conversationKey(m.From, m.To)) != string(k) {
				return migrationInvalid
			}
			if m.File != nil {
				f, err := get[fileEntry](tx, files, m.File.ID)
				if err != nil || f.File != *m.File || f.From != m.From || f.To != m.To || f.Profile != "" {
					return migrationInvalid
				}
			}
			r.Messages++
			return nil
		})
	})
}

func (r *migrationReport) inspectFiles(tx *bolt.Tx, dir string) error {
	if info, err := os.Lstat(filepath.Join(dir, "files")); err == nil && !info.IsDir() || err != nil && !os.IsNotExist(err) {
		return migrationInvalid
	}
	if q := tx.Bucket([]byte(driveQueue)); q != nil {
		r.DriveJobs = q.Stats().KeyN
	}
	locations := tx.Bucket([]byte(driveLocations))
	if locations != nil && locations.Stats().KeyN > 0 {
		r.RequiresDrive = true
		root, err := get[string](tx, meta, "driveRoot")
		if err != nil || len(root) > 256 || !encoded(root) {
			return migrationInvalid
		}
		if err = locations.ForEach(func(k, v []byte) error {
			var ref driveRef
			if !validID(string(k)) || json.Unmarshal(v, &ref) != nil || !encoded(ref.ID) || len(ref.ID) > 256 || ref.Hash != "" && !validBackupRef(ref) {
				return migrationInvalid
			}
			trash := tx.Bucket([]byte(garbage))
			if tx.Bucket([]byte(files)).Get(k) == nil && (trash == nil || trash.Get(k) == nil) {
				return migrationInvalid
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var total int64
	for _, name := range []string{files, uploads, garbage} {
		b := tx.Bucket([]byte(name))
		if b == nil {
			continue
		} // Optional buckets are created on first upgrade.
		if err := b.ForEach(func(k, v []byte) error {
			fid := string(k)
			if !validID(fid) {
				return migrationInvalid
			}
			if name == garbage {
				var n int64
				if json.Unmarshal(v, &n) != nil || n <= 0 || n > maxFile {
					return migrationInvalid
				}
				total += n
				r.PendingDeletes++
				return nil
			}
			var f fileEntry
			if json.Unmarshal(v, &f) != nil || f.File.ID != fid || f.File.Size <= 16 || f.File.Size > maxFile || f.Offset < 0 || f.Offset > f.File.Size {
				return migrationInvalid
			}
			total += f.File.Size
			if name == uploads {
				r.PendingUploads++
				r.PendingBytes += f.File.Size
				r.PendingWritten += f.Offset
			} else {
				if f.Offset != f.File.Size {
					return migrationInvalid
				}
				if locations != nil && locations.Get(k) != nil {
					ref, err := get[driveRef](tx, driveLocations, fid)
					if err != nil {
						return err
					}
					if ref.Hash != "" {
						r.RemoteFiles++
						r.RemoteBytes += f.File.Size
						return nil
					}
				}
				r.LocalFiles++
				r.LocalBytes += f.File.Size
			}
			// A pending upload may contain an uncommitted tail after a
			// crash. Preserve it exactly; only the committed cursor matters.
			info, err := os.Lstat(filepath.Join(dir, "files", fid+".bin"))
			switch {
			case err != nil || !info.Mode().IsRegular():
				r.MissingFiles++
				r.MissingBytes += f.Offset
			case info.Size() < f.Offset:
				r.MissingFiles++
				r.MissingBytes += f.Offset - info.Size()
			case info.Size() > f.File.Size:
				r.InvalidRecords++
			}
			return nil
		}); err != nil {
			return err
		}
	}
	n, err := metaBytes(tx, "bytes")
	r.CountersMatch = err == nil && n == total
	return err
}
