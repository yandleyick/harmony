package main

import (
	"encoding/json"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Fixed, public-to-members voice channels have no chat or database rows.
// Keep this check separate from validGroupID and all messaging/file ACLs.
func validVoiceChannel(name string) bool {
	return len(name) == 7 && name[:6] == "voice-" && name[6] >= '1' && name[6] <= '5'
}

// Only the live hub owns these records. Session values are random per join,
// distinct from HTTP session secrets. A peer must explicitly join on one
// authenticated socket. Reconnecting does not re-enable screen or mic access.
type voiceRoom struct {
	group, call, region, initiator, presenter string
	audioOnly                                 bool
	started                                   int64
	members                                   []string
	peers                                     map[string]*client
	sessions                                  map[string]string
	serverMuted                               []string
	unavailable                               map[string][]string
}
type wireSignal struct {
	Type        string `json:"type"`
	To          string `json:"to"`
	Group       string `json:"group"`
	Call        string `json:"call"`
	Action      string `json:"action"`
	Region      string `json:"region"`
	VoicePolicy int    `json:"voicePolicy"`
	AudioOnly   bool   `json:"audioOnly,omitempty"`
	Data        struct {
		Box string `json:"box"`
	} `json:"data"`
}
type roomState struct {
	Type         string            `json:"type"`
	Action       string            `json:"action"`
	Error        string            `json:"error,omitempty"`
	Group        string            `json:"group"`
	Call         string            `json:"call"`
	Region       string            `json:"region"`
	Initiator    string            `json:"initiator"`
	StartedAt    int64             `json:"startedAt"`
	Presenter    string            `json:"presenter"`
	AudioOnly    bool              `json:"audioOnly,omitempty"`
	Participants []string          `json:"participants"`
	Sessions     map[string]string `json:"sessions"`
	Self         bool              `json:"self"`
	ServerMuted  []string          `json:"serverMuted,omitempty"`
	Unavailable  []string          `json:"unavailable,omitempty"`
}

// All methods below that inspect rooms hold hub.mu while picking the recipient
// and enqueuing its state. Queue writes never wait on a network operation.
func (v *voiceRoom) send(c *client, action, reason string) {
	if c.ctx.Err() == nil {
		self := v.peers[c.user.ID] == c
		var unavailable []string
		if self || !validVoiceChannel(v.group) {
			unavailable = v.unavailable[c.user.ID]
		}
		c.enqueue(v.encode(self, action, reason, unavailable))
	}
}
func (v *voiceRoom) encode(self bool, action, reason string, unavailable []string) []byte {
	state := roomState{Type: "group-call", Action: action, Error: reason, Group: v.group,
		Participants: []string{}, Sessions: map[string]string{}}
	if len(v.peers) > 0 {
		state.Call = v.call
		state.Region = v.region
		state.Initiator = v.initiator
		state.StartedAt = v.started
		state.Presenter = v.presenter
		state.AudioOnly = v.audioOnly
		state.Self = self
		state.ServerMuted = v.serverMuted
		state.Unavailable = unavailable
		if !validVoiceChannel(v.group) || state.Self {
			state.Sessions = v.sessions
		}
		for _, uid := range v.members {
			if v.peers[uid] != nil {
				state.Participants = append(state.Participants, uid)
			}
		}
	}
	data, _ := json.Marshal(state) // Only strings, integers and booleans.
	return data
}

// A group keeps the original caller even after they leave. Check all IDs
// that can reach a client before sending a snapshot, broadcast or signal.
func (h *hub) sharedRoom(v *voiceRoom) bool {
	if h.directOnly(v.initiator) || h.directOnly(v.presenter) || slices.ContainsFunc(v.members, h.directOnly) {
		return false
	}
	for uid := range v.sessions {
		if h.directOnly(uid) {
			return false
		}
	}
	return true
}

// Build the policy from authenticated IDs, never the peer's encrypted state.
// The roster is at most four people; each user sees only their own exclusions.
func (h *hub) voicePolicyLocked(v *voiceRoom) {
	v.serverMuted = nil
	v.unavailable = nil
	channel := validVoiceChannel(v.group)
	for i, uid := range v.members {
		if channel && h.voiceRestrictions[uid].Muted {
			v.serverMuted = append(v.serverMuted, uid)
		}
		for _, other := range v.members[:i] {
			if !h.contactBlocked(uid, other) {
				continue
			}
			if v.unavailable == nil {
				v.unavailable = make(map[string][]string)
			}
			v.unavailable[uid] = append(v.unavailable[uid], other)
			v.unavailable[other] = append(v.unavailable[other], uid)
		}
	}
}

// Called under hub.mu when a durable moderation change takes effect. A
// deafened account loses channel membership and cannot receive new signals.
// A muted one keeps listening but loses the presenter slot immediately.
func (h *hub) applyVoicePolicyLocked(uid string) {
	v := h.voiceByUser[uid]
	if v == nil || !validVoiceChannel(v.group) {
		return
	}
	rule := h.voiceRestrictions[uid]
	if rule.Deafened {
		h.leaveVoiceLocked(v.peers[uid])
		return
	}
	if rule.Muted && v.presenter == uid {
		v.presenter, v.audioOnly = "", false
	}
	h.broadcastRoomLocked(v, "policy")
}

// Do not broadcast a personal block to a channel. Update both sides of the
// pair so they immediately close their connection, even in an existing group.
func (h *hub) applyVoiceBlockLocked(a, b string) {
	for _, v := range h.rooms {
		if !slices.Contains(v.members, a) || !slices.Contains(v.members, b) || !h.sharedRoom(v) {
			continue
		}
		h.voicePolicyLocked(v)
		for _, uid := range []string{a, b} {
			for c := range h.clients[uid] {
				if !validVoiceChannel(v.group) || v.peers[uid] == c {
					v.send(c, "policy", "")
				}
			}
		}
	}
}

func (h *hub) broadcastRoomLocked(v *voiceRoom, action string) {
	if !h.sharedRoom(v) {
		return
	}
	h.voicePolicyLocked(v)
	if validVoiceChannel(v.group) {
		// Only participants receive the join nonces. Community members
		// can observe the roster and current presenter. Reuse immutable
		// messages so the broadcast does not encode JSON for every tab.
		observers := v.encode(false, action, "", nil)
		var peers []byte
		for uid, tabs := range h.clients {
			if h.directOnly(uid) {
				continue
			}
			for c := range tabs {
				if c.ctx.Err() != nil {
					continue
				}
				if v.peers[c.user.ID] == c {
					if len(v.unavailable[uid]) != 0 {
						v.send(c, action, "")
						continue
					}
					if peers == nil {
						peers = v.encode(true, action, "", nil)
					}
					c.enqueue(peers)
				} else {
					c.enqueue(observers)
				}
			}
		}
		return
	}
	for _, id := range v.members {
		for c := range h.clients[id] {
			v.send(c, action, "")
		}
	}
}
func (h *hub) leaveVoiceLocked(c *client) {
	uid := c.user.ID
	v := h.voiceByUser[uid]
	if v == nil || v.peers[uid] != c {
		return
	}
	if v.presenter == uid {
		v.presenter, v.audioOnly = "", false
	}
	delete(v.peers, uid)
	delete(v.sessions, uid)
	delete(h.voiceByUser, uid)
	if validVoiceChannel(v.group) {
		v.members = slices.DeleteFunc(v.members, func(s string) bool { return s == uid })
	}
	if len(v.peers) == 0 {
		delete(h.rooms, v.group)
	}
	h.broadcastRoomLocked(v, "leave")
}
func (h *hub) revokeVoiceLocked(uid string) {
	for _, v := range h.rooms {
		if validVoiceChannel(v.group) {
			if p := v.peers[uid]; p != nil {
				h.leaveVoiceLocked(p)
			}
			continue
		}
		if !slices.Contains(v.members, uid) {
			continue
		}
		v.members = slices.DeleteFunc(v.members, func(s string) bool { return s == uid })
		if p := v.peers[uid]; p != nil {
			h.leaveVoiceLocked(p)
		} else {
			h.voicePolicyLocked(v)
		}
		if len(v.members) < 2 {
			for _, p := range v.peers {
				h.leaveVoiceLocked(p)
			}
		}
	}
}

func (s *server) voiceControl(c *client, cmd wireSignal) {
	if s.hub.directOnly(c.user.ID) {
		return
	}
	channel := validVoiceChannel(cmd.Group)
	if (!channel && !validGroupID(cmd.Group)) || (cmd.Call != "" && !validID(cmd.Call)) {
		return
	}
	switch cmd.Action {
	case "join", "leave", "state", "share", "release":
	default:
		return
	}
	// Membership changes, including revocations, use this same order.
	s.events.Lock()
	defer s.events.Unlock()
	uid := c.user.ID
	var members []string
	var err error
	if channel {
		// A channel has no fixed group membership. Check the current
		// account and socket's exact session instead.
		err = s.db.View(func(tx *bolt.Tx) error {
			if tx.Bucket([]byte(sessions)).Get([]byte(c.sessionKey)) == nil || !sharedAccount(tx, uid) {
				return unauthenticated
			}
			return activeAccount(tx, uid)
		})
	} else {
		members, err = s.groupMembers(uid, cmd.Group)
	}
	h := &s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.ctx.Err() != nil {
		return
	}
	if _, ok := h.clients[uid][c]; !ok {
		return
	}
	if err != nil || (!channel && (len(members) > 4 || !slices.Contains(members, uid))) {
		(&voiceRoom{group: cmd.Group}).send(c, "error", "This group is unavailable.")
		return
	}
	v := h.rooms[cmd.Group]
	if v == nil {
		v = &voiceRoom{group: cmd.Group, members: members}
	}
	if !h.sharedRoom(v) {
		(&voiceRoom{group: cmd.Group}).send(c, "error", "This group is unavailable.")
		return
	}
	if cmd.Action == "state" {
		v.send(c, "state", "")
		return
	}
	if cmd.Call != "" && v.call != cmd.Call {
		v.send(c, "error", "This call has ended.")
		return
	}
	if cmd.Action == "join" {
		// An older client would play a muted speaker or retain an existing
		// blocked connection. Require a refresh before negotiating a mesh.
		if cmd.VoicePolicy != 1 {
			v.send(c, "error", "Refresh Harmony before joining voice.")
			return
		}
		if channel && h.voiceRestrictions[uid].Deafened {
			v.send(c, "error", "A server admin has deafened you. Voice channels are unavailable.")
			return
		}
		if old := h.voiceByUser[uid]; old != nil {
			if old == v && v.peers[uid] == c {
				v.send(c, "state", "")
				return
			}
			v.send(c, "error", "Leave your current call before joining here.")
			return
		}
		if pause := s.shared().reason(); pause != "" {
			v.send(c, "error", pause)
			return
		}
		if len(v.peers) >= 4 {
			v.send(c, "error", "This call already has four participants.")
			return
		}
		if v.call == "" {
			selected, valid := s.callRegion(cmd.Region)
			if !valid {
				v.send(c, "error", "This call region is unavailable. Choose a configured region.")
				return
			}
			if h.rooms == nil {
				h.rooms = make(map[string]*voiceRoom)
			}
			if h.voiceByUser == nil {
				h.voiceByUser = make(map[string]*voiceRoom)
			}
			v.region = selected
			v.call = id()
			v.started = time.Now().UnixMilli()
			if !channel {
				v.initiator = uid
			}
			v.peers = map[string]*client{}
			v.sessions = map[string]string{}
			h.rooms[v.group] = v
		}
		v.peers[uid] = c
		v.sessions[uid] = id()
		if channel {
			v.members = append(v.members, uid)
			slices.Sort(v.members)
		}
		h.voiceByUser[uid] = v
		h.broadcastRoomLocked(v, "join")
		return
	}
	if v.peers[uid] != c {
		v.send(c, "error", "Join this call first.")
		return
	}
	if cmd.Action == "leave" {
		h.leaveVoiceLocked(c)
		return
	}
	if cmd.Call == "" {
		v.send(c, "error", "A current call is required.")
		return
	}
	// The presenter grant is exclusive even when two browsers click on the
	// same frame. Media is peer-encrypted. Receivers independently enforce
	// the selected presenter and discard media from everyone else.
	switch cmd.Action {
	case "share":
		if channel {
			if rule := h.voiceRestrictions[uid]; rule.Muted || rule.Deafened {
				v.send(c, "error", "You cannot share while server muted or deafened.")
				return
			}
			for name, room := range h.rooms {
				if room != v && validVoiceChannel(name) && room.presenter != "" && h.sharedRoom(room) {
					v.send(c, "error", "Someone is already sharing in another voice channel.")
					return
				}
			}
		}
		if v.presenter != "" && v.presenter != uid {
			v.send(c, "error", "Someone is already sharing.")
			return
		}
		if v.presenter == uid {
			v.send(c, "state", "")
			return
		}
		// Audio-only and screen sharing occupy the same exclusive slot.
		v.presenter, v.audioOnly = uid, cmd.AudioOnly
	case "release":
		if v.presenter != uid {
			v.send(c, "state", "")
			return
		}
		v.presenter, v.audioOnly = "", false
	}
	h.broadcastRoomLocked(v, cmd.Action)
}
func (h *hub) voiceSignal(c *client, cmd wireSignal) {
	if h.directOnly(c.user.ID) || h.directOnly(cmd.To) {
		return
	}
	if (!validGroupID(cmd.Group) && !validVoiceChannel(cmd.Group)) || !validID(cmd.Call) || !validID(cmd.To) || cmd.To == c.user.ID || !encrypted(cmd.Data.Box, 200000) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	v := h.rooms[cmd.Group]
	if v == nil || v.call != cmd.Call || v.peers[c.user.ID] != c || c.ctx.Err() != nil || !h.sharedRoom(v) || h.contactBlocked(c.user.ID, cmd.To) {
		return
	}
	recipient := v.peers[cmd.To]
	if recipient == nil || recipient.ctx.Err() != nil {
		return
	}
	out, err := json.Marshal(map[string]any{"type": "group-signal", "from": c.user.ID, "group": cmd.Group, "call": cmd.Call, "data": cmd.Data})
	if err == nil {
		recipient.enqueue(out)
	}
}
