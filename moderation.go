package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"

	bolt "go.etcd.io/bbolt"
)

// Roles attach to an existing account ID. Neither sign-up nor a profile update
// ever accepts an admin field. The installation owner keeps separate powers.
type voiceRestriction struct {
	Muted    bool
	Deafened bool
}

func (a account) isAdmin() bool {
	return (a.User.Owner || a.Admin) && !a.Banned && !a.User.Revoked && !a.OwnerOnly
}
func (a account) project(viewerAdmin bool) user {
	u := a.User
	u.Admin = a.isAdmin()
	u.ServerMuted = a.Muted
	u.ServerDeafened = a.Deafened
	u.Banned = viewerAdmin && a.Banned
	u.Revoked = u.Revoked || a.Banned
	return u
}
func (h *hub) loadPolicies(tx *bolt.Tx) error {
	h.voiceRestrictions = make(map[string]voiceRestriction)
	h.blockEdges = make(map[string]bool)
	if err := tx.Bucket([]byte(accounts)).ForEach(func(k, v []byte) error {
		var a account
		if err := json.Unmarshal(v, &a); err != nil {
			return err
		}
		if a.Muted || a.Deafened {
			h.voiceRestrictions[string(k)] = voiceRestriction{a.Muted, a.Deafened}
		}
		return nil
	}); err != nil {
		return err
	}
	return tx.Bucket([]byte(blocks)).ForEach(func(k, v []byte) error {
		if len(k) != 64 || len(v) != 1 || v[0] != 1 || !validID(string(k[:32])) || !validID(string(k[32:])) {
			return errors.New("invalid block record")
		}
		h.blockEdges[string(k)] = true
		return nil
	})
}
func (h *hub) contactBlocked(a, b string) bool { return h.blockEdges[a+b] || h.blockEdges[b+a] }
func (h *hub) policyLocked(uid string) {
	for c := range h.clients[uid] {
		c.enqueue([]byte("{\"type\":\"policy\"}"))
	}
}
func (s *server) syncBlock(a, b string) {
	h := &s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	// The caller holds events. Commit before notifying any existing clients.
	deny := true
	_ = s.db.View(func(tx *bolt.Tx) error { deny = hasBlock(tx, a, b); return nil })
	if deny {
		h.blockEdges[a+b] = true
	} else {
		delete(h.blockEdges, a+b)
	}
	h.applyVoiceBlockLocked(a, b)
	h.policyLocked(a)
	h.policyLocked(b)
}

func (s *server) moderate(w http.ResponseWriter, r *http.Request, who identity) error {
	var cmd struct {
		ID     string `json:"id"`
		Action string `json:"action"`
	}
	if err := decodeBounded(w, r, &cmd, 1024); err != nil {
		return err
	}
	uid := cmd.ID
	if !validID(uid) {
		return missing
	}
	var target account
	var changed bool
	var groupChanges []groupChange
	s.events.Lock()
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		actor, err := get[account](tx, accounts, who.UID)
		if err != nil || !actor.isAdmin() {
			return problem(403, "Administrator access required.")
		}
		if !visiblePair(tx, who.UID, uid) {
			return missing
		}
		target, err = get[account](tx, accounts, uid)
		if err != nil || target.User.Revoked {
			return missing
		}
		if uid == who.UID || target.User.Owner || target.Admin {
			return problem(403, "Administrators cannot moderate themselves or another administrator.")
		}
		before := target
		switch cmd.Action {
		case "ban", "unban":
			target.Banned = cmd.Action == "ban"
		case "mute", "unmute", "deafen", "undeafen":
			if target.Banned || target.OwnerOnly {
				return problem(409, "This member cannot use voice channels.")
			}
			switch cmd.Action {
			case "mute", "unmute":
				target.Muted = cmd.Action == "mute"
			default:
				target.Deafened = cmd.Action == "deafen"
			}
		default:
			return problem(400, "Unknown moderation action.")
		}
		changed = target.Banned != before.Banned || target.Muted != before.Muted || target.Deafened != before.Deafened
		if !changed {
			return nil
		}
		if err := put(tx, accounts, uid, target); err != nil {
			return err
		}
		if target.Banned != before.Banned {
			// Do not let a partial group upload cross a change in recipients.
			err = eachGroup(tx, uid, func(g groupRecord) error {
				lease, e := get[groupTransfer](tx, groupTransfers, g.ID)
				if e == missing {
					return nil
				}
				if e != nil {
					return e
				}
				active, e := activeRoster(tx, g)
				if e != nil {
					return e
				}
				groupChanges = append(groupChanges, groupChange{group: g.ID, recipients: active, released: true})
				return retireGroupTransfer(tx, g.ID, lease)
			})
			if err != nil {
				return err
			}
			if target.Banned {
				return dropMemberAccess(tx, uid)
			}
			return refreshBlockedGroups(tx, uid, "")
		}
		return nil
	})
	if err == nil && changed {
		h := &s.hub
		h.mu.Lock()
		if target.Muted || target.Deafened {
			h.voiceRestrictions[uid] = voiceRestriction{target.Muted, target.Deafened}
		} else {
			delete(h.voiceRestrictions, uid)
		}
		if target.Banned {
			for c := range h.clients[uid] {
				c.cancel()
			}
			delete(h.clients, uid)
			h.revokeVoiceLocked(uid)
		} else {
			h.applyVoicePolicyLocked(uid)
		}
		if cmd.Action == "ban" || cmd.Action == "unban" {
			h.broadcastPresence(target.project(false))
		}
		for id := range h.clients {
			if h.allowed(id, uid) {
				h.policyLocked(id)
			}
		}
		h.mu.Unlock()
		s.notifyGroupRevocation(groupChanges)
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	if changed && (target.Banned || len(groupChanges) > 0) {
		s.cleanupRemoved()
	}
	return respond(w, map[string]bool{"ok": true})
}

// Offline operator-only grant. Name lookup is a convenience for selecting an
// existing immutable ID. Supplying the status fingerprint prevents a stale
// selection from granting a role on the wrong installation.
func adminCommand(args []string, input io.Reader, output io.Writer) error {
	f := flag.NewFlagSet("member-admin", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	dir := f.String("data", "", "stopped data directory")
	mode := f.String("mode", "status", "status, grant or remove")
	expect := f.String("expect", "", "account fingerprint")
	usage := errors.New("usage: member-admin -data ABSOLUTE_PATH -mode status|grant|remove [-expect FINGERPRINT] with member name on stdin")
	if f.Parse(args) != nil || f.NArg() != 0 || (*mode != "status" && *mode != "grant" && *mode != "remove") {
		return usage
	}
	raw, err := io.ReadAll(io.LimitReader(input, 257))
	name := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 256 || name == "" || strings.ContainsAny(name, "\r\n") {
		return usage
	}
	db, err := visibilityDB(*dir, *mode == "status")
	if err != nil {
		return err
	}
	defer db.Close()
	var status struct {
		Admin       bool   `json:"admin"`
		Fingerprint string `json:"fingerprint"`
	}
	check := func(tx *bolt.Tx) error {
		a, e := namedMember(tx, name)
		if e != nil || a.Banned || a.OwnerOnly {
			return invalidMember
		}
		sum := sha256.Sum256([]byte(a.User.ID))
		status.Fingerprint = hex.EncodeToString(sum[:])
		if *mode != "status" {
			if *expect != status.Fingerprint {
				return fmt.Errorf("account changed or missing -expect fingerprint")
			}
			a.Admin = *mode == "grant"
			if a.Admin {
				a.Muted = false
				a.Deafened = false
			}
			if e := put(tx, accounts, a.User.ID, a); e != nil {
				return e
			}
		}
		status.Admin = a.Admin
		return nil
	}
	if *mode == "status" {
		err = db.View(check)
	} else {
		err = db.Update(check)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(status)
}
