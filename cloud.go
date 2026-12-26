package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/yandleyick/harmony/driveapi"
	bolt "go.etcd.io/bbolt"
)

const (
	driveLocations = "driveLocations"
	driveQueue     = "driveQueue"
	driveClass     = "driveClass"
)

type driveStore interface {
	Quota(context.Context) (int64, int64, error)
	Folder(context.Context, string, string) (string, error)
	GenerateID(context.Context) (string, error)
	Put(context.Context, string, string, string, string, int64) (string, error)
	Get(context.Context, string, int64, int64) (io.ReadCloser, error)
	Stat(context.Context, string) (int64, string, error)
	Delete(context.Context, string) error
}

type cloudConfig struct {
	store                             driveStore
	folder                            string
	chatLimit, profileLimit, headroom int64
}
type driveRef struct{ ID, Hash string }
type cloudState struct {
	mu                    sync.Mutex
	ready, quotaKnown     bool
	lastCheck             int64
	free                  int64
	problem               string
	dm, profiles          string
	backupBytes, backupAt int64
	backupFailed          bool
	checkBackup           time.Time
}
type cloudWork struct {
	state   cloudState
	kick    chan struct{}
	done    chan struct{}
	streams driveStreams
	backups backupStorage
	cursor  string // First unselected queue key, owned by the storage worker.
}

func configuredStore() (driveStore, error) {
	file := env("DRIVE_CREDENTIALS", "")
	if file == "" {
		return nil, nil
	}
	c, err := driveapi.Load(file)
	if err != nil {
		return nil, err
	}
	if dir := env("DRIVE_SOCKETS", ""); dir != "" {
		if err := c.UnixSockets(dir); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// These are per-installation ceilings for optional cloud storage. A provider's
// actual free space still limits every upload. Keep room for size arithmetic.
func readDriveLimits() (cloudConfig, error) {
	var c cloudConfig
	for _, spec := range []struct {
		name, fallback string
		dest           *int64
	}{
		{"DRIVE_CHAT_GIB", "64", &c.chatLimit},
		{"DRIVE_PROFILES_GIB", "2", &c.profileLimit},
		{"DRIVE_RESERVE_GIB", "2", &c.headroom},
	} {
		n, err := strconv.ParseUint(env(spec.name, spec.fallback), 10, 30)
		if err != nil || (n == 0 && spec.dest != &c.headroom) {
			return c, errors.New("invalid HARMONY_" + spec.name)
		}
		*spec.dest = int64(n) << 30
	}
	return c, nil
}

func (c *configuration) readStorageConfig() error {
	dst, err := configuredStore()
	if err != nil {
		return err
	}
	if dst != nil {
		c.cloud, err = readDriveLimits()
		if err != nil {
			return err
		}
		c.cloud.store = dst
		c.cloud.folder = env("DRIVE_FOLDER", "Harmony Private Storage")
	}
	if folder := env("BACKUP_DIR", ""); folder != "" {
		n, err := strconv.ParseUint(env("BACKUP_MIB", "256"), 10, 32)
		if err != nil || n == 0 || n > 953674 {
			return errors.New("invalid HARMONY_BACKUP_MIB")
		}
		c.snapshots = backupOptions{Folder: folder, Recipient: env("BACKUP_RECIPIENT", ""), AgePath: env("BACKUP_AGE", "age"), Limit: int64(n) << 20}
		if !filepath.IsAbs(folder) || c.snapshots.Recipient == "" {
			return errors.New("private absolute backup directory and recipient required")
		}
	}
	return nil
}
func (s *server) driveEnabled() bool { return s.cloud.store != nil }

func metaBytes(tx *bolt.Tx, key string) (int64, error) {
	n, err := get[int64](tx, meta, key)
	if err == missing {
		return 0, nil
	}
	if n < 0 {
		return 0, errors.New("invalid byte count")
	}
	return n, err
}
func bumpBytes(tx *bolt.Tx, key string, delta int64) error {
	n, err := metaBytes(tx, key)
	if err != nil {
		return err
	}
	if n+delta < 0 {
		return errors.New("invalid storage change")
	}
	return put(tx, meta, key, n+delta)
}
func (s *server) initStorage() error {
	s.workers.kick = make(chan struct{}, 1)
	s.workers.done = make(chan struct{})
	if s.snapshots.Folder != "" {
		dst, err := openBackupStorage(s.snapshots.Folder)
		if err != nil {
			return err
		}
		s.workers.backups = dst
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{driveLocations, driveQueue, driveClass} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		if !s.driveEnabled() {
			if k, _ := tx.Bucket([]byte(driveLocations)).Cursor().First(); k != nil {
				return errors.New("this database uses Drive storage. Restore its credentials before starting")
			}
			return nil
		}
		// Repair the work queue on migration and after interrupted writes. Neither
		// the credentials nor any agent or OAuth state belong in the database.
		var profiles, offsite int64
		for _, bucket := range []string{uploads, files} {
			err := tx.Bucket([]byte(bucket)).ForEach(func(k, v []byte) error {
				var f fileEntry
				if err := json.Unmarshal(v, &f); err != nil {
					return err
				}
				fid := string(k)
				if !validID(fid) || f.File.ID != fid || f.File.Size <= 0 || f.File.Size > maxFile {
					return errors.New("invalid stored file metadata")
				}
				if f.Profile != "" {
					profiles += f.File.Size
					if err := put(tx, driveClass, fid, true); err != nil {
						return err
					}
				}
				if bucket == uploads {
					return nil
				}
				ref, err := get[driveRef](tx, driveLocations, fid)
				if err != nil && err != missing {
					return err
				}
				if ref.Hash != "" {
					if !validBackupRef(ref) {
						return errors.New("invalid Drive mapping")
					}
					offsite += f.File.Size
					if _, err := os.Stat(s.filePath(fid)); errors.Is(err, os.ErrNotExist) {
						return remove(tx, driveQueue, fid)
					}
					return put(tx, driveQueue, fid, "evict")
				}
				return put(tx, driveQueue, fid, "store")
			})
			if err != nil {
				return err
			}
		}
		if err := tx.Bucket([]byte(garbage)).ForEach(func(k, v []byte) error {
			var n int64
			if err := json.Unmarshal(v, &n); err != nil {
				return err
			}
			fid := string(k)
			if tx.Bucket([]byte(driveClass)).Get(k) != nil {
				profiles += n
			}
			if tx.Bucket([]byte(driveLocations)).Get(k) == nil {
				return remove(tx, driveQueue, fid)
			}
			ref, err := get[driveRef](tx, driveLocations, fid)
			if err != nil {
				return err
			}
			if ref.Hash != "" {
				offsite += n
			}
			return put(tx, driveQueue, fid, "delete")
		}); err != nil {
			return err
		}
		if err := put(tx, meta, "profilesSize", profiles); err != nil {
			return err
		}
		return put(tx, meta, "offsite", offsite)
	})
}
func (s *server) reserveCloud(tx *bolt.Tx, f fileEntry) error {
	if !s.driveEnabled() {
		return nil
	}
	total, err := metaBytes(tx, "bytes")
	if err != nil {
		return err
	}
	profiles, err := metaBytes(tx, "profilesSize")
	if err != nil {
		return err
	}
	remote, err := metaBytes(tx, "offsite")
	if err != nil {
		return err
	}
	if profiles > total || remote > total {
		return errors.New("invalid file counters")
	}
	n := f.File.Size
	if s.storageLimit > 0 && n > s.storageLimit-(total-remote) {
		return problem(507, "The temporary upload space is full. Wait for files to move to storage and try again.")
	}
	st := &s.workers.state
	st.mu.Lock()
	noRoom := st.quotaKnown && n > st.free-(total-remote)
	st.mu.Unlock()
	if noRoom {
		return problem(507, "The storage reserve would be exceeded. Free some space and try again.")
	}
	if f.Profile != "" {
		if n > s.cloud.profileLimit-profiles {
			return problem(507, "The profile media limit has been reached.")
		}
		if err := bumpBytes(tx, "profilesSize", n); err != nil {
			return err
		}
		return put(tx, driveClass, f.File.ID, true)
	}
	if n > s.cloud.chatLimit-(total-profiles) {
		return problem(507, "The shared attachment limit has been reached.")
	}
	return nil
}
func (s *server) releaseStorage(tx *bolt.Tx, fid string, n int64) error {
	if s.driveEnabled() && tx.Bucket([]byte(driveClass)).Get([]byte(fid)) != nil {
		if err := bumpBytes(tx, "profilesSize", -n); err != nil {
			return err
		}
		if err := remove(tx, driveClass, fid); err != nil {
			return err
		}
	}
	return s.reserve(tx, -n)
}
func (s *server) publishFile(tx *bolt.Tx, f fileEntry) error {
	if err := put(tx, files, f.File.ID, f); err != nil {
		return err
	}
	if s.driveEnabled() {
		if err := put(tx, driveQueue, f.File.ID, "store"); err != nil {
			return err
		}
		tx.OnCommit(s.wakeStorage)
	}
	return nil
}
func (s *server) wakeStorage() {
	select {
	case s.workers.kick <- struct{}{}:
	default:
	}
}
func (s *server) noteCloud(why string) {
	st := &s.workers.state
	st.mu.Lock()
	defer st.mu.Unlock()
	st.problem = why
	st.ready = why == ""
	st.lastCheck = time.Now().Unix()
}
func (s *server) checkDrive(ctx context.Context, need int64) error {
	if err := s.bindDrive(ctx); err != nil {
		return err
	}
	c := s.cloud
	limit, used, err := c.store.Quota(ctx)
	if err != nil {
		return err
	}
	st := &s.workers.state
	st.mu.Lock()
	st.quotaKnown = true
	st.free = 0
	if limit > 0 && used >= 0 && limit-used >= c.headroom {
		st.free = limit - used - c.headroom
	}
	st.mu.Unlock()
	if limit <= 0 || used < 0 || limit-used < c.headroom+need {
		return errors.New("headroom unavailable")
	}
	return nil
}

// Only the serialized storage worker resolves folder names. Check the binding
// before cleanup too. A different account can return 404 for every object.
// Deletions must stay available even when no upload headroom remains.
func (s *server) bindDrive(ctx context.Context) error {
	c := s.cloud
	st := &s.workers.state
	if st.dm != "" && st.profiles != "" {
		return nil
	}
	root, err := c.store.Folder(ctx, "root", c.folder)
	if err != nil {
		return err
	}
	// Bind the DB to a specific app-created root. Prevent account switches
	// from silently uploading ciphertext into a different Drive.
	if err = s.db.Update(func(tx *bolt.Tx) error {
		old, err := get[string](tx, meta, "driveRoot")
		if err == missing {
			return put(tx, meta, "driveRoot", root)
		}
		if err != nil {
			return err
		}
		if old != root {
			return errors.New("Drive folder identity changed")
		}
		return nil
	}); err != nil {
		return err
	}
	if st.dm, err = c.store.Folder(ctx, root, "Attachments"); err != nil {
		return err
	}
	st.profiles, err = c.store.Folder(ctx, root, "Profiles")
	return err
}
func (s *server) cloudAction(ctx context.Context, fid string) error {
	if !validID(fid) {
		return errors.New("invalid work record")
	}
	var f fileEntry
	var ref driveRef
	var action string
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		if action, err = get[string](tx, driveQueue, fid); err != nil {
			return err
		}
		ref, err = get[driveRef](tx, driveLocations, fid)
		if err != nil && err != missing {
			return err
		}
		if action == "delete" {
			if tx.Bucket([]byte(garbage)).Get([]byte(fid)) == nil || ref.ID == "" {
				return errors.New("invalid cleanup record")
			}
			return nil
		}
		f, err = get[fileEntry](tx, files, fid)
		return err
	})
	if err == missing {
		return nil
	}
	if err != nil {
		return err
	}
	st := &s.workers.state
	dst := s.cloud.store
	if action == "store" && s.shared().Blocked {
		return errSharedPause
	}
	if err = s.bindDrive(ctx); err != nil {
		return err
	}
	if action == "delete" {
		// A single worker serializes Put/Delete. The durable tombstone prevents
		// publication or downloads even if Drive is temporarily unreachable.
		s.workers.streams.invalidate(fid)
		if err = dst.Delete(ctx, ref.ID); err != nil {
			return err
		}
		// Provider quota can lag deletion. Never promise the space until
		// the next successful check, and don't reuse a stale full reading.
		st.mu.Lock()
		st.quotaKnown = false
		st.mu.Unlock()
		err = s.db.Update(func(tx *bolt.Tx) error {
			n, err := get[int64](tx, garbage, fid)
			if err != nil {
				return err
			}
			if ref.Hash != "" {
				if err = bumpBytes(tx, "offsite", -n); err != nil {
					return err
				}
			}
			if err = remove(tx, driveLocations, fid); err != nil {
				return err
			}
			return remove(tx, driveQueue, fid)
		})
		if err != nil {
			return err
		}
		unlock := s.lockFile(fid)
		defer unlock()
		if err = s.purgeFile(fid); err != nil {
			// The remote job is complete. A local sharing violation still
			// needs a retry without waiting for the next hourly sweep.
			select {
			case s.retryCleanup <- struct{}{}:
			default:
			}
		}
		return err
	}
	if action != "store" && action != "evict" {
		return errors.New("unknown transfer state")
	}
	if ref.Hash == "" {
		if action != "store" {
			return errors.New("unverified transfer")
		}
		transfer := dst.Put
		var existingHash string
		if verifier, ok := dst.(interface {
			Verify(context.Context, string, string, string, string, int64) (string, error)
		}); ok && ref.ID != "" {
			// A crash can lose the final acknowledgement after the provider
			// has charged the bytes. Stat avoids rehashing a missing object.
			n, sum, statErr := dst.Stat(ctx, ref.ID)
			switch {
			case statErr == nil:
				if n != f.File.Size || !backupHash(sum) {
					return errors.New("storage checksum or size mismatch")
				}
				// Require a read-only comparison with the local ciphertext.
				// Even a concurrent remote removal cannot bypass the reserve.
				transfer = verifier.Verify
				existingHash = sum
			case !errors.Is(statErr, driveapi.ErrNotFound):
				return statErr
			}
		}
		if existingHash == "" {
			if err = s.checkDrive(ctx, f.File.Size); err != nil {
				return err
			}
		}
		if ref.ID == "" {
			if ref.ID, err = dst.GenerateID(ctx); err != nil {
				return err
			}
			err = s.db.Update(func(tx *bolt.Tx) error {
				if tx.Bucket([]byte(files)).Get([]byte(fid)) == nil {
					return missing
				}
				return put(tx, driveLocations, fid, ref)
			})
			if err == missing {
				return nil
			}
			if err != nil {
				return err
			}
		}
		folder := st.dm
		if f.Profile != "" {
			folder = st.profiles
		}
		if s.sharedQuotaFile != "" {
			budget := s.shared()
			if budget.Blocked {
				return errSharedPause
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			detach := context.AfterFunc(budget.flow, cancel)
			defer func() { detach(); cancel() }()
		}
		hash, err := transfer(ctx, ref.ID, folder, fid+".bin", s.filePath(fid), f.File.Size)
		if err != nil {
			if s.shared().Blocked {
				return errSharedPause
			}
			return err
		}
		ref.Hash = hash
		if !validBackupRef(ref) || existingHash != "" && existingHash != hash {
			return errors.New("object verification failed")
		}
		err = s.db.Update(func(tx *bolt.Tx) error {
			if tx.Bucket([]byte(files)).Get([]byte(fid)) == nil {
				return missing
			}
			if err := bumpBytes(tx, "offsite", f.File.Size); err != nil {
				return err
			}
			if err := put(tx, driveLocations, fid, ref); err != nil {
				return err
			}
			return put(tx, driveQueue, fid, "evict")
		})
		if err == missing {
			return nil
		}
		if err != nil {
			return err
		}
		st.mu.Lock()
		if existingHash == "" {
			st.free = max(0, st.free-f.File.Size)
		} else {
			// The account balance may already include this object. Ask the
			// provider for a fresh balance instead of deducting it again.
			st.quotaKnown = false
		}
		st.mu.Unlock()
	} else {
		// After a crash or a Windows sharing violation recheck the remote copy
		// before retrying eviction. An unsuccessful check keeps local data.
		size, hash, err := dst.Stat(ctx, ref.ID)
		if err != nil {
			return err
		}
		if size != f.File.Size || hash != ref.Hash {
			return errors.New("storage checksum mismatch")
		}
	}
	if err = os.Remove(s.filePath(fid)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(files)).Get([]byte(fid)) == nil {
			return nil
		}
		return remove(tx, driveQueue, fid)
	})
}
func (s *server) syncDrive(ctx context.Context) error {
	// Search ahead for deletes even after filling the store batch. Bound both
	// the scan and the number of transfers. A bad prefix must not starve newer
	// files, so advance to the first unselected key even on a failed batch.
	const batch, scanLimit = 24, 96
	var deletes, stores []string
	var next string
	var pending error
	err := s.db.View(func(tx *bolt.Tx) error {
		cur := tx.Bucket([]byte(driveQueue)).Cursor()
		k, v := cur.Seek([]byte(s.workers.cursor))
		if k == nil {
			k, v = cur.First()
		}
		first := string(k)
		for scanned := 0; k != nil; scanned++ {
			if scanned == scanLimit || len(deletes) == batch {
				if next == "" {
					next = string(k)
				}
				break
			}
			switch {
			case string(v) == "\"delete\"":
				deletes = append(deletes, string(k))
			case len(stores) == batch:
				if next == "" {
					next = string(k)
				}
			case tx.Bucket([]byte(files)).Get(k) == nil:
				// Back off on orphaned jobs instead of spinning on a no-op.
				pending = errors.New("missing queued file")
			default:
				stores = append(stores, string(k))
			}
			k, v = cur.Next()
			if k == nil {
				k, v = cur.First()
			}
			if string(k) == first {
				break
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.workers.cursor = next
	for _, fid := range append(deletes, stores...) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		run, cancel := context.WithTimeout(ctx, 6*time.Hour)
		err = s.cloudAction(run, fid)
		cancel()
		if err != nil {
			pending = err
		}
	}
	if next != "" && pending == nil {
		s.wakeStorage()
	}
	return pending
}
func (s *server) runStorage() {
	defer close(s.workers.done)
	defer s.workers.streams.close()
	if !s.driveEnabled() && s.workers.backups == nil {
		return
	}
	var nextCheck, nextTry time.Time
	wait := time.NewTimer(0)
	defer wait.Stop()
	backoff := 15 * time.Second
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.workers.kick:
		case <-wait.C:
		}
		now := time.Now()
		delay := time.Hour
		queueSynced := false
		meterWaiting := false
		if s.driveEnabled() {
			var err error
			if now.After(nextTry) {
				err = s.syncDrive(s.ctx)
				queueSynced = err == nil
				st := &s.workers.state
				st.mu.Lock()
				known := st.quotaKnown
				st.mu.Unlock()
				if err == nil && (!known || time.Now().After(nextCheck)) {
					ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
					err = s.checkDrive(ctx, 0)
					cancel()
					if err == nil {
						nextCheck = time.Now().Add(time.Hour)
					}
				}
				if err == errSharedPause {
					// The meter will wake us on recovery. Continue to service
					// deletions while new file transfers are paused.
					meterWaiting = true
					s.noteCloud(s.shared().reason())
					nextTry = time.Time{}
					nextCheck = time.Now().Add(15 * time.Minute)
				} else if err != nil && s.ctx.Err() == nil {
					s.noteCloud("Sync paused. New files stay encrypted on this server until the next retry.")
					nextTry = time.Now().Add(backoff)
					backoff = min(15*time.Minute, backoff*2)
					log.Print("Drive storage delayed. Keeping local ciphertext and retrying.")
				} else if err == nil {
					s.noteCloud("")
					backoff = 15 * time.Second
					nextTry = time.Time{}
				}
			}
			if !nextTry.IsZero() {
				delay = min(delay, max(time.Second, time.Until(nextTry)))
			} else {
				delay = min(delay, max(time.Second, time.Until(nextCheck)))
			}
		}
		// A failed quota probe after an empty queue must not block a local
		// snapshot. Its read transaction separately checks every mapping.
		if s.workers.backups != nil && !meterWaiting && s.ctx.Err() == nil && (nextTry.IsZero() || queueSynced) {
			delay = min(delay, s.backupCycle())
		}
		wait.Reset(delay)
	}
}
func (s *server) backupCycle() time.Duration {
	st := &s.workers.state
	st.mu.Lock()
	next := st.checkBackup
	st.mu.Unlock()
	if time.Now().Before(next) {
		return min(time.Hour, time.Until(next))
	}
	// An empty install has nothing to archive. Leave checkBackup unset
	// so the first owner's post-commit wake can run immediately, even if
	// registration races this read. The timer is only a fallback.
	var registered bool
	err := s.db.View(func(tx *bolt.Tx) error {
		k, _ := tx.Bucket([]byte(accounts)).Cursor().First()
		registered = k != nil
		return nil
	})
	if err == nil && !registered {
		return time.Minute
	}
	cfg := s.snapshots
	dst := s.workers.backups
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Minute)
	defer cancel()
	var size, at int64
	if err == nil {
		size, at, err = backupStats(ctx, dst, cfg.Folder)
	}
	if err == nil && time.Since(time.Unix(at, 0)) >= 24*time.Hour {
		err = s.backupDrive(ctx, dst, cfg)
		if err == nil {
			size, at, err = backupStats(ctx, dst, cfg.Folder)
		}
	}
	delay := time.Hour
	if errors.Is(err, errBackupPending) {
		// Let a new batch commit its remote references first. A fresh
		// publish just before the read transaction can also land here.
		return 15 * time.Second
	}
	if err != nil {
		log.Print("Encrypted snapshot deferred. Check storage and recipient configuration.")
	}
	if at > 0 && err == nil {
		delay = max(time.Minute, time.Until(time.Unix(at, 0).Add(24*time.Hour)))
	}
	st.mu.Lock()
	st.backupFailed = err != nil
	st.backupAt = at
	st.backupBytes = size
	st.checkBackup = time.Now().Add(delay)
	st.mu.Unlock()
	return min(delay, time.Hour)
}
