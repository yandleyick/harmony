package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

// The lobby is separate from all DM groups. Each post has one encrypted body
// and one key envelope per active community member at commit time. APIs
// and live updates expose only the requesting member's envelope.
const lobbyPosts = "communityPosts"
const lobbyPages = 50

type lobbyCipher struct {
	Body string            `json:"body"`
	Keys map[string]string `json:"keys"`
}
type lobbyPost struct {
	ID   string `json:"id"`
	At   int64  `json:"at"`
	From string `json:"from"`
	lobbyCipher
}
type lobbyView struct {
	ID   string `json:"id"`
	At   int64  `json:"at"`
	From string `json:"from"`
	Body string `json:"body"`
	Key  string `json:"key"`
}

func (m lobbyPost) view(uid string) lobbyView {
	return lobbyView{ID: m.ID, At: m.At, From: m.From, Body: m.Body, Key: m.Keys[uid]}
}

// Encode only for connected recipients. A member's current tabs share an
// immutable frame, while another member must receive a different key.
func (h *hub) deliverLobby(m lobbyPost) {
	if h.directOnly(m.From) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for uid, tabs := range h.clients {
		if m.Keys[uid] == "" || h.directOnly(uid) {
			continue
		}
		var data []byte
		for c := range tabs {
			if c.ctx.Err() != nil {
				continue
			}
			if data == nil {
				if len(h.blockEdges) != 0 && h.blockEdges[uid+m.From] {
					break
				}
				data, _ = json.Marshal(struct {
					Type string    `json:"type"`
					Post lobbyView `json:"post"`
				}{"lobby", m.view(uid)})
			}
			c.enqueue(data)
		}
	}
}
func (payload lobbyCipher) valid() bool {
	if !encrypted(payload.Body, 24000) || len(payload.Body) < 58 || len(payload.Keys) == 0 || len(payload.Keys) > 64 {
		return false
	}
	for uid, box := range payload.Keys {
		if !validID(uid) || !encrypted(box, 1024) || len(box) < 58 {
			return false
		}
	}
	return true
}

func checkLobbyRoster(tx *bolt.Tx, keys map[string]string) error {
	// A newly registered or revoked account can change this set between
	// sealing and committing. Refuse rather than silently changing recipients.
	stale := problem(409, "Lobby membership changed. Check the members and send again.")
	n := 0
	err := tx.Bucket([]byte(accounts)).ForEach(func(k, v []byte) error {
		var a account
		if err := json.Unmarshal(v, &a); err != nil {
			return err
		}
		if a.User.ID != string(k) {
			return stale
		}
		if a.User.Revoked || a.Banned || a.OwnerOnly {
			return nil
		}
		if keys[string(k)] == "" {
			return stale
		}
		n++
		return nil
	})
	if err != nil {
		return err
	}
	if n != len(keys) {
		return stale
	}
	return nil
}

func (s *server) postLobby(w http.ResponseWriter, r *http.Request, who identity) error {
	var payload lobbyCipher
	if err := decodeBounded(w, r, &payload, 96<<10); err != nil {
		return err
	}
	if !payload.valid() || payload.Keys[who.UID] == "" {
		return problem(400, "Send an encrypted lobby message for all members.")
	}
	s.events.Lock()
	defer s.events.Unlock()
	m := lobbyPost{From: who.UID, lobbyCipher: payload}
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		if !sharedAccount(tx, who.UID) {
			return missing
		}
		if err := activeAccount(tx, who.UID); err != nil {
			return err
		}
		if err := checkLobbyRoster(tx, payload.Keys); err != nil {
			return err
		}
		b, err := tx.CreateBucketIfNotExists([]byte(lobbyPosts))
		if err != nil {
			return err
		}
		n, err := b.NextSequence()
		if err != nil {
			return err
		}
		m.ID = fmt.Sprintf("%016x%s", n, id()[:16])
		m.At = time.Now().UnixMilli()
		return put(tx, lobbyPosts, m.ID, m)
	})
	if err != nil {
		return err
	}
	s.hub.deliverLobby(m)
	return respond(w, m.view(who.UID))
}

func (s *server) lobbyHistory(w http.ResponseWriter, r *http.Request, who identity) error {
	before := r.URL.Query().Get("before")
	if before != "" && !validID(before) {
		return problem(400, "Invalid lobby cursor.")
	}
	result := make([]lobbyView, 0, lobbyPages)
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := requireSession(tx, who); err != nil {
			return err
		}
		if !sharedAccount(tx, who.UID) {
			return missing
		}
		if err := activeAccount(tx, who.UID); err != nil {
			return err
		}
		b := tx.Bucket([]byte(lobbyPosts))
		if b == nil {
			return nil
		}
		cur := b.Cursor()
		k, v := cur.Last()
		if before != "" {
			if a, _ := cur.Seek([]byte(before)); a != nil {
				k, v = cur.Prev()
			} else {
				k, v = cur.Last()
			}
		}
		visible := make(map[string]bool)
		recipient := []byte(who.UID)
		for ; k != nil && len(result) < lobbyPages; k, v = cur.Prev() {
			// Skip decoding every box in records predating a new member.
			// Escaped JSON from an older backup still gets the full check.
			if !bytes.Contains(v, recipient) && bytes.IndexByte(v, '\\') < 0 {
				continue
			}
			var m lobbyPost
			if err := json.Unmarshal(v, &m); err != nil {
				return err
			}
			// A restored member can have gaps between readable posts.
			if m.Keys[who.UID] == "" {
				continue
			}
			if _, ok := visible[m.From]; !ok {
				visible[m.From] = sharedAccount(tx, m.From) && !hasBlock(tx, who.UID, m.From)
			}
			if !visible[m.From] {
				continue
			}
			result = append(result, m.view(who.UID))
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Reverse(result)
	return respond(w, map[string]any{"messages": result})
}

func (s *server) deleteLobby(w http.ResponseWriter, r *http.Request, who identity) error {
	key := r.PathValue("id")
	if !validID(key) {
		return missing
	}
	s.events.Lock()
	defer s.events.Unlock()
	var recipients []string
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		if !sharedAccount(tx, who.UID) || tx.Bucket([]byte(lobbyPosts)) == nil {
			return missing
		}
		m, err := get[lobbyPost](tx, lobbyPosts, key)
		if err != nil {
			return err
		}
		if m.From != who.UID {
			return missing
		}
		// Old posts may still carry envelopes for now-private members.
		for uid := range m.Keys {
			if sharedAccount(tx, uid) && !hasBlock(tx, uid, m.From) {
				recipients = append(recipients, uid)
			}
		}
		return remove(tx, lobbyPosts, key)
	})
	if err != nil {
		return err
	}
	s.hub.deliver(map[string]string{"type": "lobby-deleted", "id": key}, recipients...)
	return respond(w, nil)
}

func validateLobbyRecord(tx *bolt.Tx, key string, raw []byte, sequence uint64) error {
	var m lobbyPost
	if !validID(key) || json.Unmarshal(raw, &m) != nil || m.ID != key || m.At <= 0 || !m.valid() || m.Keys[m.From] == "" {
		return backupInvalid
	}
	n, err := strconv.ParseUint(key[:16], 16, 64)
	if err != nil || n == 0 || n > sequence {
		return backupInvalid
	}
	for uid := range m.Keys {
		if tx.Bucket([]byte(accounts)).Get([]byte(uid)) == nil {
			return backupInvalid
		}
	}
	return nil
}

func exportLobby(tx *bolt.Tx, emit func(backupRecord) error) error {
	b := tx.Bucket([]byte(lobbyPosts))
	if b == nil {
		return nil
	}
	if err := emit(backupRecord{Kind: "lobby", Sequence: b.Sequence()}); err != nil {
		return err
	}
	return b.ForEach(func(k, raw []byte) error {
		if err := validateLobbyRecord(tx, string(k), raw, b.Sequence()); err != nil {
			return err
		}
		return emit(backupRecord{Kind: "lobby-post", Key: string(k), Body: raw})
	})
}
