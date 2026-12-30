package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	// 16 bytes of authentication overhead for each 4 MiB of plaintext.
	plainLimit int64 = 16 << 30
	plainChunk int64 = 4 << 20
	maxFile    int64 = plainLimit + (plainLimit/plainChunk)*16
	maxChunk   int64 = 8 << 20
	binaryType       = "application/octet-stream"
)

type fileEntry struct {
	File         attachment
	From         string
	To           string
	Offset       int64
	Profile      string        `json:",omitempty"`
	Audience     groupAudience `json:",omitempty"`
	leaseExpires int64         // Read-only snapshot from the separate group lease.
}
type offsetResponse struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
}

func (s *server) filePath(id string) string { return filepath.Join(s.dir, "files", id+".bin") }

func fileStripe(id string) byte { return sha256.Sum256([]byte(id))[0] }
func (s *server) fileLock(id string) *sync.Mutex {
	return &s.locks[fileStripe(id)]
}
func (s *server) lockFile(id string) func() {
	mu := s.fileLock(id)
	mu.Lock()
	return mu.Unlock
}

// Reserve the entire declared size. Publishing moves metadata atomically
// and keeps the same file, so a 16 GiB upload needs no second copy.
func (s *server) reserve(tx *bolt.Tx, delta int64) error {
	used, err := get[int64](tx, meta, "bytes")
	if err != nil && err != missing {
		return err
	}
	if delta > 0 && (used > math.MaxInt64-delta || (!s.driveEnabled() && s.storageLimit > 0 && used+delta > s.storageLimit)) {
		return problem(507, "This server has no space left for that file.")
	}
	if used+delta < 0 {
		return errors.New("negative attachment byte count")
	}
	return put(tx, meta, "bytes", used+delta)
}

func (s *server) createUpload(w http.ResponseWriter, r *http.Request, who identity) error {
	var in struct {
		Peer    string `json:"peer"`
		Profile string `json:"profile"`
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		Type    string `json:"type"` // Client metadata is never used to serve the file.
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.Size <= 16 {
		return problem(400, "Invalid file size.")
	}
	if in.Size > maxFile {
		return problem(413, "Each file can be up to 16 GiB.")
	}
	if in.Profile != "" && (in.Peer != "" || (in.Profile != "avatar" && in.Profile != "banner")) {
		return problem(400, "Choose either a DM recipient or an avatar or banner upload.")
	}
	entry := fileEntry{From: who.UID, To: in.Peer, Profile: in.Profile, File: attachment{ID: id(), Name: "encrypted.bin", Size: in.Size, Type: binaryType}}
	path := s.filePath(entry.File.ID)
	created := false
	group := validGroupID(entry.To)
	var recipients []string
	if group {
		if err := s.expireGroupTransfers(time.Now(), entry.To); err != nil {
			return err
		}
		s.events.Lock()
	}
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		// The meter may have paused during the reservation request body.
		if q := s.shared(); q.Blocked {
			return problem(http.StatusLocked, q.reason())
		}
		if in.Profile != "" {
			if err := activeAccount(tx, who.UID); err != nil {
				return err
			}
		} else if group {
			var err error
			recipients, err = startGroupTransfer(tx, entry)
			if err != nil {
				return err
			}
		} else if err := checkDestination(tx, who.UID, in.Peer); err != nil {
			return err
		}
		n := 0
		var pending uint64
		if err := tx.Bucket([]byte(uploads)).ForEach(func(k, v []byte) error {
			current, err := get[fileEntry](tx, uploads, string(k))
			if err != nil {
				return err
			}
			if current.From == who.UID {
				n++
			}
			// The free-space reading already excludes bytes on disk. Count
			// only the unwritten portion of each outstanding reservation.
			left := current.File.Size - current.Offset
			if left < 0 || uint64(left) > math.MaxUint64-pending {
				return insufficientSpace
			}
			pending += uint64(left)
			return nil
		}); err != nil {
			return err
		}
		if n >= 32 {
			return problem(429, "Finish or cancel an existing upload first.")
		}
		if err := s.reserveCloud(tx, entry); err != nil {
			return err
		}
		if err := s.reserve(tx, in.Size); err != nil {
			return err
		}
		if err := s.checkSpace(pending, uint64(in.Size)); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		created = true
		if err = f.Close(); err != nil {
			return err
		}
		return put(tx, uploads, entry.File.ID, entry)
	})
	if group {
		if err == nil {
			s.announceTransfer(entry.To, entry.From, recipients)
		}
		s.events.Unlock()
	}
	if err != nil {
		if created {
			_ = os.Remove(path)
		}
		return err
	}
	return respond(w, offsetResponse{ID: entry.File.ID})
}

// A reservation may predate a visibility change. Check the current audience
// for each user-facing operation, but keep expiry and byte accounting intact.
func uploadVisible(tx *bolt.Tx, entry fileEntry) bool {
	if entry.Profile != "" {
		return entry.To == ""
	}
	if validGroupID(entry.To) {
		_, err := groupAccess(tx, entry.From, entry.To, false)
		return err == nil
	}
	return visiblePair(tx, entry.From, entry.To) && !contactBlocked(tx, entry.From, entry.To)
}

func (s *server) ownUpload(uid, id string) (fileEntry, error) {
	var entry fileEntry
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		entry, err = get[fileEntry](tx, uploads, id)
		if err != nil {
			return err
		}
		if err := activeAccount(tx, uid); err != nil {
			return err
		}
		if entry.From != uid || !uploadVisible(tx, entry) {
			return missing
		}
		if validGroupID(entry.To) {
			lease, err := liveGroupTransfer(tx, entry)
			if err != nil {
				return err
			}
			entry.leaseExpires = lease.Expires
		}
		return nil
	})
	return entry, err
}
func (s *server) uploadStatus(w http.ResponseWriter, r *http.Request, who identity) error {
	id := r.PathValue("id")
	if !validID(id) {
		return missing
	}
	unlock := s.lockFile(id)
	defer unlock()
	entry, err := s.ownUpload(who.UID, id)
	if err != nil {
		return err
	}
	fi, err := os.Stat(s.filePath(id))
	if err != nil {
		return err
	}
	if fi.Size() < entry.Offset {
		return problem(409, "Upload data is incomplete. Reattach the file.")
	}
	return respond(w, offsetResponse{ID: id, Offset: entry.Offset})
}

func (s *server) appendChunk(w http.ResponseWriter, r *http.Request, who identity) error {
	id := r.PathValue("id")
	if !validID(id) {
		return missing
	}
	offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || offset < 0 {
		return problem(400, "Set Upload-Offset to the current number of bytes.")
	}
	if r.ContentLength > maxChunk {
		return problem(413, "Upload chunks can be up to 8 MiB.")
	}
	if r.ContentLength == 0 {
		return problem(400, "Empty upload chunk.")
	}
	unlock := s.lockFile(id)
	defer unlock()
	entry, err := s.ownUpload(who.UID, id)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.filePath(id), os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if offset != entry.Offset || fi.Size() < offset {
		return problem(409, "Upload offset changed. Check the current offset and resume.")
	}
	limit := min(maxChunk, entry.File.Size-offset)
	if limit <= 0 || r.ContentLength > limit {
		return problem(413, "Chunk exceeds the declared file size.")
	}
	// A process crash can leave a partial encrypted block after the last
	// committed offset. Never make the client resume inside that block.
	if fi.Size() > offset {
		if err = f.Truncate(offset); err != nil {
			return err
		}
	}
	// Another process may have consumed disk space since reservation. Count
	// all concurrent chunks before writing, including unknown-length bodies.
	writeLimit := limit
	if r.ContentLength > 0 {
		writeLimit = r.ContentLength
	}
	release, err := s.beginChunk(uint64(writeLimit))
	if err != nil {
		return err
	}
	defer release()
	// A valid PATCH may take up to five minutes to arrive. If an idle
	// group lease is too close to expiry, renew before reading this body
	// as well as after committing it. Ordinary chunks use just one write.
	if validGroupID(entry.To) && entry.leaseExpires <= time.Now().Add(6*time.Minute).Unix() {
		if err = s.updateAs(who, func(tx *bolt.Tx) error { return refreshGroupTransfer(tx, entry) }); err != nil {
			return err
		}
	}
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	body := http.MaxBytesReader(w, r.Body, limit)
	n, err := io.Copy(f, body)
	if err == nil && (n == 0 || (r.ContentLength >= 0 && n != r.ContentLength)) {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		// Sync first, then acknowledge in Bolt. Revoking either participant
		// or signing out during a long transfer invalidates the pending write.
		err = s.updateAs(who, func(tx *bolt.Tx) error {
			if q := s.shared(); q.Blocked {
				return problem(http.StatusLocked, q.reason())
			}
			if tx.Bucket([]byte(uploads)).Get([]byte(id)) == nil || !uploadVisible(tx, entry) {
				return missing
			}
			if validGroupID(entry.To) {
				if err := refreshGroupTransfer(tx, entry); err != nil {
					return err
				}
			}
			entry.Offset = offset + n
			return put(tx, uploads, id, entry)
		})
	}
	if err != nil {
		if undo := f.Truncate(offset); undo != nil {
			return undo
		}
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return problem(413, "Chunk exceeds the remaining size or 8 MiB.")
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return problem(400, "Chunk interrupted. Resume the upload.")
		}
		return err
	}
	return respond(w, offsetResponse{ID: id, Offset: offset + n})
}

func (s *server) abortUpload(w http.ResponseWriter, r *http.Request, who identity) error {
	id := r.PathValue("id")
	if !validID(id) {
		return missing
	}
	unlock := s.lockFile(id)
	defer unlock()
	entry, err := s.ownUpload(who.UID, id)
	if err != nil {
		return err
	}
	if err = s.discard(entry, &who); err != nil {
		return err
	}
	return respond(w, nil)
}

// Caller holds the file lock. Only background expiry has no session.
func (s *server) discard(entry fileEntry, who *identity) error {
	if validGroupID(entry.To) {
		return s.discardGroupUpload(entry, who)
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		if who != nil {
			if err := requireSession(tx, *who); err != nil {
				return err
			}
		}
		if tx.Bucket([]byte(uploads)).Get([]byte(entry.File.ID)) == nil {
			return nil
		}
		// Do not unlink a pending file until the cancelling session has
		// been checked under the same writer lock as logout.
		if err := os.Remove(s.filePath(entry.File.ID)); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := remove(tx, uploads, entry.File.ID); err != nil {
			return err
		}
		return s.releaseStorage(tx, entry.File.ID, entry.File.Size)
	})
}

func (s *server) pruneUploads(now time.Time) error {
	var ids []string
	if err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(uploads)).ForEach(func(k, v []byte) error {
			ids = append(ids, string(k))
			return nil
		})
	}); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		lock := s.fileLock(id)
		if !lock.TryLock() {
			continue
		}
		err := s.expireUpload(id, now)
		lock.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}
func (s *server) expireUpload(id string, now time.Time) error {
	var entry fileEntry
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		entry, err = get[fileEntry](tx, uploads, id)
		return err
	})
	if err == missing {
		return nil
	}
	if err != nil {
		return err
	}
	fi, err := os.Stat(s.filePath(id))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if fi == nil || !now.Before(fi.ModTime().Add(uploadLifetime)) {
		return s.discard(entry, nil)
	}
	return nil
}

func (s *server) prepareAttachment(uid, peer, id string) (fileEntry, error) {
	entry, err := s.ownUpload(uid, id)
	if err != nil {
		return entry, err
	}
	if entry.Profile != "" || entry.To != peer {
		return entry, missing
	}
	f, err := os.Open(s.filePath(id))
	if err != nil {
		return entry, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return entry, err
	}
	if entry.Offset != entry.File.Size || fi.Size() != entry.File.Size {
		return entry, problem(409, "Finish the upload before sending it.")
	}
	return entry, nil
}

func (s *server) download(w http.ResponseWriter, r *http.Request, who identity) error {
	id := r.PathValue("id")
	if !validID(id) {
		return missing
	}
	var entry fileEntry
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		entry, err = get[fileEntry](tx, files, id)
		if err != nil {
			return err
		}
		if entry.Profile != "" {
			if err := activeAccount(tx, who.UID); err != nil {
				return err
			}
			if !visiblePair(tx, entry.From, who.UID) || profileWrap(tx, entry.From, who.UID) == "" {
				return missing
			}
		} else if validGroupID(entry.To) {
			if _, err := groupAccess(tx, who.UID, entry.To, false); err != nil {
				return err
			}
			if entry.Audience.excludes(who.UID) || hasBlock(tx, who.UID, entry.From) {
				return missing
			}
		} else if (entry.From != who.UID && entry.To != who.UID) || !visiblePair(tx, entry.From, entry.To) {
			return missing
		}
		return nil
	})
	if err != nil {
		return err
	}
	f, err := os.Open(s.filePath(id))
	if os.IsNotExist(err) {
		if s.driveEnabled() {
			return s.downloadCloud(w, r, who.UID, entry)
		}
		return missing
	}
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	h := w.Header()
	if strings.Contains(r.Header.Get("Range"), ",") {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", fi.Size()))
		return problem(416, "Request one range at a time.")
	}
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	h.Set("Content-Disposition", "attachment; filename=encrypted.bin")
	h.Set("Content-Type", binaryType)
	h.Set("ETag", strconv.Quote(id))
	http.ServeContent(w, r, entry.File.Name, fi.ModTime(), f)
	return nil
}
