package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

const (
	meta          = "meta"
	accounts      = "accounts"
	names         = "names"
	sessions      = "sessions"
	invites       = "invites"
	conversations = "conversations"
	summaries     = "summaries"
	uploads       = "uploads"
	files         = "files"
	garbage       = "garbage"
	profiles      = "profiles"
	profileKeys   = "profileKeys"

	sessionLifetime = 30 * 24 * time.Hour
	inviteLifetime  = 24 * time.Hour
	uploadLifetime  = 7 * 24 * time.Hour
)

// Bolt contains only metadata. Attachment bytes never pass through the
// database, the WebSocket, or a whole-file memory buffer.
type server struct {
	configuration
	db           *bolt.DB
	hub          hub
	ctx          context.Context
	cancel       context.CancelFunc
	stopped      chan struct{}
	retryCleanup chan struct{}
	passwordJobs chan struct{}
	passwordWait chan struct{}
	passwordCost int
	dummyHash    []byte
	limitsMu     sync.Mutex
	attempts     map[string]window
	// Serialize conversation writes with their notifications. File transfers
	// have separate locks and never wait for a writer while receiving bytes.
	events  sync.Mutex
	locks   [256]sync.Mutex
	disk    diskGuard
	workers cloudWork
	quota   quotaState
}

func openServer(cfg configuration) (*server, error) {
	if err := os.MkdirAll(filepath.Join(cfg.dir, "files"), 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(cfg.dir, "harmony.db"), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("open Harmony database: %w", err)
	}
	s := &server{
		disk:          diskGuard{available: freeDiskBytes},
		configuration: cfg, db: db, stopped: make(chan struct{}), retryCleanup: make(chan struct{}, 1),
		attempts: make(map[string]window), passwordJobs: make(chan struct{}, 2), passwordWait: make(chan struct{}, 20),
		passwordCost: 11, hub: hub{clients: make(map[string]map[*client]struct{})},
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	if err = s.initialize(); err != nil {
		s.cancel()
		_ = db.Close()
		return nil, err
	}
	if err = s.db.View(func(tx *bolt.Tx) error {
		if err := s.hub.loadVisibility(tx); err != nil {
			return err
		}
		return s.hub.loadPolicies(tx)
	}); err != nil {
		s.cancel()
		_ = db.Close()
		return nil, err
	}
	// Equal-cost verification for unknown usernames.
	s.dummyHash, err = bcrypt.GenerateFromPassword([]byte(token()), s.passwordCost)
	if err != nil {
		s.cancel()
		_ = db.Close()
		return nil, err
	}
	if err = s.initStorage(); err != nil {
		s.cancel()
		_ = db.Close()
		return nil, err
	}
	if s.sharedQuotaFile != "" {
		s.refreshShared()
	}
	go s.maintenance()
	go s.runStorage()
	return s, nil
}

func (s *server) close() {
	s.cancel()
	<-s.stopped
	<-s.workers.done
	if err := s.db.Close(); err != nil {
		log.Printf("closing Harmony database: %v", err)
	}
}

func (s *server) ownerLink() string { return filepath.Join(s.dir, "owner-link.txt") }
func (s *server) removeOwnerLink() {
	if err := os.Remove(s.ownerLink()); err != nil && !os.IsNotExist(err) {
		log.Printf("remove spent owner setup link: %v", err)
	}
}
func (s *server) initialize() error {
	// Keep an unspent link valid over service restarts. Only its digest is
	// stored in Bolt. Never send the credential through HTTP or logs.
	setup := ""
	validExisting := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		firstBucket, _ := tx.Cursor().First()
		fresh := firstBucket == nil
		for _, name := range []string{meta, accounts, names, sessions, invites, conversations, summaries, uploads, files, garbage, profiles, profileKeys, groupRecords, groupSets, groupRoster, groupTransfers, blocks} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		// Public, deployment-specific domain separation for the client's
		// sign-in derivation. Moving the same DB to a new host preserves it.
		settings := tx.Bucket([]byte(meta))
		if s.publicLimit < 0 || s.publicLimit > maxPublicMembers {
			return errors.New("invalid public enrollment limit")
		}
		if s.publicLimit > 0 {
			if fresh {
				if err := settings.Put([]byte(enrollmentKey), []byte(enrollmentOpen)); err != nil {
					return err
				}
			} else if settings.Get([]byte(enrollmentKey)) == nil {
				return errors.New("cannot enable public enrollment on a private database: choose a fresh HARMONY_DATA directory")
			}
		}
		if settings.Get([]byte("authSalt")) == nil {
			if err := settings.Put([]byte("authSalt"), []byte(token())); err != nil {
				return err
			}
		}
		// On a public server, members can join while the owner link is still
		// outstanding. Reuse it across restarts until the owner redeems it.
		unclaimed := settings.Get([]byte(enrollmentKey)) != nil && settings.Get([]byte("owner")) != nil
		if k, _ := tx.Bucket([]byte(accounts)).Cursor().First(); k == nil || unclaimed {
			link, err := os.ReadFile(s.ownerLink())
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			value, ok := strings.CutPrefix(strings.TrimSpace(string(link)), s.origin+"/#invite=")
			stored := tx.Bucket([]byte(meta)).Get([]byte("owner"))
			if ok && len(value) == 64 && hmac.Equal([]byte(digest(value)), stored) {
				validExisting = true
				return nil
			}
			setup = token()
			return tx.Bucket([]byte(meta)).Put([]byte("owner"), []byte(digest(setup)))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if validExisting {
		return nil
	}
	if setup == "" {
		if err := os.Remove(s.ownerLink()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	f, err := os.CreateTemp(s.dir, "owner-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(s.origin + "/#invite=" + setup + "\n")
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), s.ownerLink()); err != nil {
		return err
	}
	return nil
}

func (s *server) maintenance() {
	defer close(s.stopped)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	groupTicker := time.NewTicker(time.Minute)
	defer groupTicker.Stop()
	var meter <-chan time.Time
	if s.sharedQuotaFile != "" {
		poll := time.NewTicker(2 * time.Second)
		defer poll.Stop()
		meter = poll.C
	}
	prune := func() {
		if err := s.prune(time.Now()); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("storage maintenance: %v", err)
		}
	}
	prune()
	// Normally no timer is active. A blocked unlink (e.g. an open Windows
	// media stream) gets a quick retry, with backoff for persistent failures.
	var retry <-chan time.Time
	delay := time.Second
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			prune()
		case <-meter:
			s.refreshShared()
		case now := <-groupTicker.C:
			if err := s.expireGroupTransfers(now, ""); err != nil {
				log.Printf("group upload cleanup: %v", err)
			}
		case <-s.retryCleanup:
			if retry == nil {
				retry = time.After(delay)
			}
		case <-retry:
			retry = nil
			// The initial attempt and regular maintenance already log errors.
			_ = s.purgeGarbage()
			if len(s.retryCleanup) > 0 {
				delay = min(5*time.Minute, delay*2)
			} else {
				delay = time.Second
			}
		}
	}
}

func (s *server) prune(now time.Time) error {
	// Gather keys before deleting so Bolt's cursor cannot skip adjacent keys.
	if err := s.db.Update(func(tx *bolt.Tx) error {
		for _, bucket := range []string{sessions, invites} {
			var expired []string
			b := tx.Bucket([]byte(bucket))
			if err := b.ForEach(func(k, v []byte) error {
				var rec struct{ Expires int64 }
				if err := json.Unmarshal(v, &rec); err != nil {
					return err
				}
				if rec.Expires <= now.Unix() {
					expired = append(expired, string(k))
				}
				return nil
			}); err != nil {
				return err
			}
			for _, key := range expired {
				if err := b.Delete([]byte(key)); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := s.expireGroupTransfers(now, ""); err != nil {
		return err
	}
	if err := s.pruneUploads(now); err != nil {
		return err
	}
	return s.purgeGarbage()
}

func id() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
func token() string { return id() + id() }
func digest(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func validID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func put(tx *bolt.Tx, bucket, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return tx.Bucket([]byte(bucket)).Put([]byte(key), b)
}
func get[T any](tx *bolt.Tx, bucket, key string) (T, error) {
	var v T
	raw := tx.Bucket([]byte(bucket)).Get([]byte(key))
	if raw == nil {
		return v, missing
	}
	err := json.Unmarshal(raw, &v)
	return v, err
}
func remove(tx *bolt.Tx, bucket, key string) error {
	return tx.Bucket([]byte(bucket)).Delete([]byte(key))
}
