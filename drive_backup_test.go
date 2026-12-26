package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yandleyick/harmony/driveapi"
	bolt "go.etcd.io/bbolt"
)

func backupTestHash(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func TestBackupLocalRetentionAndScope(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	folder := filepath.Join(base, "archive")
	disk, err := openBackupStorage(folder)
	check(t, err)
	cfg := backupOptions{Folder: folder, Limit: 256 << 20}
	check(t, os.WriteFile(filepath.Join(folder, "unrelated.age"), []byte("keep"), 0600))
	outside := filepath.Join(base, "outside")
	check(t, os.WriteFile(outside, []byte("external"), 0600))
	if _, err = disk.List(ctx, base); err == nil {
		t.Fatal("wrong directory accepted")
	}
	if err = disk.Delete(ctx, "../outside"); err == nil {
		t.Fatal("traversal allowed")
	}
	if err = disk.Delete(ctx, "unrelated.age"); err == nil {
		t.Fatal("foreign deletion allowed")
	}
	// Synthetic files exercise directory confinement and rotation independently
	// of age. The real CLI test below covers the encrypted stream itself.
	var latest driveapi.Object
	for i := 0; i <= 9; i++ {
		when := time.Date(2025, 5, min(i+1, 9), i, 0, 0, 0, time.UTC)
		content := []byte(ageMagic + fmt.Sprint(i))
		sum := backupTestHash(content)
		name := backupPrefix + when.Format(backupLayout) + "-" + sum + ".age"
		key, err := disk.GenerateID(ctx)
		check(t, err)
		f, done, err := disk.createLocal(folder, key)
		check(t, err)
		_, err = f.Write(content)
		check(t, err)
		check(t, f.Close())
		_, err = disk.Put(ctx, key, folder, name, f.Name(), int64(len(content)))
		check(t, err)
		done()
		latest = driveapi.Object{ID: name, Name: name, Size: int64(len(content)), SHA256: sum}
	}
	bad := latest
	bad.Size++
	if err = rotateBackups(ctx, disk, cfg, bad); err == nil {
		t.Fatal("rotated without verified commit")
	}
	bad = latest
	bad.SHA256 = strings.Repeat("0", 64)
	if err = rotateBackups(ctx, disk, cfg, bad); err == nil {
		t.Fatal("rotated after fresh checksum changed")
	}
	old, _, err := backupInventory(ctx, disk, folder)
	check(t, err)
	if len(old) != 10 {
		t.Fatal("old backups changed")
	}
	check(t, rotateBackups(ctx, disk, cfg, latest))
	objects, total, err := backupInventory(ctx, disk, folder)
	check(t, err)
	if len(objects) != 7 || objects[0].ID != latest.ID || total != 7*latest.Size+4 {
		t.Fatalf("rotation failed %d objects %d bytes", len(objects), total)
	}
	for i, o := range objects {
		if backupTime(o).Day() != 9-i {
			t.Fatal("not the seven most recent days")
		}
	}
	used, last, err := backupStats(ctx, disk, folder)
	check(t, err)
	if used != total || last != backupTime(latest).Unix() {
		t.Fatal("incorrect backup statistics")
	}
	if err = os.Symlink(outside, filepath.Join(folder, "link")); err == nil {
		if _, err = disk.List(ctx, folder); err == nil {
			t.Fatal("symlink accepted")
		}
	}
	data, err := os.ReadFile(outside)
	check(t, err)
	if string(data) != "external" {
		t.Fatal("unrelated file changed")
	}
}

// Scale the default 256 MiB to 256 KiB and use the real directory, checksum
// verifier and deletion path. No age executable or large fixture is needed.
func retentionSample(t *testing.T, folder string, day, kib int) driveapi.Object {
	t.Helper()
	data := bytes.Repeat([]byte{byte(day)}, kib<<10)
	copy(data, ageMagic)
	sum := backupTestHash(data)
	stamp := time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC).Format(backupLayout)
	name := backupPrefix + stamp + "-" + sum + ".age"
	check(t, os.WriteFile(filepath.Join(folder, name), data, 0600))
	return driveapi.Object{ID: name, Name: name, SHA256: sum, Size: int64(len(data))}
}

func TestBackupRetentionSpaceForNextSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kib   []int // newest day first
		other int
		keep  []int // indices in kib
	}{
		{"seven with growth cushion", []int{30, 30, 30, 30, 30, 30, 30}, 0, []int{0, 1, 2, 3, 4, 5, 6}},
		{"unrelated file uses budget", []int{30, 30, 30, 30, 30, 30, 30}, 1, []int{0, 1, 2, 3, 4, 5}},
		{"three copies at equality", []int{60, 60, 60, 60}, 0, []int{0, 1, 2}},
		{"large copy needs 25 percent", []int{80, 80, 80}, 0, []int{0}},
		{"skip oversized older day", []int{70, 100, 45, 28}, 0, []int{0, 2, 3}},
		{"equal successor just fits", []int{128, 64, 64}, 0, []int{0}},
		{"impossible successor preserves history", []int{129, 68, 50}, 0, []int{0, 1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := backupOptions{Folder: filepath.Join(t.TempDir(), "archive"), Limit: 256 << 10}
			disk, err := openBackupStorage(cfg.Folder)
			check(t, err)
			var all []driveapi.Object
			for i, size := range tc.kib {
				all = append(all, retentionSample(t, cfg.Folder, 31-i, size))
			}
			other := bytes.Repeat([]byte("x"), tc.other<<10)
			unrelated := filepath.Join(cfg.Folder, "unrelated.age")
			check(t, os.WriteFile(unrelated, other, 0600))
			check(t, rotateBackups(t.Context(), disk, cfg, all[0]))
			left, total, err := backupInventory(t.Context(), disk, cfg.Folder)
			check(t, err)
			if len(left) != len(tc.keep) || total > cfg.Limit {
				t.Fatalf("retained %d days, %d bytes", len(left), total)
			}
			for j, i := range tc.keep {
				if left[j].ID != all[i].ID {
					t.Fatalf("wrong recovery point at index %d", j)
				}
			}
			data, err := os.ReadFile(unrelated)
			check(t, err)
			if !bytes.Equal(data, other) {
				t.Fatal("changed unrelated file")
			}
		})
	}
}

func TestBackupRetentionGrowingHistory(t *testing.T) {
	cfg := backupOptions{Folder: filepath.Join(t.TempDir(), "archive"), Limit: 256 << 10}
	disk, err := openBackupStorage(cfg.Folder)
	check(t, err)
	var used int64
	for day := 1; day <= 30; day++ {
		// The full new snapshot must fit before any existing day is removed.
		size := 4 * day
		if used+int64(size<<10) > cfg.Limit {
			t.Fatalf("no room to commit day %d before rotation", day)
		}
		fresh := retentionSample(t, cfg.Folder, day, size)
		check(t, rotateBackups(t.Context(), disk, cfg, fresh))
		items, total, err := backupInventory(t.Context(), disk, cfg.Folder)
		check(t, err)
		if len(items) == 0 || items[0].ID != fresh.ID || len(items) > backupDays || total > cfg.Limit {
			t.Fatalf("invalid retention after day %d", day)
		}
		used = total
	}
}

type failingRotation struct {
	backupStorage
	attempts []string
}

func (d *failingRotation) Delete(_ context.Context, name string) error {
	d.attempts = append(d.attempts, name)
	return errors.New("synthetic deletion failure")
}

func TestBackupRetentionFailurePreservesHistory(t *testing.T) {
	cfg := backupOptions{Folder: filepath.Join(t.TempDir(), "archive"), Limit: 256 << 10}
	disk, err := openBackupStorage(cfg.Folder)
	check(t, err)
	oldest := retentionSample(t, cfg.Folder, 1, 80)
	retentionSample(t, cfg.Folder, 2, 80)
	fresh := retentionSample(t, cfg.Folder, 3, 80)
	fail := &failingRotation{backupStorage: disk}
	if err := rotateBackups(t.Context(), fail, cfg, fresh); err == nil || len(fail.attempts) != 1 || fail.attempts[0] != oldest.ID {
		t.Fatal("rotation did not stop at first failed deletion, oldest first")
	}
	// A corrupted new file must fail the post-commit checksum pass, before
	// even attempting to remove the otherwise eligible older snapshots.
	path := filepath.Join(cfg.Folder, fresh.Name)
	b, err := os.ReadFile(path)
	check(t, err)
	b[len(b)-1] ^= 1
	check(t, os.WriteFile(path, b, 0600))
	if err := rotateBackups(t.Context(), fail, cfg, fresh); err == nil || len(fail.attempts) != 1 {
		t.Fatal("attempted rotation after failed verification")
	}
	left, err := os.ReadDir(cfg.Folder)
	check(t, err)
	if len(left) != 3 {
		t.Fatal("failed rotation changed history")
	}
}

type syntheticBackupRemote struct {
	driveStore
	size int64
	hash string
	err  error
}

func (s syntheticBackupRemote) Stat(_ context.Context, key string) (int64, string, error) {
	if key != "remote_ciphertext" {
		return 0, "", errors.New("unexpected object lookup")
	}
	return s.size, s.hash, s.err
}

// Older conversations must survive recovery without bringing a private
// identity back into the shared directory or an existing group's roster.
func TestOwnerOnlyBackupRestore(t *testing.T) {
	f := startFixture(t, configuration{})
	owner, other, private := f.friends(t)
	g := f.chatGroup(t, owner, other, private)
	previous := f.groupPost(t, private, g, "before restriction", "")
	f = switchSharedFixture(t, f, &private, true)
	msg := as[message](t, f.request(t, private, "POST", "/api/messages", obj{"peer": owner.uid, "text": envelope("private message")}, 200))
	var snapshot bytes.Buffer
	check(t, f.app.db.View(func(tx *bolt.Tx) error {
		return f.app.writeBackup(t.Context(), tx, &snapshot)
	}))
	dir := t.TempDir()
	db, err := bolt.Open(filepath.Join(dir, "harmony.db"), 0600, nil)
	check(t, err)
	defer db.Close()
	restore := backupRestore{ctx: t.Context()}
	check(t, restore.readSnapshot(db, bufio.NewScanner(&snapshot)))
	check(t, db.View(func(tx *bolt.Tx) error {
		report, err := verifyVisibility(tx, "Eve")
		check(t, err)
		if report != (visibilityReport{OwnerOnly: true, OwnerAccess: true}) {
			t.Fatal("private contact became shared during recovery")
		}
		for _, who := range []actor{owner, other, private} {
			groups, err := groupsFor(tx, who.uid)
			check(t, err)
			if len(groups) != 0 {
				t.Fatal("private group became visible after recovery")
			}
		}
		for peer, want := range map[string]message{private.uid: msg, g.ID: previous} {
			got, err := loadSummary(tx, owner.uid, peer)
			check(t, err)
			if got.Last == nil || got.Last.ID != want.ID {
				t.Fatal("conversation lost during recovery")
			}
		}
		return nil
	}))
}

func TestBackupLogicalSnapshot(t *testing.T) {
	src := startFixture(t, configuration{})
	src.mockFree(8 << 30)
	ctx := context.Background()
	var data bytes.Buffer
	export := func(tx *bolt.Tx) error { return src.app.writeBackup(ctx, tx, &data) }
	if err := src.app.db.View(export); err == nil || data.Len() != 0 {
		t.Fatal("setup token could have entered export")
	}
	a, b, c := src.friends(t)
	invite := src.invite(t, a)
	group := src.chatGroup(t, a, b, c)
	first := src.groupPost(t, b, group, "retained", "")
	src.request(t, a, "POST", "/api/read", obj{"peer": group.ID, "id": first.ID}, 200)
	payload := bytes.Repeat([]byte("opaque-file-data"), 20)
	file := as[offsetResponse](t, src.request(t, c, "POST", "/api/uploads", obj{"peer": group.ID, "size": len(payload)}, 200)).ID
	src.request(t, c, "PATCH", "/api/uploads/"+file, payload, 200, "Upload-Offset", "0")
	second := src.groupPost(t, c, group, "media", file)
	unfinished := as[offsetResponse](t, src.request(t, b, "POST", "/api/uploads", obj{"peer": group.ID, "size": 256}, 200))
	avatar := src.profileUpload(t, a, "avatar", payload)
	banner := src.profileUpload(t, a, "banner", payload)
	saved := src.writeProfile(t, a, editProfile("", avatar, banner, a, b, c))
	remote := syntheticBackupRemote{size: int64(len(payload)), hash: backupTestHash(payload)}
	salt := ""
	check(t, src.app.db.Update(func(tx *bolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists([]byte(driveLocations)); err != nil {
			return err
		}
		salt = string(tx.Bucket([]byte(meta)).Get([]byte("authSalt")))
		if err := put(tx, meta, "driveRoot", "test_cloud_folder"); err != nil {
			return err
		}
		if err := put(tx, driveLocations, file, driveRef{ID: "remote_ciphertext", Hash: remote.hash}); err != nil {
			return err
		}
		if err := put(tx, driveLocations, avatar, driveRef{ID: "uncommitted_object"}); err != nil {
			return err
		}
		if err := put(tx, driveLocations, id(), driveRef{ID: "obsolete_object", Hash: remote.hash}); err != nil {
			return err
		}
		return put(tx, meta, "temporary", "sensitive_setting")
	}))
	cloud := &server{configuration: configuration{dir: src.app.dir, cloud: cloudConfig{store: remote}}}
	if err := src.app.db.View(func(tx *bolt.Tx) error {
		return cloud.writeBackup(ctx, tx, io.Discard)
	}); !errors.Is(err, errBackupPending) {
		t.Fatalf("snapshot accepted pre-eviction local references on a cloud server: %v", err)
	}
	check(t, src.app.db.View(export))
	for _, s := range []string{digest(a.cookie.Value), digest(invite), unfinished.ID, "obsolete_object", "uncommitted_object", "sensitive_setting"} {
		if strings.Contains(data.String(), s) {
			t.Fatal("transient state leaked into archive")
		}
	}
	// Import the same in-memory record stream several ways without running
	// age or opening a network connection. Stat below is a synthetic stub.
	restore := func(t *testing.T, store backupStat, local, salvage bool) (string, *backupRestore, error) {
		dir := t.TempDir()
		filesDir := filepath.Join(dir, "files")
		check(t, os.Mkdir(filesDir, 0700))
		output, err := os.OpenRoot(filesDir)
		check(t, err)
		defer output.Close()
		state := &backupRestore{ctx: ctx, remote: store, output: output, salvage: salvage}
		if local {
			state.local, err = os.OpenRoot(filepath.Join(src.app.dir, "files"))
			check(t, err)
			defer state.local.Close()
		}
		db, err := bolt.Open(filepath.Join(dir, "harmony.db"), 0600, nil)
		check(t, err)
		defer db.Close()
		return dir, state, state.readSnapshot(db, bufio.NewScanner(bytes.NewReader(data.Bytes())))
	}
	dir, _, err := restore(t, remote, true, false)
	check(t, err)
	db, err := bolt.Open(filepath.Join(dir, "harmony.db"), 0600, nil)
	check(t, err)
	check(t, db.View(func(tx *bolt.Tx) error {
		for _, bucket := range []string{sessions, invites, groupTransfers, uploads, garbage} {
			if key, _ := tx.Bucket([]byte(bucket)).Cursor().First(); key != nil {
				t.Fatal("transient state restored", bucket)
			}
		}
		if string(tx.Bucket([]byte(meta)).Get([]byte("authSalt"))) != salt || tx.Bucket([]byte(meta)).Get([]byte("owner")) != nil {
			t.Fatal("incorrect setup state")
		}
		if string(tx.Bucket([]byte(names)).Get([]byte(nameKey("Alice")))) != a.uid {
			t.Fatal("name index missing")
		}
		st, err := loadSummary(tx, a.uid, group.ID)
		check(t, err)
		if st.Last == nil || st.Last.ID != second.ID || st.Unread != 1 || st.Read != first.ID {
			t.Fatal("group read state lost")
		}
		v, err := groupsFor(tx, a.uid)
		check(t, err)
		if len(v) != 1 || v[0].ID != group.ID || v[0].UploadBy != "" {
			t.Fatal("group roster or lease invalid")
		}
		p, err := loadProfile(tx, a.uid)
		check(t, err)
		if p != saved.mediaProfile || profileWrap(tx, a.uid, b.uid) != envelope(b.uid) {
			t.Fatal("profile was not preserved")
		}
		location, err := get[driveRef](tx, driveLocations, file)
		check(t, err)
		if location.ID != "remote_ciphertext" || location.Hash != remote.hash || tx.Bucket([]byte(driveLocations)).Stats().KeyN != 1 {
			t.Fatal("wrong location index")
		}
		if binding, err := get[string](tx, meta, "driveRoot"); err != nil || binding != "test_cloud_folder" {
			t.Fatal("cloud root binding lost")
		}
		used, err := get[int64](tx, meta, "bytes")
		check(t, err)
		if used != 3*remote.size {
			t.Fatalf("incorrect byte count %d", used)
		}
		return nil
	}))
	check(t, db.Close())
	if _, err = os.Stat(filepath.Join(dir, "files", file+".bin")); !os.IsNotExist(err) {
		t.Fatal("duplicated remote file")
	}
	fallback, _, err := restore(t, nil, true, false)
	check(t, err)
	localDB, err := bolt.Open(filepath.Join(fallback, "harmony.db"), 0600, nil)
	check(t, err)
	check(t, localDB.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(meta)).Get([]byte("driveRoot")) != nil {
			t.Fatal("local-only restore retained stale cloud binding")
		}
		return nil
	}))
	check(t, localDB.Close())
	copy, err := os.ReadFile(filepath.Join(fallback, "files", file+".bin"))
	check(t, err)
	if !bytes.Equal(copy, payload) {
		t.Fatal("local fallback mismatch")
	}
	remote.err = driveapi.ErrNotFound
	if _, _, err = restore(t, remote, false, false); !errors.Is(err, missingOriginal) {
		t.Fatal("missing local files accepted")
	}
	check(t, os.Remove(src.app.filePath(file)))
	if _, _, err = restore(t, remote, true, false); !errors.Is(err, missingOriginal) {
		t.Fatal("missing remote file accepted")
	}
	recovered, state, err := restore(t, remote, false, true)
	check(t, err)
	if state.lostMessages != 1 || state.lostProfiles != 1 || state.used != 0 {
		t.Fatal("incorrect salvage")
	}
	back := startFixture(t, configuration{dir: recovered})
	back.request(t, a, "GET", "/api/me", nil, 401)
	fresh := actor{uid: a.uid, cookie: back.request(t, actor{}, "POST", "/api/login", signup("Alice", ""), 200).cookie}
	v := back.chat(t, fresh, group.ID)
	if v.Last == nil || v.Last.ID != first.ID || v.Unread != 0 || back.me(t, fresh).Me.Profile != "" {
		t.Fatal("salvage left stale pointers")
	}
	if next := back.groupPost(t, fresh, v, "new", ""); next.ID <= second.ID {
		t.Fatal("lost high water mark")
	}
	remote.err = io.ErrUnexpectedEOF
	if _, _, err = restore(t, remote, true, true); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("salvaged transport failure")
	}
	remote.err = nil
	remote.hash = strings.Repeat("0", 64)
	if _, _, err = restore(t, remote, true, true); err == nil {
		t.Fatal("salvaged integrity failure")
	}
}

type backupMetadataOnly map[string]int64

func (m backupMetadataOnly) Stat(_ context.Context, key string) (int64, string, error) {
	n, ok := m[key]
	if !ok {
		return 0, "", driveapi.ErrNotFound
	}
	return n, backupTestHash([]byte(key)), nil
}

func TestBackupRestoreLargeMediaInventory(t *testing.T) {
	// Exercise multiple bounded import batches and a 21 TB logical inventory
	// without creating, copying, downloading or reserving any media bytes.
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	emit := func(row backupRecord, body any) {
		if body != nil {
			raw, err := json.Marshal(body)
			check(t, err)
			row.Body = raw
		}
		check(t, encoder.Encode(row))
	}
	remote := backupMetadataOnly{}
	link := func(owner, peer, slot string, size int64) backupLink {
		f := attachment{ID: id(), Name: "encrypted.bin", Type: binaryType, Size: size}
		ref := driveRef{ID: "object_" + f.ID}
		ref.Hash = backupTestHash([]byte(ref.ID))
		remote[ref.ID] = size
		return backupLink{File: fileEntry{File: f, From: owner, To: peer, Profile: slot, Offset: size}, Remote: &ref}
	}
	emit(backupRecord{Kind: backupVersion, Key: backupTestHash([]byte("salt")), DriveRoot: "inventory_root"}, nil)
	people := make([]user, 100)
	for i := range people {
		u := user{ID: id(), Name: fmt.Sprintf("Member%03d", i), Owner: i == 0, Profile: id()}
		u.PublicKey = testKey(u.Name)
		people[i] = u
		emit(backupRecord{Kind: "account", Key: u.ID}, account{User: u, Hash: []byte("synthetic"), Backup: testKey(u.ID)})
	}
	for _, u := range people {
		avatar := link(u.ID, "", "avatar", 5_000_000_000)
		banner := link(u.ID, "", "banner", 5_000_000_000)
		profile := mediaProfile{Revision: u.Profile, Avatar: avatar.File.File.ID, Banner: banner.File.File.ID, Box: "p1." + testKey(u.ID)}
		emit(backupRecord{Kind: "profile", Key: u.ID, Links: []backupLink{avatar, banner}}, profile)
		emit(backupRecord{Kind: "grant", Key: u.ID, Wrap: envelope(u.ID)}, nil)
	}
	a, b := people[0].ID, people[1].ID
	emit(backupRecord{Kind: "chat", Key: string(conversationKey(a, b)), Read: []string{"", ""}, Sequence: 2000}, nil)
	for i := 1; i <= 2000; i++ {
		media := link(a, b, "", 10_000_000_000)
		mid := fmt.Sprintf("%016x%s", i, id()[:16])
		emit(backupRecord{Kind: "message", Links: []backupLink{media}},
			message{ID: mid, From: a, To: b, Text: envelope(mid), At: int64(i), File: &media.File.File})
	}
	emit(backupRecord{Kind: "end"}, nil)
	if data.Len() <= 1<<20 {
		t.Fatal("expected a multi-batch import")
	}
	db, err := bolt.Open(filepath.Join(t.TempDir(), "harmony.db"), 0600, nil)
	check(t, err)
	defer db.Close()
	restore := &backupRestore{ctx: context.Background(), remote: remote}
	check(t, restore.readSnapshot(db, bufio.NewScanner(&data)))
	check(t, db.View(func(tx *bolt.Tx) error {
		n, err := get[int64](tx, meta, "bytes")
		check(t, err)
		st, err := loadSummary(tx, b, a)
		check(t, err)
		if n != 21_000_000_000_000 || st.Unread != 2000 || tx.Bucket([]byte(driveLocations)).Stats().KeyN != 2200 {
			t.Fatalf("incorrect restored media inventory %d bytes and %d messages", n, st.Unread)
		}
		return nil
	}))
}

func TestBackupAgeRoundTrip(t *testing.T) {
	age, keygen := os.Getenv("HARMONY_TEST_AGE"), os.Getenv("HARMONY_TEST_KEYGEN")
	if !filepath.IsAbs(age) || !filepath.IsAbs(keygen) {
		t.Skip("set HARMONY_TEST_AGE and HARMONY_TEST_KEYGEN to absolute CLI paths")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	base := t.TempDir()
	generate := func(options ...string) (string, string) {
		filename := filepath.Join(base, id()+".txt")
		cmd := exec.CommandContext(ctx, keygen, append(options, "-o", filename)...)
		cmd.Env = []string{}
		check(t, cmd.Run())
		cmd = exec.CommandContext(ctx, keygen, "-y", filename)
		cmd.Env = []string{}
		output, err := cmd.Output()
		check(t, err)
		return filename, strings.TrimSpace(string(output))
	}
	key, recipient := generate()
	other, classic := generate()
	if strings.HasPrefix(recipient, "age1pq1") {
		other, classic = generate("-pq=false")
	}
	src := startFixture(t, configuration{minFree: 64 << 20})
	a, b, _ := src.friends(t)
	m := as[message](t, src.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("snapshot")}, 200))
	folder := filepath.Join(base, "backups")
	disk, err := openBackupStorage(folder)
	check(t, err)
	free := uint64(1 << 30)
	src.app.disk.available = func(actual string) (uint64, error) {
		if actual != folder {
			return 0, errors.New("wrong backup filesystem")
		}
		return free, nil
	}
	options := backupOptions{Folder: folder, AgePath: age, Recipient: recipient, Limit: 2 << 20}
	check(t, src.app.backupDrive(ctx, disk, options))
	items, size, err := backupInventory(ctx, disk, folder)
	check(t, err)
	if len(items) != 1 || size < 200 {
		t.Fatal("expected one age backup")
	}
	archive := filepath.Join(folder, items[0].Name)
	data, err := os.ReadFile(archive)
	check(t, err)
	if bytes.Contains(data, []byte(m.Text)) || bytes.Contains(data, []byte("Alice")) || !bytes.HasPrefix(data, []byte(ageMagic)) {
		t.Fatal("clear records in encrypted archive")
	}
	dst := filepath.Join(base, "restored")
	if err = restoreDrive(ctx, archive, dst, age, other, nil); err == nil {
		t.Fatal("wrong identity accepted")
	}
	if _, err = os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("partial destination after failed decryption")
	}
	cut := data[:len(data)-1]
	broken := filepath.Join(base, backupPrefix+time.Now().UTC().Format(backupLayout)+"-"+backupTestHash(cut)+".age")
	check(t, os.WriteFile(broken, cut, 0600))
	if err = restoreDriveSalvage(ctx, broken, dst, age, key, nil); err == nil {
		t.Fatal("truncated encrypted stream accepted")
	}
	check(t, restoreDrive(ctx, archive, dst, age, key, nil))
	if err = restoreDrive(ctx, archive, dst, age, key, nil); err == nil {
		t.Fatal("existing directory accepted")
	}
	restored := startFixture(t, configuration{dir: dst})
	restored.request(t, b, "GET", "/api/me", nil, 401)
	who := actor{uid: b.uid, cookie: restored.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200).cookie}
	history := as[struct{ Messages []message }](t, restored.request(t, who, "GET", "/api/messages?peer="+a.uid, nil, 200))
	if len(history.Messages) != 1 || history.Messages[0].Text != m.Text {
		t.Fatal("incorrect restored history")
	}
	options.Limit = size + 4
	if err = src.app.backupDrive(ctx, disk, options); !errors.Is(err, backupBudgetError) {
		t.Fatalf("budget error %v", err)
	}
	options.Limit = 2 << 20
	free = src.app.minFree
	if err = src.app.backupDrive(ctx, disk, options); !errors.Is(err, insufficientSpace) {
		t.Fatalf("disk guard %v", err)
	}
	free = 1 << 30
	options.Recipient = "AGE-SECRET-KEY-invalid"
	if err = src.app.backupDrive(ctx, disk, options); err == nil {
		t.Fatal("secret accepted as recipient")
	}
	left, err := os.ReadDir(folder)
	check(t, err)
	if len(left) != 1 || left[0].Name() != items[0].Name {
		t.Fatal("failed backup changed retention or left temporary files")
	}
	options.Recipient = classic
	check(t, src.app.backupDrive(ctx, disk, options))
	items, _, err = backupInventory(ctx, disk, folder)
	check(t, err)
	if len(items) != 1 {
		t.Fatal("same-day retention failed")
	}
	check(t, restoreDrive(ctx, filepath.Join(folder, items[0].Name), filepath.Join(base, "next"), age, other, nil))
}
