package main

import (
	"encoding/json"
	"net/http"
	"slices"

	bolt "go.etcd.io/bbolt"
)

// Each direction is independent. Only the account that created a block can
// remove it. IDs are fixed width, so a concatenation has one interpretation.
const blocks = "blocks"

func hasBlock(tx *bolt.Tx, from, to string) bool {
	b := tx.Bucket([]byte(blocks))
	return b != nil && b.Get([]byte(from+to)) != nil
}

func contactBlocked(tx *bolt.Tx, a, b string) bool {
	return hasBlock(tx, a, b) || hasBlock(tx, b, a)
}

func (s *server) block(w http.ResponseWriter, r *http.Request, who identity) error {
	var in struct {
		ID      string `json:"id"`
		Blocked *bool  `json:"blocked"`
	}
	if err := decodeBounded(w, r, &in, 1024); err != nil {
		return err
	}
	if !validID(in.ID) || in.ID == who.UID || in.Blocked == nil {
		return problem(400, "Choose another account and specify the block setting.")
	}

	// Order changes with message publication, new groups, and signal policy.
	// Never wait for a chunk's file lock while holding events or a DB writer.
	s.events.Lock()
	changed, cleanup := false, false
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		if err := checkPeer(tx, who.UID, in.ID); err != nil {
			return err
		}
		if hasBlock(tx, who.UID, in.ID) == *in.Blocked {
			return nil
		}
		changed = true
		key := []byte(who.UID + in.ID)
		b := tx.Bucket([]byte(blocks))
		if *in.Blocked {
			if err := b.Put(key, []byte{1}); err != nil {
				return err
			}
			var err error
			cleanup, err = cancelPairTransfers(tx, who.UID, in.ID)
			if err != nil {
				return err
			}
		} else if err := b.Delete(key); err != nil {
			return err
		}
		return refreshBlockedGroups(tx, who.UID, in.ID)
	})
	if err == nil && changed {
		s.syncBlock(who.UID, in.ID)
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	if cleanup {
		s.cleanupRemoved()
	}
	return respond(w, map[string]bool{"ok": true})
}

// Retire only unpublished direct transfers between these two accounts.
// A chunk already in flight cannot commit its offset after this transaction.
func cancelPairTransfers(tx *bolt.Tx, a, b string) (bool, error) {
	var pending []attachment
	if err := tx.Bucket([]byte(uploads)).ForEach(func(_, raw []byte) error {
		var item fileEntry
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		if (item.From == a && item.To == b) || (item.From == b && item.To == a) {
			pending = append(pending, item.File)
		}
		return nil
	}); err != nil {
		return false, err
	}
	for _, file := range pending {
		if err := retireFile(tx, uploads, file); err != nil {
			return false, err
		}
	}
	return len(pending) > 0, nil
}

// Blocking changes only the reader's view of an existing group. Keep every
// encrypted message, authenticated roster and read cursor intact. An empty
// author recomputes all of a returning member's groups after an unban.
func refreshBlockedGroups(tx *bolt.Tx, reader, author string) error {
	return eachGroup(tx, reader, func(g groupRecord) error {
		if author != "" && !slices.Contains(g.Members, author) {
			return nil
		}
		b := tx.Bucket([]byte(conversations)).Bucket([]byte(g.ID))
		if b == nil {
			return nil
		}
		state, err := loadSummary(tx, reader, g.ID)
		if err != nil {
			return err
		}
		state.Last, state.Unread, err = visibleTail(tx, b, reader, &state.Read)
		if err != nil {
			return err
		}
		return put(tx, summaries, reader+g.ID, state)
	})
}
