package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yandleyick/harmony/driveapi"
	bolt "go.etcd.io/bbolt"
)

// Observe the start of a snapshot without invoking an external age binary.
type firstBackupStore struct {
	backupStorage
	lists, starts int
}

func (d *firstBackupStore) List(context.Context, string) ([]driveapi.Object, error) {
	d.lists++
	return nil, nil
}

func (d *firstBackupStore) GenerateID(context.Context) (string, error) {
	d.starts++
	return "", errBackupPending
}

func TestBackupFirstOwnerWakesFreshInstall(t *testing.T) {
	f := startFixture(t, configuration{})
	s := f.app
	// Run just the backup cycle by hand so neither a timer nor a goroutine
	// can consume a wakeup before the test observes it.
	<-s.workers.done
	dst := &firstBackupStore{}
	s.workers.backups = dst
	s.snapshots = backupOptions{Folder: t.TempDir(), AgePath: "age", Recipient: "age1" + strings.Repeat("q", 58), Limit: 1 << 20}
	if delay := s.backupCycle(); delay < 15*time.Second || delay > time.Minute || !s.workers.state.checkBackup.IsZero() || dst.lists != 0 {
		t.Fatalf("empty install polled storage or deferred its first snapshot: %v", delay)
	}
	owner := f.join(t, "Alice", f.setup(t))
	select {
	case <-s.workers.kick:
	default:
		t.Fatal("owner registration did not wake the backup worker")
	}
	if delay := s.backupCycle(); delay != 15*time.Second || dst.starts != 1 {
		t.Fatal("first snapshot was not attempted immediately after registration")
	}
	f.join(t, "Bob", f.invite(t, owner))
	select {
	case <-s.workers.kick:
		t.Fatal("regular signup should leave the snapshot schedule alone")
	default:
	}
}

// One synthetic object. Tests can pause the two destructive transitions
// independently, then stop the actual worker and reopen the same database.
type reviewStore struct {
	root                        string
	data                        []byte
	pausePut, pauseDelete       chan struct{}
	full, badHash               bool
	absent                      bool
	free                        int64
	verifies                    atomic.Int32
	puts, deletes, gets, closes atomic.Int32
	truncate                    atomic.Bool
}

func (d *reviewStore) config(dir string) configuration {
	return configuration{dir: dir, cloud: cloudConfig{store: d, folder: "Private",
		chatLimit: maxFile, profileLimit: maxFile, headroom: 1024}}
}
func (d *reviewStore) Quota(context.Context) (int64, int64, error) {
	if d.full {
		return 1024, 1024, nil
	}
	if d.free > 0 {
		return 1024 + d.free, 0, nil
	}
	return maxFile + 1024, 0, nil
}
func (d *reviewStore) Folder(_ context.Context, parent, name string) (string, error) {
	if parent == "root" && name == "Private" {
		return d.root, nil
	}
	if parent != d.root || name != "Attachments" && name != "Profiles" {
		return "", errors.New("unexpected folder")
	}
	return name, nil
}
func (*reviewStore) GenerateID(context.Context) (string, error) { return "synthetic_ciphertext", nil }
func (d *reviewStore) Stat(_ context.Context, id string) (int64, string, error) {
	if id != "synthetic_ciphertext" {
		return 0, "", errors.New("unexpected object")
	}
	if d.absent {
		return 0, "", driveapi.ErrNotFound
	}
	sum := digest(string(d.data))
	if d.badHash {
		sum = digest("unrelated")
	}
	return int64(len(d.data)), sum, nil
}
func holdReviewTransfer(ctx context.Context, pause chan struct{}) error {
	if pause == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-pause:
		return nil
	}
}
func (d *reviewStore) Put(ctx context.Context, id, parent, name, path string, size int64) (string, error) {
	d.puts.Add(1)
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, d.data) || int64(len(data)) != size {
		return "", errors.New("unexpected local ciphertext")
	}
	if err := holdReviewTransfer(ctx, d.pausePut); err != nil {
		return "", err
	}
	_, hash, err := d.Stat(ctx, id)
	return hash, err
}
func (d *reviewStore) Verify(ctx context.Context, id, parent, name, path string, size int64) (string, error) {
	d.verifies.Add(1)
	data, err := os.ReadFile(path)
	n, sum, statErr := d.Stat(ctx, id)
	if err != nil || statErr != nil || parent != "Profiles" || filepath.Base(path) != name || n != size || sum != digest(string(data)) {
		return "", errors.New("verification failed")
	}
	return sum, nil
}
func (d *reviewStore) Delete(ctx context.Context, id string) error {
	d.deletes.Add(1)
	if id != "synthetic_ciphertext" {
		return errors.New("unknown object")
	}
	return holdReviewTransfer(ctx, d.pauseDelete)
}

type reviewBody struct {
	io.Reader
	store *reviewStore
}

func (b reviewBody) Close() error { b.store.closes.Add(1); return nil }
func (d *reviewStore) Get(ctx context.Context, id string, off, count int64) (io.ReadCloser, error) {
	d.gets.Add(1)
	if id != "synthetic_ciphertext" || off < 0 || count <= 0 || off+count > int64(len(d.data)) {
		return nil, errors.New("unexpected range")
	}
	if d.truncate.Load() {
		count--
	}
	return reviewBody{bytes.NewReader(d.data[off : off+count]), d}, nil
}

func reviewWait(t *testing.T, why string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for", why)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func reviewPaused(s *server) bool {
	st := &s.workers.state
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.problem != ""
}
func reviewCounts(t *testing.T, s *server) (n [3]int64) {
	t.Helper()
	check(t, s.db.View(func(tx *bolt.Tx) error {
		for i, k := range []string{"bytes", "profilesSize", "offsite"} {
			var err error
			if n[i], err = metaBytes(tx, k); err != nil {
				return err
			}
		}
		return nil
	}))
	return
}

func TestCloudReviewDeletionDuringTransferAndAccountSwitch(t *testing.T) {
	dir := t.TempDir()
	d := &reviewStore{root: "first", data: bytes.Repeat([]byte{0x71}, 80), pausePut: make(chan struct{}), pauseDelete: make(chan struct{})}
	f := startFixture(t, d.config(dir))
	a, b, _ := f.friends(t)
	fid := f.profileUpload(t, a, "avatar", d.data)
	profile := f.writeProfile(t, a, editProfile("", fid, "", a, b))
	reviewWait(t, "provisional upload", func() bool { return d.puts.Load() > 0 })
	f.writeProfile(t, a, editProfile(profile.Revision, "", ""))
	f.request(t, b, "GET", "/api/files/"+fid, nil, 404)
	close(d.pausePut)
	reviewWait(t, "pending deletion", func() bool { return d.deletes.Load() > 0 })
	if counts := reviewCounts(t, f.app); counts != [3]int64{80, 80, 0} {
		t.Fatalf("incorrect provisional accounting: %v", counts)
	}
	f.stop() // Abort Delete before it can acknowledge the pending tombstone.

	other := &reviewStore{root: "second"}
	f = startFixture(t, other.config(dir))
	reviewWait(t, "account mismatch", func() bool { return reviewPaused(f.app) })
	if other.deletes.Load() != 0 || other.puts.Load() != 0 {
		t.Fatal("worker mutated the wrong account")
	}
	if counts := reviewCounts(t, f.app); counts != [3]int64{80, 80, 0} {
		t.Fatalf("lost provisional accounting: %v", counts)
	}
	f.request(t, a, "GET", "/api/files/"+fid, nil, 404)
	f.stop()

	// The correct account must be able to free space even when full.
	d.full = true
	close(d.pauseDelete)
	f = startFixture(t, d.config(dir))
	reviewWait(t, "remote and local cleanup", func() bool { return reviewCounts(t, f.app) == [3]int64{} })
	if d.deletes.Load() != 2 || d.puts.Load() != 1 {
		t.Fatal("lost or duplicated cleanup work")
	}
	if _, err := os.Stat(f.app.filePath(fid)); !os.IsNotExist(err) {
		t.Fatal("unpublished ciphertext survived cleanup")
	}
}

func TestCloudReviewInterruptedEvictionRequiresMatchingHash(t *testing.T) {
	dir := t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	a, b, _ := f.friends(t)
	d := &reviewStore{root: "first", data: bytes.Repeat([]byte{0x38}, 80), badHash: true}
	fid := f.profileUpload(t, a, "banner", d.data)
	f.writeProfile(t, a, editProfile("", "", fid, a, b))
	// Crash between the commit of a verified mapping and local unlink.
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		return put(tx, driveLocations, fid, driveRef{ID: "synthetic_ciphertext", Hash: digest(string(d.data))})
	}))
	f.stop()
	if s, err := openServer(configuration{dir: dir}); err == nil {
		s.close()
		t.Fatal("started without required credentials")
	}
	f = startFixture(t, d.config(dir))
	reviewWait(t, "failed verification", func() bool { return reviewPaused(f.app) })
	path := f.app.filePath(fid)
	local, err := os.ReadFile(path)
	check(t, err)
	if !bytes.Equal(local, d.data) || d.puts.Load() != 0 {
		t.Fatal("failed verification replaced or evicted the original")
	}
	f.request(t, b, "GET", "/api/files/"+fid, nil, 200)
	if d.gets.Load() != 0 {
		t.Fatal("available local copy was ignored")
	}
	f.stop()
	d.badHash = false
	f = startFixture(t, d.config(dir))
	reviewWait(t, "successful eviction", func() bool { _, err := os.Stat(path); return os.IsNotExist(err) })
	if counts := reviewCounts(t, f.app); counts != [3]int64{80, 80, 80} {
		t.Fatalf("recovered counters: %v", counts)
	}
	if res := f.request(t, b, "GET", "/api/files/"+fid, nil, 200); !bytes.Equal(res.body, d.data) || d.gets.Load() != 1 || d.puts.Load() != 0 {
		t.Fatal("interrupted eviction did not preserve the original mapping")
	}
}

func TestCloudReviewLostConfirmationAndQuota(t *testing.T) {
	dir := t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	a, b, _ := f.friends(t)
	d := &reviewStore{root: "first", data: bytes.Repeat([]byte{0x53}, 80), full: true, absent: true}
	fid := f.profileUpload(t, a, "avatar", d.data)
	f.writeProfile(t, a, editProfile("", fid, "", a, b))
	// Only the pre-generated ID made it to Bolt. Reuse it iff the remote
	// copy matches; the remaining budget cannot hold another copy.
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		return put(tx, driveLocations, fid, driveRef{ID: "synthetic_ciphertext"})
	}))
	f.stop()
	f = startFixture(t, d.config(dir))
	reviewWait(t, "full quota with missing object", func() bool { return reviewPaused(f.app) })
	if d.puts.Load() != 0 || d.verifies.Load() != 0 {
		t.Fatal("missing remote bypassed the reserve")
	}
	f.stop()

	d.absent, d.badHash = false, true
	f = startFixture(t, d.config(dir))
	reviewWait(t, "mismatched provisional object", func() bool { return reviewPaused(f.app) })
	if d.verifies.Load() != 1 || reviewCounts(t, f.app) != [3]int64{80, 80, 0} {
		t.Fatal("accepted mismatched provisional object")
	}
	f.request(t, b, "GET", "/api/files/"+fid, nil, 200)
	f.stop()

	d.badHash, d.full, d.free = false, false, 47
	f = startFixture(t, d.config(dir))
	reviewWait(t, "reconciled provider balance", func() bool {
		st := &f.app.workers.state
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.ready && st.quotaKnown && st.free == 47
	})
	if d.verifies.Load() != 2 || d.puts.Load() != 0 || reviewCounts(t, f.app) != [3]int64{80, 80, 80} {
		t.Fatal("duplicate charge or transfer on recovery")
	}
	f.request(t, a, "POST", "/api/uploads", obj{"profile": "banner", "size": 48}, 507)
	pending := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"profile": "banner", "size": 47}, 200))
	f.request(t, a, "DELETE", "/api/uploads/"+pending.ID, nil, 200)
	f.stop()

	// No pending files remain. An exhausted provider quota must not suppress
	// the independent local archive schedule. Use an existing, synthetic
	// inventory record so no external encryption executable is needed.
	d.full = true
	cfg := d.config(dir)
	cfg.snapshots.Folder = filepath.Join(t.TempDir(), "private")
	check(t, os.Mkdir(cfg.snapshots.Folder, 0700))
	stamp := time.Now().UTC()
	const sample = ageMagic + "synthetic"
	name := backupPrefix + stamp.Format(backupLayout) + "-" + digest(sample) + ".age"
	check(t, os.WriteFile(filepath.Join(cfg.snapshots.Folder, name), []byte(sample), 0600))
	f = startFixture(t, cfg)
	reviewWait(t, "local archive independent of provider quota", func() bool {
		st := &f.app.workers.state
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.quotaKnown && st.free == 0 && st.backupAt == stamp.Unix() && !st.backupFailed
	})
}

func TestCloudReviewStreamReuseACLAndTruncation(t *testing.T) {
	const block = plainChunk + 16
	d := &reviewStore{root: "first", data: bytes.Repeat([]byte{0x42}, int(block)+49)}
	copy(d.data[block:], "synthetic encrypted tail")
	f := startFixture(t, d.config(t.TempDir()))
	a, b, e := f.friends(t)
	fid := f.profileUpload(t, a, "banner", d.data)
	profile := f.writeProfile(t, a, editProfile("", "", fid, a, b))
	reviewWait(t, "local eviction", func() bool { _, err := os.Stat(f.app.filePath(fid)); return os.IsNotExist(err) })
	path := "/api/files/" + fid
	first := fmt.Sprintf("bytes=0-%d", block-1)
	last := fmt.Sprintf("bytes=%d-", block)
	f.request(t, e, "GET", path, nil, 404, "Range", first)
	f.request(t, b, "HEAD", path, nil, 206, "Range", first)
	f.request(t, b, "GET", path, nil, 304, "If-None-Match", strconv.Quote(fid))
	f.request(t, b, "GET", path, nil, 416, "Range", "bytes=1-2,5-6")
	if d.gets.Load() != 0 {
		t.Fatal("metadata-only or forbidden requests opened upstream streams")
	}
	if res := f.request(t, a, "GET", path, nil, 206, "Range", first); !bytes.Equal(res.body, d.data[:block]) {
		t.Fatal("incorrect first block")
	}
	reviewWait(t, "read-ahead stream", func() bool {
		pool := &f.app.workers.streams
		pool.mu.Lock()
		defer pool.mu.Unlock()
		return len(pool.idle) == 1
	})
	// Another authorized account cannot consume the original reader's stream.
	if res := f.request(t, b, "GET", path, nil, 206, "Range", last); !bytes.Equal(res.body, d.data[block:]) || d.gets.Load() != 2 {
		t.Fatal("read-ahead shared between accounts")
	}
	if res := f.request(t, a, "GET", path, nil, 206, "Range", last); !bytes.Equal(res.body, d.data[block:]) || d.gets.Load() != 2 {
		t.Fatal("read-ahead not reused for the same account")
	}
	reviewWait(t, "both stream bodies to close", func() bool { return d.closes.Load() == 2 })

	// Truncation after headers must abort the HTTP transfer. An appended JSON
	// error could be mistaken for the missing final ciphertext bytes.
	d.truncate.Store(true)
	req := httptest.NewRequest("GET", f.URL+path, nil)
	req.AddCookie(a.cookie)
	req.Header.Set("Range", "bytes=-32")
	w := httptest.NewRecorder()
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Error("truncated transfer did not abort")
			}
		}()
		f.app.handler().ServeHTTP(w, req)
	}()
	if w.Body.Len() != 31 || d.closes.Load() != 3 {
		t.Fatal("short transfer appended bytes or leaked an upstream body")
	}
	d.truncate.Store(false)
	f.request(t, b, "GET", path, nil, 206, "Range", first)
	// Remove a wrap without replacing the file. Access must be rechecked even
	// while the remainder of an authorized reader's stream is cached.
	saved := f.writeProfile(t, a, editProfile(profile.Revision, "", fid, a))
	f.request(t, b, "GET", path, nil, 404, "Range", last)
	f.writeProfile(t, a, editProfile(saved.Revision, "", ""))
	reviewWait(t, "stream invalidation", func() bool { return d.closes.Load() == 4 })
	f.request(t, a, "GET", path, nil, 404, "Range", last)
}

// Drive the serialized worker a batch at a time. This makes the persistent
// failure case deterministic without sleeping through production backoff.
type reviewQueueStore struct {
	reviewStore
	actions []string
}

func reviewKey(n int) string { return fmt.Sprintf("%032x", n) }
func (d *reviewQueueStore) Stat(_ context.Context, id string) (int64, string, error) {
	d.actions = append(d.actions, "stat "+id)
	if id <= reviewKey(24) {
		return 0, "", errors.New("temporarily unreadable")
	}
	return 64, digest(id), nil
}
func (d *reviewQueueStore) Delete(_ context.Context, id string) error {
	d.actions = append(d.actions, "delete "+id)
	return nil
}

func reviewWorker(t *testing.T, cfg configuration) *server {
	t.Helper()
	db, err := bolt.Open(filepath.Join(cfg.dir, "queue.db"), 0600, nil)
	check(t, err)
	t.Cleanup(func() { check(t, db.Close()) })
	s := &server{db: db, ctx: t.Context(), configuration: cfg, retryCleanup: make(chan struct{}, 1)}
	check(t, s.initialize())
	check(t, s.initStorage())
	return s
}

func TestCloudReviewDeferredLocalCleanup(t *testing.T) {
	d := &reviewStore{root: "first"}
	s := reviewWorker(t, d.config(t.TempDir()))
	fid := id()
	check(t, s.db.Update(func(tx *bolt.Tx) error {
		if err := put(tx, driveLocations, fid, driveRef{ID: "synthetic_ciphertext", Hash: digest(fid)}); err != nil {
			return err
		}
		if err := put(tx, driveQueue, fid, "delete"); err != nil {
			return err
		}
		if err := put(tx, garbage, fid, 64); err != nil {
			return err
		}
		if err := put(tx, meta, "bytes", 64); err != nil {
			return err
		}
		return put(tx, meta, "offsite", 64)
	}))
	// A non-empty directory simulates a blocked unlink on every platform.
	check(t, os.MkdirAll(s.filePath(fid), 0700))
	blocker := filepath.Join(s.filePath(fid), "blocker")
	check(t, os.WriteFile(blocker, []byte("temporary"), 0600))
	if err := s.cloudAction(t.Context(), fid); err == nil || len(s.retryCleanup) != 1 {
		t.Fatal("lost local cleanup retry")
	}
	if reviewCounts(t, s) != [3]int64{64, 0, 0} {
		t.Fatal("incorrect accounting after deferred local cleanup")
	}
	check(t, os.Remove(blocker))
	<-s.retryCleanup
	check(t, s.purgeGarbage())
	if reviewCounts(t, s) != [3]int64{} || d.deletes.Load() != 1 {
		t.Fatal("cleanup repeated remote deletion or lost local quota")
	}
}

func TestCloudReviewBoundedQueueRotation(t *testing.T) {
	dir := t.TempDir()
	d := &reviewQueueStore{reviewStore: reviewStore{root: "first"}}
	cfg := d.config(dir)
	cfg.cloud.store = d
	s := reviewWorker(t, cfg)
	db := s.db
	check(t, db.Update(func(tx *bolt.Tx) error {
		for i := 1; i <= 140; i++ {
			fid := reviewKey(i)
			if err := put(tx, driveLocations, fid, driveRef{ID: fid, Hash: digest(fid)}); err != nil {
				return err
			}
			action := "evict"
			if i == 60 || i == 120 {
				action = "delete"
				if err := put(tx, garbage, fid, 64); err != nil {
					return err
				}
			} else if err := put(tx, files, fid, fileEntry{File: attachment{ID: fid, Size: 64}}); err != nil {
				return err
			}
			if err := put(tx, driveQueue, fid, action); err != nil {
				return err
			}
		}
		if err := put(tx, meta, "bytes", 140*64); err != nil {
			return err
		}
		return put(tx, meta, "offsite", 140*64)
	}))
	// A deletion beyond the first 24 failing jobs runs before those jobs.
	// The second deletion lies outside the scan budget and must wait.
	if err := s.syncDrive(t.Context()); err == nil {
		t.Fatal("lost persistent failures")
	}
	if len(d.actions) != 25 || d.actions[0] != "delete "+reviewKey(60) || d.actions[1] != "stat "+reviewKey(1) {
		t.Fatal("first batch did not prioritize deletes within its scan budget")
	}
	if len(s.workers.kick) != 0 {
		t.Fatal("failed batch requested an immediate retry")
	}
	// A queued file can disappear before the cursor resumes. Seek its
	// successor instead of replaying the same prefix.
	check(t, db.Update(func(tx *bolt.Tx) error { return remove(tx, driveQueue, reviewKey(25)) }))
	d.actions = nil
	check(t, s.syncDrive(t.Context()))
	if len(d.actions) != 25 || d.actions[0] != "delete "+reviewKey(120) || d.actions[1] != "stat "+reviewKey(26) || len(s.workers.kick) != 1 {
		t.Fatal("successful batch did not rotate or request a follow-up")
	}
	<-s.workers.kick
	for range 6 {
		_ = s.syncDrive(t.Context())
	}
	check(t, db.View(func(tx *bolt.Tx) error {
		jobs := tx.Bucket([]byte(driveQueue))
		if jobs.Stats().KeyN != 24 {
			return errors.New("healthy jobs starved behind persistent failures")
		}
		for i := 1; i <= 24; i++ {
			if jobs.Get([]byte(reviewKey(i))) == nil {
				return errors.New("failed job was dropped")
			}
		}
		return nil
	}))
	d.actions = nil
	if err := s.syncDrive(t.Context()); err == nil || len(d.actions) != 24 {
		t.Fatal("small queue was skipped or retried multiple times in a pass")
	}
}
