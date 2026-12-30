package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
)

type attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Type string `json:"type"`
}
type message struct {
	ID       string        `json:"id"`
	From     string        `json:"from"`
	To       string        `json:"to"`
	Text     string        `json:"text"`
	At       int64         `json:"at"`
	File     *attachment   `json:"file,omitempty"`
	Audience groupAudience `json:"audience,omitempty"`
}

type summary struct {
	Last   *message
	Read   string
	Unread int
}

func loadSummary(tx *bolt.Tx, uid, peer string) (summary, error) {
	v, err := get[summary](tx, summaries, uid+peer)
	if err == missing {
		return summary{}, nil
	}
	return v, err
}

// Direct conversation keys contain both server-issued member IDs. A group
// has an independent, shorter key and an explicit membership check.
func conversationKey(uid, peer string) []byte {
	if validGroupID(peer) {
		return []byte(peer)
	}
	if uid < peer {
		return []byte(uid + peer)
	}
	return []byte(peer + uid)
}
func checkDestination(tx *bolt.Tx, uid, peer string) error {
	if err := checkPeer(tx, uid, peer); err != nil {
		return err
	}
	if err := activeAccount(tx, peer); err != nil {
		if err == unauthenticated {
			return problem(403, "This member has been removed.")
		}
		return err
	}
	if contactBlocked(tx, uid, peer) {
		return problem(403, "Direct contact is unavailable.")
	}
	return nil
}
func checkPeer(tx *bolt.Tx, uid, peer string) error {
	if validGroupID(peer) {
		_, err := groupAccess(tx, uid, peer, false)
		return err
	}
	if err := activeAccount(tx, uid); err != nil {
		return err
	}
	if !validID(peer) || uid == peer || !visiblePair(tx, uid, peer) {
		return missing
	}
	return nil
}

func conversationMembers(tx *bolt.Tx, uid, peer string, write bool) ([]string, error) {
	if validGroupID(peer) {
		return groupAccess(tx, uid, peer, write)
	}
	var err error
	if write {
		err = checkDestination(tx, uid, peer)
	} else {
		err = checkPeer(tx, uid, peer)
	}
	if err != nil {
		return nil, err
	}
	return []string{uid, peer}, nil
}

func conversationPeer(uid, from, to string) string {
	if uid == from || validGroupID(to) {
		return to
	}
	return from
}

// Share the original encrypted roster with the group but hide incoming
// messages from authors this reader blocked. Old direct exchanges remain
// readable and deletable even after either participant stops new contact.
func hiddenGroupPost(tx *bolt.Tx, reader string, m *message) bool {
	return validGroupID(m.To) && (m.Audience.excludes(reader) || reader != m.From && hasBlock(tx, reader, m.From))
}

// For deletion, stop at the first visible post. When changing a block,
// also recount visible unread messages only as far back as the read cursor.
func visibleTail(tx *bolt.Tx, b *bolt.Bucket, reader string, after *string) (*message, int, error) {
	var last *message
	unread := 0
	c := b.Cursor()
	for k, raw := c.Last(); k != nil; k, raw = c.Prev() {
		if last != nil && (after == nil || string(k) <= *after) {
			break
		}
		var m message
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, 0, err
		}
		if hiddenGroupPost(tx, reader, &m) {
			continue
		}
		if last == nil {
			last = &m
		}
		if after != nil && m.From != reader && m.ID > *after {
			unread++
		}
	}
	return last, unread, nil
}

func (s *server) history(w http.ResponseWriter, r *http.Request, who identity) error {
	q := r.URL.Query()
	peer, before := q.Get("peer"), q.Get("before")
	if before != "" && !validID(before) {
		return problem(400, "Invalid message cursor.")
	}
	result := make([]message, 0, 50)
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := checkPeer(tx, who.UID, peer); err != nil {
			return err
		}
		b := tx.Bucket([]byte(conversations)).Bucket(conversationKey(who.UID, peer))
		if b == nil {
			return nil
		}
		c := b.Cursor()
		k, v := c.Last()
		if before != "" {
			k, _ = c.Seek([]byte(before))
			if k == nil {
				k, v = c.Last()
			} else {
				k, v = c.Prev()
			}
		}
		for ; k != nil && len(result) < 50; k, v = c.Prev() {
			var m message
			if err := json.Unmarshal(v, &m); err != nil {
				return err
			}
			if !hiddenGroupPost(tx, who.UID, &m) {
				result = append(result, m)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Reverse(result)
	return respond(w, map[string]any{"messages": result})
}

func (s *server) send(w http.ResponseWriter, r *http.Request, who identity) error {
	var in struct {
		Peer string `json:"peer"`
		Text string `json:"text"`
		File string `json:"file"`
	}
	if err := decodeBounded(w, r, &in, maxGroupEnvelope+2048); err != nil {
		return err
	}
	var envelopes []string
	if validGroupID(in.Peer) {
		var err error
		envelopes, err = groupEnvelopeRecipients(in.Text)
		if err != nil {
			return err
		}
	} else if !encrypted(in.Text, 32000) {
		return problem(400, "An encrypted message of up to 32,000 characters is required.")
	}
	m := message{From: who.UID, To: in.Peer, Text: in.Text}
	var uploaded fileEntry
	if in.File != "" {
		if !validID(in.File) {
			return missing
		}
		unlock := s.lockFile(in.File)
		defer unlock()
		var err error
		uploaded, err = s.prepareAttachment(who.UID, in.Peer, in.File)
		if err != nil {
			return err
		}
		m.File = &uploaded.File
	}
	if err := s.publish(who, &m, uploaded, envelopes); err != nil {
		return err
	}
	return respond(w, m)
}

func (s *server) publish(who identity, m *message, uploaded fileEntry, envelopes []string) error {
	s.events.Lock()
	defer s.events.Unlock()
	var recipients []string
	var visible [4]string
	notified := visible[:0]
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		var err error
		recipients, err = conversationMembers(tx, m.From, m.To, true)
		if err != nil {
			return err
		}
		// Check the exact recipient set again in the committing transaction.
		if validGroupID(m.To) {
			if !slices.Equal(envelopes, recipients) {
				return problem(409, "The group changed. Refresh before sending.")
			}
			m.Audience = audienceForGroup(tx, m.To, recipients)
			uploaded.Audience = m.Audience
		}
		b, err := tx.Bucket([]byte(conversations)).CreateBucketIfNotExists(conversationKey(m.From, m.To))
		if err != nil {
			return err
		}
		seq, err := b.NextSequence()
		if err != nil {
			return err
		}
		m.ID = fmt.Sprintf("%016x%s", seq, id()[:16])
		m.At = time.Now().UnixMilli()
		if m.File != nil {
			if tx.Bucket([]byte(uploads)).Get([]byte(m.File.ID)) == nil {
				return missing
			}
			if validGroupID(m.To) {
				if _, err := liveGroupTransfer(tx, uploaded); err != nil {
					return err
				}
				if err := remove(tx, groupTransfers, m.To); err != nil {
					return err
				}
			}
			if err := remove(tx, uploads, m.File.ID); err != nil {
				return err
			}
			if err := s.publishFile(tx, uploaded); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if err = b.Put([]byte(m.ID), raw); err != nil {
			return err
		}
		for _, uid := range recipients {
			if hiddenGroupPost(tx, uid, m) {
				continue
			}
			notified = append(notified, uid)
			peer := conversationPeer(uid, m.From, m.To)
			state, err := loadSummary(tx, uid, peer)
			if err != nil {
				return err
			}
			state.Last = m
			if uid != m.From {
				state.Unread++
			}
			if err = put(tx, summaries, uid+peer, state); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.hub.deliver(map[string]any{"type": "message", "message": m}, notified...)
		if m.File != nil && validGroupID(m.To) {
			s.announceTransfer(m.To, "", recipients)
		}
	}
	return err
}

func (s *server) markRead(w http.ResponseWriter, r *http.Request, who identity) error {
	var in struct {
		Peer string `json:"peer"`
		ID   string `json:"id"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if !validID(in.ID) {
		return missing
	}
	if err := s.readThrough(who, in.Peer, in.ID); err != nil {
		return err
	}
	return respond(w, nil)
}
func (s *server) readThrough(who identity, peer, cursor string) error {
	s.events.Lock()
	defer s.events.Unlock()
	uid := who.UID
	advanced := false
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		if err := checkPeer(tx, uid, peer); err != nil {
			return err
		}
		b := tx.Bucket([]byte(conversations)).Bucket(conversationKey(uid, peer))
		if b == nil {
			return missing
		}
		raw := b.Get([]byte(cursor))
		if raw == nil {
			return missing
		}
		state, err := loadSummary(tx, uid, peer)
		if err != nil {
			return err
		}
		if validGroupID(peer) && (state.Last == nil || state.Last.ID != cursor) {
			var m message
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			if hiddenGroupPost(tx, uid, &m) {
				return missing
			}
		}
		if cursor <= state.Read {
			return nil
		}
		// The common case needs no traversal. For an older browser tab,
		// subtract only the incoming messages it has actually displayed.
		if state.Last != nil && state.Last.ID == cursor {
			state.Unread = 0
		} else if state.Unread > 0 {
			c := b.Cursor()
			k, v := c.First()
			if state.Read != "" {
				k, v = c.Seek([]byte(state.Read))
				if string(k) == state.Read {
					k, v = c.Next()
				}
			}
			for ; k != nil && string(k) <= cursor; k, v = c.Next() {
				var m message
				if err := json.Unmarshal(v, &m); err != nil {
					return err
				}
				if m.From != uid && state.Unread > 0 && !hiddenGroupPost(tx, uid, &m) {
					state.Unread--
				}
			}
		}
		state.Read = cursor
		advanced = true
		return put(tx, summaries, uid+peer, state)
	})
	if err == nil && advanced {
		s.hub.deliver(map[string]any{"type": "read", "peer": peer, "id": cursor}, uid)
	}
	return err
}
