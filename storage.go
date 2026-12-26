package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"

	bolt "go.etcd.io/bbolt"
)

// The final partial block still needs a tag. Never round a near-full volume
// up to a whole file. This is only an estimate until createUpload reserves it.
func plaintextCapacity(space uint64) int64 {
	space = min(space, uint64(maxFile))
	const block = uint64(plainChunk + 16)
	complete, rest := space/block, space%block
	return int64(complete)*plainChunk + max(int64(rest)-16, 0)
}

// Give each member a way to release their own unfinished reservations after a
// tab was closed. Never expose another user's attachment IDs or counterpart.
func (s *server) storage(w http.ResponseWriter, r *http.Request, who identity) error {
	type reservation struct {
		ID     string `json:"id"`
		Size   int64  `json:"size"`
		Offset int64  `json:"offset"`
	}
	pending := []reservation{}
	result := map[string]any{}
	var used, reserved, outstanding, remote, profilesSize int64
	var queued int
	var owner bool
	err := s.db.View(func(tx *bolt.Tx) error {
		a, err := get[account](tx, accounts, who.UID)
		if err != nil {
			return err
		}
		owner = a.User.Owner
		if owner {
			used, err = get[int64](tx, meta, "bytes")
			if err != nil && err != missing {
				return err
			}
			result["used"] = used
			result["limit"] = s.storageLimit
			if s.driveEnabled() {
				if remote, err = metaBytes(tx, "offsite"); err != nil {
					return err
				}
				if profilesSize, err = metaBytes(tx, "profilesSize"); err != nil {
					return err
				}
				queued = tx.Bucket([]byte(driveQueue)).Stats().KeyN
				result["limit"] = s.cloud.chatLimit + s.cloud.profileLimit
			}
		}
		return tx.Bucket([]byte(uploads)).ForEach(func(k, v []byte) error {
			var f fileEntry
			if err := json.Unmarshal(v, &f); err != nil {
				return err
			}
			if owner {
				reserved += f.File.Size
				outstanding += f.File.Size - f.Offset
			}
			if f.From == who.UID && uploadVisible(tx, f) {
				pending = append(pending, reservation{f.File.ID, f.File.Size, f.Offset})
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	if owner {
		result["reserved"] = reserved
		staged := max(0, used-remote)
		st := &s.workers.state
		st.mu.Lock()
		known, cloudRoom := st.quotaKnown, max(0, st.free-staged)
		if s.driveEnabled() {
			result["drive"] = map[string]any{
				"ready": st.ready, "problem": st.problem, "checkedAt": st.lastCheck,
				"verified": remote, "pending": queued,
				"chat": max(0, used-profilesSize), "chatLimit": s.cloud.chatLimit,
				"profiles": profilesSize, "profileLimit": s.cloud.profileLimit,
				"staged": staged, "stageLimit": s.storageLimit, "headroom": s.cloud.headroom,
			}
		}
		if s.workers.backups != nil {
			result["backup"] = map[string]any{
				"limit": s.snapshots.Limit, "used": st.backupBytes, "lastAt": st.backupAt,
				"failed": st.backupFailed, "days": backupDays,
			}
		}
		st.mu.Unlock()
		if free, err := s.disk.available(filepath.Join(s.dir, "files")); err == nil && outstanding >= 0 {
			var room uint64
			if free > s.minFree && free-s.minFree > uint64(outstanding) {
				room = free - s.minFree - uint64(outstanding)
			}
			if s.storageLimit > 0 {
				room = min(room, uint64(max(s.storageLimit-staged, 0)))
			}
			if s.driveEnabled() {
				if known {
					room = min(room, uint64(cloudRoom))
				}
				result["maxProfilePlaintext"] = plaintextCapacity(min(room, uint64(max(0, s.cloud.profileLimit-profilesSize))))
				room = min(room, uint64(max(0, s.cloud.chatLimit-(used-profilesSize))))
			}
			result["maxPlaintext"] = plaintextCapacity(room)
		}
		if s.sharedQuotaFile != "" {
			q := s.shared()
			result["shared"] = q.sharedReport
			if q.Blocked {
				result["maxPlaintext"] = 0
				result["maxProfilePlaintext"] = 0
			}
		}
	}
	result["pending"] = pending
	return respond(w, result)
}
