package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	bolt "go.etcd.io/bbolt"
)

type client struct {
	conn       *websocket.Conn
	ctx        context.Context
	cancel     context.CancelFunc
	sessionKey string
	user       user
	out        chan []byte
}
type hub struct {
	voiceRestrictions map[string]voiceRestriction
	blockEdges        map[string]bool
	mu                sync.Mutex
	clients           map[string]map[*client]struct{}
	rooms             map[string]*voiceRoom
	voiceByUser       map[string]*voiceRoom
	ownerID           string
	privateIDs        map[string]bool
}

func (h *hub) online() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	result := make(map[string]bool, len(h.clients))
	for uid := range h.clients {
		result[uid] = true
	}
	return result
}

func (c *client) enqueue(data []byte) {
	select {
	case c.out <- data:
	default:
		// Never stall other callers behind one slow phone or tab. Messages
		// are durable and the client can resync its history on reconnect.
		c.cancel()
	}
}
func (h *hub) deliver(v any, recipients ...string) {
	// Group and DM envelopes contain their roster. Reject the entire frame
	// if it tries to mix a restricted ID with anyone other than the owner.
	for _, id := range recipients {
		if h.directOnly(id) {
			for _, peer := range recipients {
				if !h.allowed(id, peer) {
					return
				}
			}
		}
	}
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, uid := range recipients {
		for c := range h.clients[uid] {
			c.enqueue(data)
		}
	}
}

func (h *hub) presence(u user) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastPresence(u)
}

// A nil recipient list means a profile revision changed. A nonempty list
// means those members just gained access to an existing revision.
func (h *hub) profile(uid, revision string, recipients []string) {
	raw, _ := json.Marshal(map[string]string{"type": "profile", "id": uid, "revision": revision})
	h.mu.Lock()
	defer h.mu.Unlock()
	if recipients != nil {
		for _, id := range recipients {
			if !h.allowed(uid, id) {
				continue
			}
			for c := range h.clients[id] {
				c.enqueue(raw)
			}
		}
		return
	}
	// Last-tab disconnect notifications are made from these user records.
	// Keeping them current prevents an old tab restoring an obsolete revision.
	for c := range h.clients[uid] {
		c.user.Profile = revision
	}
	for other, tabs := range h.clients {
		if !h.allowed(uid, other) {
			continue
		}
		for c := range tabs {
			c.enqueue(raw)
		}
	}
}
func (h *hub) broadcastPresence(u user) {
	u.Online = len(h.clients[u.ID]) > 0
	u.DirectOnly = h.directOnly(u.ID)
	p := h.voiceRestrictions[u.ID]
	u.ServerMuted = p.Muted
	u.ServerDeafened = p.Deafened
	data, _ := json.Marshal(map[string]any{"type": "presence", "user": u})
	for uid, tabs := range h.clients {
		if uid == u.ID || !h.allowed(u.ID, uid) {
			continue
		}
		for c := range tabs {
			c.enqueue(data)
		}
	}
}
func (h *hub) join(c *client) {
	uid := c.user.ID
	if h.clients[uid] == nil {
		h.clients[uid] = make(map[*client]struct{})
	}
	h.clients[uid][c] = struct{}{}
	for _, v := range h.rooms {
		if h.directOnly(uid) {
			break
		}
		if !h.sharedRoom(v) {
			continue
		}
		if validVoiceChannel(v.group) {
			v.send(c, "state", "")
			continue
		}
		for _, member := range v.members {
			if member == uid {
				v.send(c, "state", "")
				break
			}
		}
	}
	if len(h.clients[uid]) == 1 {
		h.broadcastPresence(c.user)
	}
}
func (h *hub) leave(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	uid := c.user.ID
	if _, exists := h.clients[uid][c]; !exists {
		return
	}
	h.leaveVoiceLocked(c)
	delete(h.clients[uid], c)
	if len(h.clients[uid]) == 0 {
		delete(h.clients, uid)
		h.broadcastPresence(c.user)
	}
}
func (h *hub) revoke(u user) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients[u.ID] {
		c.cancel()
	}
	delete(h.clients, u.ID)
	h.revokeVoiceLocked(u.ID)
	h.broadcastPresence(u)
}
func (h *hub) signal(sender *client, target, box string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sender.ctx.Err() != nil || !h.allowed(sender.user.ID, target) || h.contactBlocked(sender.user.ID, target) {
		return
	}
	raw, err := json.Marshal(map[string]any{"type": "signal", "from": sender.user.ID, "data": map[string]string{"box": box}})
	if err != nil {
		return
	}
	for c := range h.clients[target] {
		c.enqueue(raw)
	}
}
func (h *hub) logout(who identity) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients[who.UID] {
		if c.sessionKey == who.Key {
			c.cancel()
			h.leaveVoiceLocked(c)
		}
	}
}

func (s *server) socket(w http.ResponseWriter, r *http.Request, who identity) error {
	if s.hub.legacyDirectory(r) && r.URL.Query().Get("directory") != "2" {
		return unauthenticated
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil
	} // Accept already wrote its response.
	defer conn.CloseNow()
	conn.SetReadLimit(210 << 10)
	ctx, cancel := context.WithDeadline(s.ctx, time.Unix(who.Expires, 0))
	defer cancel()
	c := &client{conn: conn, ctx: ctx, cancel: cancel, sessionKey: who.Key, out: make(chan []byte, 128)}
	s.hub.mu.Lock()
	// Recheck after the handshake while holding the same lock as logout.
	// A sign-out racing this upgrade cannot leave an orphaned socket.
	err = s.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(sessions)).Get([]byte(who.Key)) == nil || who.Expires <= time.Now().Unix() {
			return unauthenticated
		}
		a, err := get[account](tx, accounts, who.UID)
		if err != nil {
			return err
		}
		if a.User.Revoked || a.Banned {
			return unauthenticated
		}
		c.user = a.project(false)
		return nil
	})
	if err != nil || len(s.hub.clients[who.UID]) >= 16 {
		s.hub.mu.Unlock()
		return nil
	}
	s.hub.join(c)
	s.hub.mu.Unlock()
	defer s.hub.leave(c)
	go c.writeLoop()
	var count int
	reset := time.Now().Add(10 * time.Second)
	for ctx.Err() == nil {
		kind, raw, err := conn.Read(ctx)
		if err != nil {
			return nil
		}
		if time.Now().After(reset) {
			count = 0
			reset = time.Now().Add(10 * time.Second)
		}
		count++
		if count > 512 || kind != websocket.MessageText {
			return nil
		}
		var signal wireSignal
		if json.Unmarshal(raw, &signal) != nil {
			continue
		}
		if signal.Type == "group-call" {
			s.voiceControl(c, signal)
			continue
		}
		if signal.Type == "group-signal" {
			s.hub.voiceSignal(c, signal)
			continue
		}
		if signal.Type != "signal" || !validID(signal.To) ||
			!encrypted(signal.Data.Box, 200000) {
			continue
		}
		// Only the authenticated sender is authoritative. Opaque call data
		// (including SDP and ICE candidates) is never persisted or logged.
		s.hub.signal(c, signal.To, signal.Data.Box)
	}
	return nil
}

func (c *client) writeLoop() {
	defer c.cancel()
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		var err error
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err = c.conn.Ping(ctx)
			cancel()
		case data := <-c.out:
			ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err = c.conn.Write(ctx, websocket.MessageText, data)
			cancel()
		}
		if err != nil {
			return
		}
	}
}
