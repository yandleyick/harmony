package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/yandleyick/harmony/driveapi"
	bolt "go.etcd.io/bbolt"
)

// Limit is the total local ciphertext budget, including the new snapshot.
// Only the public recipient belongs on the server. Restore takes an offline
// identity path explicitly and never needs an identity in the live config.
type backupOptions struct {
	AgePath, Recipient, Folder string
	Limit                      int64
}

const (
	backupCeiling int64 = 1_000_000_000_000
	backupDays          = 7
	backupLayout        = "20060102T150405Z"
	backupPrefix        = "harmony-db-"
)

var (
	backupBudgetError = errors.New("encrypted backup exceeds available backup storage, including retained copies")
	backupInvalid     = errors.New("invalid or incomplete Harmony snapshot")
	backupNative      = regexp.MustCompile("^age1([ac-hj-np-z02-9]{58}|pq1[ac-hj-np-z02-9]+)$")
)

func backupHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil && hash == strings.ToLower(hash)
}

// Unrelated files count toward the reserved budget but are never rotated.
// Both the folder-scoped list and the exact digest-bound name are required.
func backupObject(obj driveapi.Object) bool {
	if obj.ID == "" || obj.Size <= 0 || !backupHash(obj.SHA256) || !strings.HasPrefix(obj.Name, backupPrefix) {
		return false
	}
	stamp, suffix, ok := strings.Cut(strings.TrimPrefix(obj.Name, backupPrefix), "-")
	if !ok || suffix != obj.SHA256+".age" {
		return false
	}
	t, err := time.Parse(backupLayout, stamp)
	return err == nil && t.Format(backupLayout) == stamp
}
func backupTime(obj driveapi.Object) time.Time {
	stamp, _, _ := strings.Cut(strings.TrimPrefix(obj.Name, backupPrefix), "-")
	t, _ := time.Parse(backupLayout, stamp)
	return t
}

func backupInventory(ctx context.Context, dst backupStorage, folder string) ([]driveapi.Object, int64, error) {
	if dst == nil || folder == "" || folder == "root" {
		return nil, 0, errors.New("a dedicated backup folder is required")
	}
	list, err := dst.List(ctx, folder)
	if err != nil {
		return nil, 0, fmt.Errorf("list backup folder: %w", err)
	}
	var total int64
	var eligible []driveapi.Object
	for _, obj := range list {
		if obj.Size < 0 || obj.Size > backupCeiling-total {
			return nil, 0, backupBudgetError
		}
		total += obj.Size
		if backupObject(obj) {
			eligible = append(eligible, obj)
		}
	}
	sort.Slice(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		ta, tb := backupTime(a), backupTime(b)
		if ta.Equal(tb) {
			return a.Created.After(b.Created)
		}
		return ta.After(tb)
	})
	return eligible, total, nil
}

func backupStats(ctx context.Context, dst backupStorage, folder string) (bytes, lastUnix int64, err error) {
	objects, total, err := backupInventory(ctx, dst, folder)
	if err != nil {
		return 0, 0, err
	}
	if len(objects) > 0 {
		lastUnix = backupTime(objects[0]).Unix()
	}
	return total, lastUnix, nil
}

func rotateBackups(ctx context.Context, dst backupStorage, cfg backupOptions, fresh driveapi.Object) error {
	// Re-list after commit. Never rotate after a failed write or checksum error.
	objects, total, err := backupInventory(ctx, dst, cfg.Folder)
	if err != nil {
		return err
	}
	if cfg.Limit < total || cfg.Limit > backupCeiling {
		return backupBudgetError
	}
	// The committed copy and all unrelated files always consume space.
	// Only older, individually verified archives can be reclaimed.
	room := cfg.Limit - total
	found := false
	for _, obj := range objects {
		if obj.ID == fresh.ID {
			found = obj.Name == fresh.Name && obj.Size == fresh.Size && obj.SHA256 == fresh.SHA256
		} else {
			room += obj.Size
		}
	}
	if !found {
		return errors.New("new backup missing from verified folder listing, retention deferred")
	}
	// Reserve a successor and 25% growth, with a 16 MiB cushion at the
	// default budget. If even two equal snapshots cannot coexist, removing
	// older days for space would not help. Keep the normal daily policy.
	if room >= fresh.Size {
		growth := max((fresh.Size+3)/4, min(cfg.Limit/16, int64(16<<20)))
		room -= min(room, fresh.Size+growth)
	}
	keep := map[string]bool{backupTime(fresh).Format("20060102"): true}
	var discard []string
	for _, obj := range objects {
		if obj.ID == fresh.ID {
			continue
		}
		day := backupTime(obj).Format("20060102")
		if len(keep) < backupDays && !keep[day] && obj.Size <= room {
			keep[day] = true
			room -= obj.Size
			continue
		}
		discard = append(discard, obj.ID)
	}
	// Oldest first so an interrupted rotation favors recent recovery points.
	for i := len(discard) - 1; i >= 0; i-- {
		if err := dst.Delete(ctx, discard[i]); err != nil {
			return fmt.Errorf("prune expired Harmony backup: %w", err)
		}
	}
	return nil
}

// Bound disk growth while age produces ciphertext. Backups share the same
// free-space guard as upload chunks. No plaintext spool or in-memory DB copy.
type backupSink struct {
	server *server
	folder string
	target io.Writer
	left   int64
	err    error
}

func (w *backupSink) Write(data []byte) (int, error) {
	if int64(len(data)) > w.left {
		w.err = backupBudgetError
		return 0, w.err
	}
	guard := &w.server.disk
	guard.mu.Lock()
	free, err := guard.available(w.folder)
	nbytes := uint64(len(data))
	if err == nil && (free < w.server.minFree || free-w.server.minFree < guard.writing ||
		free-w.server.minFree-guard.writing < nbytes) {
		err = insufficientSpace
	}
	if err == nil {
		guard.writing += nbytes
	}
	guard.mu.Unlock()
	if err != nil {
		w.err = err
		return 0, err
	}
	defer func() { guard.mu.Lock(); guard.writing -= nbytes; guard.mu.Unlock() }()
	n, err := w.target.Write(data)
	w.left -= int64(n)
	w.err = err
	return n, err
}

func backupAge(ctx context.Context, tool string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tool, args...)
	// Native recipients need no plugin path, user
	// home, OAuth credentials or inherited Harmony environment variables.
	cmd.Env = []string{}
	return cmd
}

func (s *server) encryptBackup(ctx context.Context, cfg backupOptions, out *backupSink) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := backupAge(ctx, cfg.AgePath, "--encrypt", "--recipient", cfg.Recipient)
	cmd.Stdout = out
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("start age: %w", err)
	}
	writer := bufio.NewWriterSize(stdin, 64<<10)
	err = s.db.View(func(tx *bolt.Tx) error { return s.writeBackup(ctx, tx, writer) })
	if err == nil {
		err = writer.Flush()
	}
	if err != nil {
		cancel()
	}
	closeErr := stdin.Close()
	ageErr := cmd.Wait()
	if out.err != nil {
		return out.err
	}
	if err != nil {
		return err
	}
	if ageErr != nil || closeErr != nil {
		return errors.New("age encryption failed, check the public recipient and age version")
	}
	return nil
}

func (s *server) backupDrive(ctx context.Context, dst backupStorage, cfg backupOptions) error {
	if !(filepath.IsAbs(cfg.AgePath) || cfg.AgePath == "age") || len(cfg.Recipient) > 4096 || !backupNative.MatchString(cfg.Recipient) {
		return errors.New("backup requires age and a native age public recipient")
	}
	if cfg.Limit <= 0 || cfg.Limit > backupCeiling {
		return backupBudgetError
	}
	_, used, err := backupInventory(ctx, dst, cfg.Folder)
	if err != nil {
		return err
	}
	if used >= cfg.Limit {
		return backupBudgetError
	}
	id, err := dst.GenerateID(ctx)
	if err != nil {
		return err
	}
	temp, cleanup, err := dst.createLocal(cfg.Folder, id)
	if err != nil {
		return err
	}
	defer cleanup()
	started := time.Now().UTC()
	hash := sha256.New()
	sink := backupSink{server: s, folder: cfg.Folder, target: io.MultiWriter(temp, hash), left: cfg.Limit - used}
	err = s.encryptBackup(ctx, cfg, &sink)
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	size := cfg.Limit - used - sink.left
	if size <= 0 {
		return errors.New("age produced no ciphertext")
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	name := backupPrefix + started.Format(backupLayout) + "-" + sum + ".age"
	// The Bolt read transaction closes before the local checksum pass.
	actual, err := dst.Put(ctx, id, cfg.Folder, name, temp.Name(), size)
	if err != nil {
		return fmt.Errorf("commit encrypted backup: %w", err)
	}
	if actual != sum {
		return errors.New("backup checksum mismatch")
	}
	return rotateBackups(ctx, dst, cfg, driveapi.Object{ID: name, Name: name, Size: size, SHA256: sum})
}
