package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func migrationFixtureEdit(t *testing.T, dir string, edit func(*bolt.Tx) error) {
	t.Helper()
	db, err := bolt.Open(filepath.Join(dir, "harmony.db"), 0600, nil)
	check(t, err)
	defer db.Close()
	check(t, db.Update(edit))
}

func migrationSummary(t *testing.T, dir string, ready bool, private ...string) migrationReport {
	t.Helper()
	db := filepath.Join(dir, "harmony.db")
	before, err := os.ReadFile(db)
	check(t, err)
	var out bytes.Buffer
	err = migrationCheck([]string{"-data", dir}, &out)
	if ready && err != nil || !ready && !errors.Is(err, migrationInvalid) {
		t.Fatalf("unexpected preflight response %v, %s", err, out.String())
	}
	for _, needle := range append(private, "Alice", "Bob", "Eve", "h1.", "g1.", "p1.", dir) {
		if needle != "" && (strings.Contains(out.String(), needle) || err != nil && strings.Contains(err.Error(), needle)) {
			t.Fatal("preflight disclosed a private value")
		}
	}
	var report migrationReport
	check(t, json.Unmarshal(out.Bytes(), &report))
	if report.Ready != ready || report.DatabaseBytes != int64(len(before)) {
		t.Fatalf("unexpected migration status %+v", report)
	}
	after, err := os.ReadFile(db)
	check(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("read-only migration check changed the database")
	}
	return report
}

func TestMigrationPreDriveReadOnlyAndUpgrade(t *testing.T) {
	dir := t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	a, b, c := f.friends(t)
	g := f.chatGroup(t, a, b, c)
	chat := sealedCloudBytes(80)
	dm := f.publishDM(t, a, b, f.stageChat(t, a, b.uid, chat, len(chat)))
	group := f.groupPost(t, b, g, "synthetic", "")
	avatar := f.profileUpload(t, b, "avatar", sealedCloudBytes(64))
	p := f.writeProfile(t, b, editProfile("", avatar, "", a, b, c))
	f.writeProfile(t, a, editProfile("", "", ""))
	pending := f.stageChat(t, a, b.uid, sealedCloudBytes(100), 31)
	pendingPath := f.app.filePath(pending)
	me := f.me(t, a)
	f.stop()

	// Recreate a pre-Drive schema in this isolated synthetic fixture. The
	// preflight may not create missing buckets, truncate tails or prune files.
	migrationFixtureEdit(t, dir, func(tx *bolt.Tx) error {
		for _, name := range []string{driveQueue, driveLocations, driveClass} {
			if err := tx.DeleteBucket([]byte(name)); err != nil {
				return err
			}
		}
		return nil
	})
	tail, err := os.OpenFile(pendingPath, os.O_APPEND|os.O_WRONLY, 0600)
	check(t, err)
	_, err = tail.Write([]byte("extra"))
	check(t, err)
	check(t, tail.Close())
	report := migrationSummary(t, dir, true, a.uid, a.cookie.Value, me.Backup, me.Me.PublicKey, b.uid, c.uid, pending,
		g.ID, dm.File.ID, dm.Text, group.Text, avatar, p.Box, p.Wrap)
	if report.Accounts != 3 || report.Owners != 1 || report.Profiles != 1 || report.Groups != 1 || report.Messages != 2 ||
		report.LocalFiles != 2 || report.LocalBytes != 144 || report.RequiresDrive || report.RemoteFiles != 0 ||
		report.PendingUploads != 1 || report.PendingBytes != 100 || report.PendingWritten != 31 ||
		report.PendingDeletes != 0 || report.DriveJobs != 0 || !report.CountersMatch || report.MissingFiles != 0 {
		t.Fatalf("wrong pre-Drive counts %+v", report)
	}
	info, err := os.Stat(pendingPath)
	check(t, err)
	if info.Size() != 36 {
		t.Fatal("preflight truncated an uncommitted upload tail")
	}
	if _, err := os.Stat(f.app.ownerLink()); !os.IsNotExist(err) {
		t.Fatal("preflight reinitialized an owner link")
	}

	// Independently start the current server on the private test fixture.
	// The old session, encrypted messages, profile and cursor must survive.
	f = startFixture(t, configuration{dir: dir})
	if got := f.me(t, a); got.Me.ID != a.uid || got.Backup != me.Backup || got.Me.PublicKey != me.Me.PublicKey {
		t.Fatal("legacy account did not reopen")
	}
	if got := f.request(t, b, "GET", "/api/files/"+dm.File.ID, nil, 200); !bytes.Equal(got.body, chat) {
		t.Fatal("legacy content did not reopen")
	}
	if got := f.chat(t, c, g.ID); got.Last == nil || got.Last.Text != group.Text {
		t.Fatal("legacy group did not reopen")
	}
	if got := f.readProfile(t, c, b); got.Avatar != avatar || got.Box != p.Box {
		t.Fatal("legacy profile did not reopen")
	}
	if got := as[offsetResponse](t, f.request(t, a, "GET", "/api/uploads/"+pending, nil, 200)); got.Offset != 31 {
		t.Fatal("legacy pending transfer did not reopen")
	}
}

func TestMigrationNoInitializationOrConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HARMONY_DATA", dir)
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"-data", "relative"}, {"-data", dir}, {"-data", dir, "extra"}} {
		if err := migrationCheck(args, &out); err == nil || strings.Contains(err.Error(), dir) || out.Len() != 0 {
			t.Fatal("unsafe migration command without a valid database")
		}
	}
	entries, err := os.ReadDir(dir)
	check(t, err)
	if len(entries) != 0 {
		t.Fatal("preflight initialized a directory")
	}
	path := filepath.Join(dir, "harmony.db")
	check(t, os.WriteFile(path, nil, 0600))
	if err := migrationCheck([]string{"-data", dir}, &out); err == nil {
		t.Fatal("preflight accepted empty database")
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatal("preflight initialized an empty database")
	}
	dir = t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	owner := f.join(t, "Alice", f.setup(t))
	if err := migrationCheck([]string{"-data", dir}, &out); err == nil || out.Len() != 0 || strings.Contains(err.Error(), dir) {
		t.Fatal("preflight did not reject writer lock")
	}
	if !f.me(t, owner).Me.Owner {
		t.Fatal("lock check disrupted serving process")
	}
}

func TestMigrationRejectsMissingDataOrInconsistentCounters(t *testing.T) {
	dir := t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	a, b, c := f.friends(t)
	data := sealedCloudBytes(80)
	fid := f.stageChat(t, a, b.uid, data, len(data))
	f.publishDM(t, a, b, fid)
	f.request(t, a, "DELETE", "/api/users/"+c.uid, nil, 200)
	f.stop()
	migrationSummary(t, dir, true, c.uid)
	check(t, os.Truncate(f.app.filePath(fid), 20))
	report := migrationSummary(t, dir, false, fid)
	if report.MissingFiles != 1 || report.MissingBytes != 60 || !report.CountersMatch || report.InvalidRecords != 0 {
		t.Fatalf("wrong short-file summary %+v", report)
	}
	check(t, os.WriteFile(f.app.filePath(fid), data, 0600))
	migrationFixtureEdit(t, dir, func(tx *bolt.Tx) error { return put(tx, meta, "bytes", 7) })
	report = migrationSummary(t, dir, false, fid)
	if report.CountersMatch || report.MissingFiles != 0 {
		t.Fatalf("missed bad counters %+v", report)
	}
	migrationFixtureEdit(t, dir, func(tx *bolt.Tx) error { return tx.Bucket([]byte(meta)).Delete([]byte("authSalt")) })
	if report := migrationSummary(t, dir, false); report.InvalidRecords == 0 {
		t.Fatal("notified ready without the original authentication salt")
	}
}

func TestMigrationDriveDependencyIsOffline(t *testing.T) {
	cfg, d := mockCloud(t.TempDir(), 1000)
	close(d.release)
	f := startFixture(t, cfg)
	a, b, _ := f.friends(t)
	data := sealedCloudBytes(80)
	fid := f.stageChat(t, a, b.uid, data, len(data))
	f.publishDM(t, a, b, fid)
	f.settledCloud(t, a, 80, 0, 0)
	f.stop()
	report := migrationSummary(t, cfg.dir, true, fid, "private_root", "object_1")
	if !report.RequiresDrive || report.RemoteFiles != 1 || report.RemoteBytes != 80 || report.LocalFiles != 0 ||
		report.LocalBytes != 0 || report.DriveJobs != 0 || report.MissingFiles != 0 || d.readCount() != 0 {
		t.Fatalf("wrong remote dependency summary %+v", report)
	}
}
