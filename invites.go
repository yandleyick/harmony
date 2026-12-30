package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	bolt "go.etcd.io/bbolt"
)

const ownerInviteLimit = 20

type pendingInvite struct {
	ID        string `json:"id"`
	ExpiresAt int64  `json:"expiresAt"`
	key       string // Internal digest only. Never return a reusable token on refresh.
}

type inviteStatus struct {
	Limit     int             `json:"limit"`
	Accepted  int             `json:"accepted"`
	Pending   int             `json:"pending"`
	Remaining int             `json:"remaining"`
	Links     []pendingInvite `json:"links"`
}

type issuedInvites struct {
	Invite    string       `json:"invite,omitempty"` // Existing single-link clients.
	Invites   []string     `json:"invites"`
	IDs       []string     `json:"ids"`
	ExpiresAt int64        `json:"expiresAt"`
	Status    inviteStatus `json:"status"`
}

type inviteMember struct {
	Banned bool
	User   struct {
		ID             string
		Owner, Revoked bool
	}
	InvitedBy  string
	PublicJoin bool `json:"publicJoin,omitempty"`
	OwnerOnly  bool `json:"ownerOnly,omitempty"`
	accepted   int
}

type inviteBook struct {
	members                         map[string]*inviteMember
	owner                           string
	enrollment                      string
	publicMembers                   int
	direct, second, legacy, revoked int
}

var invalidInviteHistory = errors.New("invalid invitation history")

// Accepted slots are derived from immutable account records, including
// revoked accounts. A logical backup preserves these edges without storing
// live invitations or relying on a separate counter that can drift.
func readInviteBook(tx *bolt.Tx) (*inviteBook, error) {
	book := &inviteBook{members: make(map[string]*inviteMember)}
	settings := tx.Bucket([]byte(meta))
	if settings == nil {
		return nil, invalidInviteHistory
	}
	if state := settings.Get([]byte(enrollmentKey)); state != nil {
		book.enrollment = string(state)
		if book.enrollment != enrollmentOpen && book.enrollment != enrollmentPaused {
			return nil, invalidInviteHistory
		}
	}
	err := tx.Bucket([]byte(accounts)).ForEach(func(k, v []byte) error {
		m := &inviteMember{}
		if json.Unmarshal(v, m) != nil || !validID(string(k)) || m.User.ID != string(k) {
			return invalidInviteHistory
		}
		if m.User.Owner {
			if book.owner != "" || m.User.Revoked || m.InvitedBy != "" || m.OwnerOnly || m.PublicJoin {
				return invalidInviteHistory
			}
			book.owner = m.User.ID
		} else if book.enrollment != "" {
			if !m.PublicJoin || m.InvitedBy != "" {
				return invalidInviteHistory
			}
			book.publicMembers++
		} else if m.PublicJoin {
			return invalidInviteHistory
		}
		if m.User.Revoked {
			book.revoked++
		}
		book.members[m.User.ID] = m
		return nil
	})
	if err != nil {
		return nil, err
	}
	if book.enrollment != "" {
		// A pending bootstrap credential and a claimed owner are mutually
		// exclusive. No private invitation history belongs in a public DB.
		pending := settings.Get([]byte("owner"))
		if book.publicMembers > maxPublicMembers || (book.owner != "" && pending != nil) ||
			(book.owner == "" && !backupHash(string(pending))) {
			return nil, invalidInviteHistory
		}
		if book.owner == "" {
			for _, m := range book.members {
				if m.OwnerOnly {
					return nil, invalidInviteHistory
				}
			}
		}
		return book, nil
	}
	if len(book.members) > 0 && book.owner == "" {
		return nil, invalidInviteHistory
	}
	for _, m := range book.members {
		if m.User.Owner {
			continue
		}
		switch m.InvitedBy {
		case "":
			// Pre-limit accounts lack provenance. They consume an owner slot
			// but receive no onward privilege, even after a legacy restore.
			book.legacy++
			book.members[book.owner].accepted++
		case book.owner:
			book.direct++
			book.members[book.owner].accepted++
			if book.direct > ownerInviteLimit {
				return nil, invalidInviteHistory
			}
		default:
			parent := book.members[m.InvitedBy]
			if parent == nil || parent.InvitedBy != book.owner || parent.accepted > 0 {
				return nil, invalidInviteHistory
			}
			parent.accepted++
			book.second++
		}
	}
	return book, nil
}

func (b *inviteBook) limit(uid string) int {
	m := b.members[uid]
	switch {
	case b.enrollment != "" || m == nil || m.User.Revoked || m.Banned || m.OwnerOnly:
		return 0
	case m.User.Owner:
		return ownerInviteLimit
	case m.InvitedBy == b.owner:
		return 1
	default:
		return 0
	}
}

func linkID(key string) string { return digest("pending-invite:" + key)[:32] }

func memberInvites(tx *bolt.Tx, uid string, now int64) (inviteStatus, error) {
	var status inviteStatus
	book, err := readInviteBook(tx)
	if err != nil {
		return status, err
	}
	m := book.members[uid]
	if m == nil || m.User.Revoked {
		return status, unauthenticated
	}
	status.Limit = book.limit(uid)
	status.Links = []pendingInvite{}
	if m.OwnerOnly {
		return status, nil
	}
	status.Accepted = m.accepted
	if status.Limit == 0 {
		return status, nil
	}
	err = tx.Bucket([]byte(invites)).ForEach(func(k, v []byte) error {
		var rec session
		if json.Unmarshal(v, &rec) != nil || !backupHash(string(k)) {
			return invalidInviteHistory
		}
		if rec.UID == uid && rec.Expires > now {
			status.Links = append(status.Links, pendingInvite{ID: linkID(string(k)), ExpiresAt: rec.Expires * 1000, key: string(k)})
		}
		return nil
	})
	status.Pending = len(status.Links)
	status.Remaining = max(0, status.Limit-status.Accepted-status.Pending)
	return status, err
}

func (s *server) getInvites(w http.ResponseWriter, r *http.Request, who identity) error {
	var result struct {
		inviteStatus
		Enrollment *enrollmentStatus `json:"enrollment,omitempty"`
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := requireSession(tx, who); err != nil {
			return err
		}
		var err error
		result.inviteStatus, err = memberInvites(tx, who.UID, time.Now().Unix())
		if err != nil {
			return err
		}
		result.Enrollment, err = s.readEnrollment(tx, who.UID)
		return err
	})
	if err != nil {
		return err
	}
	return respond(w, result)
}

func (s *server) notifyInvites(uid string) {
	s.hub.deliver(map[string]string{"type": "invites"}, uid)
}

func (s *server) invite(w http.ResponseWriter, r *http.Request, who identity) error {
	count := 1
	if r.ContentLength != 0 {
		var req *struct {
			Count json.RawMessage `json:"count"`
		}
		if err := decodeBounded(w, r, &req, 256); err != nil {
			return err
		}
		if req == nil {
			return problem(400, "Specify an invitation count from 1 to 20.")
		}
		if req.Count != nil {
			count = 0
			if json.Unmarshal(req.Count, &count) != nil || count < 1 || count > ownerInviteLimit {
				return problem(400, "Specify an invitation count from 1 to 20.")
			}
		}
	}
	var result issuedInvites
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		now := time.Now()
		status, err := memberInvites(tx, who.UID, now.Unix())
		if err != nil {
			return err
		}
		if status.Limit == 0 {
			return problem(403, "This account cannot invite new members.")
		}
		if count > status.Remaining {
			return problem(409, "Not enough invitation slots. Refresh your invitations.")
		}
		expires := now.Add(inviteLifetime).Unix()
		result.ExpiresAt = expires * 1000
		for range count {
			value := token()
			key := digest(value)
			if tx.Bucket([]byte(invites)).Get([]byte(key)) != nil {
				return errors.New("invitation collision")
			}
			if err := put(tx, invites, key, session{UID: who.UID, Expires: expires}); err != nil {
				return err
			}
			link := pendingInvite{ID: linkID(key), ExpiresAt: result.ExpiresAt}
			result.Invites = append(result.Invites, value)
			result.IDs = append(result.IDs, link.ID)
			status.Links = append(status.Links, link)
		}
		if count == 1 {
			result.Invite = result.Invites[0]
		}
		status.Pending += count
		status.Remaining -= count
		result.Status = status
		return nil
	})
	if err != nil {
		return err
	}
	s.notifyInvites(who.UID)
	return respond(w, result)
}

func (s *server) cancelInvite(w http.ResponseWriter, r *http.Request, who identity) error {
	id := r.PathValue("id")
	if !validID(id) {
		return missing
	}
	var updated inviteStatus
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		now := time.Now().Unix()
		status, err := memberInvites(tx, who.UID, now)
		if err != nil {
			return err
		}
		for _, link := range status.Links {
			if link.ID != id {
				continue
			}
			if err := remove(tx, invites, link.key); err != nil {
				return err
			}
			updated, err = memberInvites(tx, who.UID, now)
			return err
		}
		return missing
	})
	if err != nil {
		return err
	}
	s.notifyInvites(who.UID)
	return respond(w, updated)
}
