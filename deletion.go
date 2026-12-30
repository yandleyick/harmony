package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"

	bolt "go.etcd.io/bbolt"
)

// Move the attachment out of the addressable file index in the very same
// transaction as its message. Keep its space reserved until the OS confirms
// deletion. An open Windows file or a crash can defer unlinking to a retry.
func retireFile(tx *bolt.Tx, bucket string, a attachment) error {
	if b := tx.Bucket([]byte(driveLocations)); b != nil {
		if b.Get([]byte(a.ID)) != nil {
			if err := put(tx, driveQueue, a.ID, "delete"); err != nil {
				return err
			}
		} else if err := remove(tx, driveQueue, a.ID); err != nil {
			return err
		}
	}
	if err := remove(tx, bucket, a.ID); err != nil {
		return err
	}
	return put(tx, garbage, a.ID, a.Size)
}
func (s *server) purgeGarbage() error {
	var ids []string
	if err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(garbage)).ForEach(func(k, v []byte) error {
			ids = append(ids, string(k))
			return nil
		})
	}); err != nil {
		return err
	}
	var errs []error
	deferred := false
	for _, id := range ids {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		lock := s.fileLock(id)
		if !lock.TryLock() {
			deferred = true
			continue
		}
		err := s.purgeFile(id)
		lock.Unlock()
		if err != nil {
			errs = append(errs, err)
		}
	}
	if deferred || len(errs) > 0 {
		select {
		case s.retryCleanup <- struct{}{}:
		default:
		}
	}
	return errors.Join(errs...)
}

func (s *server) purgeFile(id string) error {
	if s.driveEnabled() {
		var offsite bool
		if err := s.db.View(func(tx *bolt.Tx) error {
			offsite = tx.Bucket([]byte(driveLocations)).Get([]byte(id)) != nil
			return nil
		}); err != nil {
			return err
		}
		if offsite {
			s.wakeStorage()
			return nil
		}
	}
	if err := os.Remove(s.filePath(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		size, err := get[int64](tx, garbage, id)
		if err == missing {
			return nil
		}
		if err != nil {
			return err
		}
		if err = remove(tx, garbage, id); err != nil {
			return err
		}
		return s.releaseStorage(tx, id, size)
	})
}
func (s *server) cleanupRemoved() {
	if err := s.purgeGarbage(); err != nil {
		log.Printf("attachment cleanup deferred: %v", err)
	}
}

func (s *server) deleteMessage(w http.ResponseWriter, r *http.Request, who identity) error {
	mid, peer := r.PathValue("id"), r.URL.Query().Get("peer")
	if !validID(mid) {
		return missing
	}
	s.events.Lock()
	var deleted message
	var recipients []string
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		var err error
		recipients, err = conversationMembers(tx, who.UID, peer, false)
		if err != nil {
			return err
		}
		b := tx.Bucket([]byte(conversations)).Bucket(conversationKey(who.UID, peer))
		if b == nil {
			return missing
		}
		raw := b.Get([]byte(mid))
		if raw == nil {
			return missing
		}
		if err := json.Unmarshal(raw, &deleted); err != nil {
			return err
		}
		if deleted.From != who.UID {
			return problem(403, "Only the sender can delete this message.")
		}
		if err := b.Delete([]byte(mid)); err != nil {
			return err
		}
		if deleted.File != nil {
			if err := retireFile(tx, files, *deleted.File); err != nil {
				return err
			}
		}
		visible := recipients[:0]
		for _, uid := range recipients {
			if hiddenGroupPost(tx, uid, &deleted) {
				continue
			}
			visible = append(visible, uid)
			partner := conversationPeer(uid, who.UID, peer)
			state, err := loadSummary(tx, uid, partner)
			if err != nil {
				return err
			}
			if state.Last != nil && state.Last.ID == mid {
				state.Last, _, err = visibleTail(tx, b, uid, nil)
				if err != nil {
					return err
				}
			}
			if uid != deleted.From && state.Read < mid && state.Unread > 0 {
				state.Unread--
			}
			if err = put(tx, summaries, uid+partner, state); err != nil {
				return err
			}
		}
		recipients = visible
		return nil
	})
	if err == nil {
		for _, uid := range recipients {
			s.hub.deliver(map[string]any{"type": "deleted", "peer": conversationPeer(uid, who.UID, peer), "id": mid}, uid)
		}
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	if deleted.File != nil {
		s.cleanupRemoved()
	}
	return respond(w, nil)
}

// A revoked account keeps its ID, public key and name so surviving readers
// can authenticate old history. Its sign-in data, sessions, and all pending
// transfers in either direction are removed. Its name cannot be reused.
func (s *server) revoke(w http.ResponseWriter, r *http.Request, who identity) error {
	uid := r.PathValue("id")
	if !validID(uid) {
		return missing
	}
	s.events.Lock()
	var revoked user
	var hadProfile bool
	var groupChanges []groupChange
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		owner, err := get[account](tx, accounts, who.UID)
		if err != nil {
			return err
		}
		if !visiblePair(tx, who.UID, uid) {
			return missing
		}
		if !owner.User.Owner {
			return problem(403, "Only the owner can remove members.")
		}
		target, err := get[account](tx, accounts, uid)
		if err != nil {
			return err
		}
		if target.User.Owner {
			return problem(403, "The owner cannot be removed.")
		}
		if target.User.Revoked {
			revoked = target.User
			return nil
		}
		target.User.Revoked = true
		target.Admin, target.Banned, target.Muted, target.Deafened = false, false, false, false
		hadProfile = target.User.Profile != ""
		if err := removeMemberProfiles(tx, uid); err != nil {
			return err
		}
		target.User.Profile = ""
		target.Hash = nil
		target.Backup = ""
		revoked = target.User
		if err = put(tx, accounts, uid, target); err != nil {
			return err
		}
		groupChanges, err = revokeGroupAccess(tx, uid)
		if err != nil {
			return err
		}
		return dropMemberAccess(tx, uid)
	})
	if err == nil {
		s.hub.revoke(revoked)
		if hadProfile {
			s.hub.profile(uid, "", nil)
		}
		s.notifyGroupRevocation(groupChanges)
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	s.cleanupRemoved()
	return respond(w, nil)
}

func dropMemberAccess(tx *bolt.Tx, uid string) error {
	// Revoke unused invitations and login sessions in the same write
	// as the account. Existing children keep their accounts and history.
	for _, bucket := range []string{sessions, invites} {
		var revokedKeys []string
		if err := tx.Bucket([]byte(bucket)).ForEach(func(k, v []byte) error {
			var record session
			if err := json.Unmarshal(v, &record); err != nil {
				return err
			}
			if record.UID == uid {
				revokedKeys = append(revokedKeys, string(k))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range revokedKeys {
			if err := remove(tx, bucket, key); err != nil {
				return err
			}
		}
	}
	var pending []attachment
	if err := tx.Bucket([]byte(uploads)).ForEach(func(k, v []byte) error {
		var entry fileEntry
		if err := json.Unmarshal(v, &entry); err != nil {
			return err
		}
		if entry.From == uid || entry.To == uid {
			pending = append(pending, entry.File)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, file := range pending {
		if err := retireFile(tx, uploads, file); err != nil {
			return err
		}
	}
	return nil
}
