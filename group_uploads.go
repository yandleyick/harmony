package main

import (
	"encoding/json"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
)

const groupUploadLifetime = 15 * time.Minute

// One durable lease per group spans all accounts, devices, tabs, retries
// and server restarts. It disappears in the same transaction as publication,
// cancellation, expiry or removal of a member of the original roster.
type groupChange struct {
	group      string
	recipients []string
	released   bool
}

func (s *server) announceTransfer(gid, by string, recipients []string) {
	if len(recipients) == 0 || s.hub.directOnly(by) || slices.ContainsFunc(recipients, s.hub.directOnly) {
		return
	}
	s.hub.deliver(map[string]string{"type": "group-upload", "group": gid, "by": by}, recipients...)
}

func startGroupTransfer(tx *bolt.Tx, entry fileEntry) ([]string, error) {
	active, err := groupAccess(tx, entry.From, entry.To, true)
	if err != nil {
		return nil, err
	}
	if tx.Bucket([]byte(groupTransfers)).Get([]byte(entry.To)) != nil {
		return nil, problem(409, "A file is already being uploaded in this group.")
	}
	lease := groupTransfer{ID: entry.File.ID, By: entry.From, Expires: time.Now().Add(groupUploadLifetime).Unix()}
	return active, put(tx, groupTransfers, entry.To, lease)
}

func liveGroupTransfer(tx *bolt.Tx, entry fileEntry) (groupTransfer, error) {
	t, err := get[groupTransfer](tx, groupTransfers, entry.To)
	if err != nil {
		return groupTransfer{}, err
	}
	if t.ID != entry.File.ID || t.By != entry.From || t.Expires <= time.Now().Unix() {
		return groupTransfer{}, missing
	}
	return t, nil
}

func refreshGroupTransfer(tx *bolt.Tx, entry fileEntry) error {
	t, err := liveGroupTransfer(tx, entry)
	if err != nil {
		return err
	}
	t.Expires = time.Now().Add(groupUploadLifetime).Unix()
	return put(tx, groupTransfers, entry.To, t)
}

func retireGroupTransfer(tx *bolt.Tx, gid string, lease groupTransfer) error {
	entry, err := get[fileEntry](tx, uploads, lease.ID)
	if err != nil {
		return err
	}
	if entry.To != gid || entry.From != lease.By || entry.Profile != "" {
		return missing
	}
	if err = retireFile(tx, uploads, entry.File); err != nil {
		return err
	}
	return remove(tx, groupTransfers, gid)
}

// The caller already holds the file lock. It can safely reclaim the bytes
// directly, without racing another request or waiting on its own lock.
func (s *server) discardGroupUpload(entry fileEntry, who *identity) error {
	s.events.Lock()
	var active []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		if who != nil {
			if err := requireSession(tx, *who); err != nil {
				return err
			}
		}
		lease, err := get[groupTransfer](tx, groupTransfers, entry.To)
		if err != nil {
			return err
		}
		if lease.ID != entry.File.ID || lease.By != entry.From {
			return missing
		}
		if who == nil {
			// Background pruning still retires an abandoned lease, even
			// when nobody can open the group or receive a notification.
			var g groupRecord
			g, err = get[groupRecord](tx, groupRecords, entry.To)
			if err != nil {
				return err
			}
			active, err = activeRoster(tx, g)
		} else {
			active, err = groupAccess(tx, entry.From, entry.To, false)
		}
		if err != nil {
			return err
		}
		return retireGroupTransfer(tx, entry.To, lease)
	})
	if err == nil {
		s.announceTransfer(entry.To, "", active)
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	if err = s.purgeFile(entry.File.ID); err != nil {
		select {
		case s.retryCleanup <- struct{}{}:
		default:
		}
	}
	return nil
}

// One read-only scan per minute, plus a targeted check at reservation time.
// Check the same lease again in the writer, since a chunk can finish between
// scanning and committing, or the slot may already belong to another member.
func (s *server) expireGroupTransfers(now time.Time, only string) error {
	candidates := make(map[string]string)
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(groupTransfers))
		consider := func(k, v []byte) error {
			if v == nil {
				return nil
			}
			var t groupTransfer
			if err := json.Unmarshal(v, &t); err != nil {
				return err
			}
			if t.Expires <= now.Unix() {
				candidates[string(k)] = t.ID
			}
			return nil
		}
		if only != "" {
			return consider([]byte(only), b.Get([]byte(only)))
		}
		return b.ForEach(consider)
	})
	if err != nil || len(candidates) == 0 {
		return err
	}
	s.events.Lock()
	var updates []groupChange
	err = s.db.Update(func(tx *bolt.Tx) error {
		for gid, fid := range candidates {
			t, err := get[groupTransfer](tx, groupTransfers, gid)
			if err == missing {
				continue
			}
			if err != nil {
				return err
			}
			if t.ID != fid || t.Expires > now.Unix() {
				continue
			}
			g, err := get[groupRecord](tx, groupRecords, gid)
			if err != nil {
				return err
			}
			active, err := activeRoster(tx, g)
			if err != nil {
				return err
			}
			if err = retireGroupTransfer(tx, gid, t); err != nil {
				return err
			}
			updates = append(updates, groupChange{gid, active, true})
		}
		return nil
	})
	if err == nil {
		for _, u := range updates {
			s.announceTransfer(u.group, "", u.recipients)
		}
	}
	s.events.Unlock()
	if err == nil && len(updates) > 0 {
		s.cleanupRemoved()
	}
	return err
}

// Cancel the entire affected group's unfinished transfer, even if a
// remaining member initiated it. The next send must use the new recipient set.
func revokeGroupAccess(tx *bolt.Tx, uid string) ([]groupChange, error) {
	var changes []groupChange
	err := eachGroup(tx, uid, func(g groupRecord) error {
		active, err := activeRoster(tx, g)
		if err != nil {
			return err
		}
		change := groupChange{group: g.ID, recipients: active}
		lease, err := get[groupTransfer](tx, groupTransfers, g.ID)
		if err != nil && err != missing {
			return err
		}
		if err == nil {
			if err = retireGroupTransfer(tx, g.ID, lease); err != nil {
				return err
			}
			change.released = true
		}
		if err = remove(tx, summaries, uid+g.ID); err != nil {
			return err
		}
		changes = append(changes, change)
		return nil
	})
	return changes, err
}

func (s *server) notifyGroupRevocation(changes []groupChange) {
	seen := map[string]bool{}
	for _, u := range changes {
		if u.released {
			s.announceTransfer(u.group, "", u.recipients)
		}
		for _, uid := range u.recipients {
			seen[uid] = true
		}
	}
	for uid := range seen {
		s.hub.deliver(map[string]string{"type": "groups"}, uid)
	}
}
