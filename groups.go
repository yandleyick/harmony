package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	groupRecords      = "groups"
	groupSets         = "groupSets"
	groupRoster       = "groupRoster"
	groupTransfers    = "groupTransfers"
	maxGroupEnvelope  = 190000
	maxMemberEnvelope = 34000
)

type groupRecord struct {
	ID      string   `json:"id"`
	Members []string `json:"members"`
}
type groupView struct {
	groupRecord
	ActiveMembers []string `json:"activeMembers"`
	Archived      bool     `json:"archived"`
	Last          *message `json:"last,omitempty"`
	Unread        int      `json:"unread"`
	UploadBy      string   `json:"uploadBy"`
}

type groupTransfer struct {
	ID      string
	By      string
	Expires int64
}

func validGroupID(s string) bool { return len(s) == 33 && s[0] == 'g' && validID(s[1:]) }

// A temporary ban can create a gap in a member's group history. Only posts
// sent to a subset need to remember their audience. The empty value means
// the original roster, including for older posts made before reversible bans.
type groupAudience string

func audienceForGroup(tx *bolt.Tx, gid string, recipients []string) groupAudience {
	key := []byte(strings.Join(recipients, ""))
	if string(tx.Bucket([]byte(groupSets)).Get(key)) == gid {
		return ""
	}
	return groupAudience(strings.Join(recipients, "."))
}

func (a groupAudience) excludes(uid string) bool {
	if a == "" {
		return false
	}
	for member := range strings.SplitSeq(string(a), ".") {
		if member == uid {
			return false
		}
	}
	return true
}

// The permanent roster authenticates old messages. New messages, calls and
// media uploads address only current members. A nil roster hides the whole
// group, since even an old message by another member lists every recipient.
// Keep validating the remaining records for migration and maintenance.
func activeRoster(tx *bolt.Tx, g groupRecord) ([]string, error) {
	active := make([]string, 0, len(g.Members))
	for _, uid := range g.Members {
		a, err := get[account](tx, accounts, uid)
		if err != nil {
			return nil, err
		}
		if a.User.ID != uid {
			return nil, missing
		}
		if a.OwnerOnly {
			active = nil
		} else if active != nil && !a.User.Revoked && !a.Banned {
			active = append(active, uid)
		}
	}
	return active, nil
}

func groupAccess(tx *bolt.Tx, uid, gid string, write bool) ([]string, error) {
	if !validGroupID(gid) || !validID(uid) {
		return nil, missing
	}
	g, err := get[groupRecord](tx, groupRecords, gid)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(g.Members, uid) {
		return nil, missing
	}
	active, err := activeRoster(tx, g)
	if err != nil {
		return nil, err
	}
	if active == nil {
		return nil, missing
	}
	if !slices.Contains(active, uid) {
		return nil, unauthenticated
	}
	if write && len(active) < 2 {
		return nil, problem(403, "This group is archived.")
	}
	return active, nil
}

// groupMembers is also used by the call controller. Never trust a
// caller-provided participant list to authorize a group signal.
func (s *server) groupMembers(uid, groupID string) ([]string, error) {
	var roster []string
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		roster, err = groupAccess(tx, uid, groupID, true)
		return err
	})
	return roster, err
}

func describeGroup(tx *bolt.Tx, g groupRecord, uid string) (groupView, error) {
	active, err := activeRoster(tx, g)
	if err != nil {
		return groupView{}, err
	}
	if !slices.Contains(active, uid) {
		return groupView{}, missing
	}
	state, err := loadSummary(tx, uid, g.ID)
	if err != nil {
		return groupView{}, err
	}
	view := groupView{groupRecord: g, ActiveMembers: active, Archived: len(active) < 2, Last: state.Last, Unread: state.Unread}
	transfer, err := get[groupTransfer](tx, groupTransfers, g.ID)
	if err != nil && err != missing {
		return groupView{}, err
	}
	if transfer.Expires > time.Now().Unix() && slices.Contains(active, transfer.By) {
		view.UploadBy = transfer.By
	}
	return view, nil
}

func eachGroup(tx *bolt.Tx, uid string, fn func(groupRecord) error) error {
	c := tx.Bucket([]byte(groupRoster)).Cursor()
	prefix := []byte(uid)
	for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
		g, err := get[groupRecord](tx, groupRecords, string(k[len(prefix):]))
		if err != nil {
			return err
		}
		if err = fn(g); err != nil {
			return err
		}
	}
	return nil
}
func groupsFor(tx *bolt.Tx, uid string) ([]groupView, error) {
	all := []groupView{}
	err := eachGroup(tx, uid, func(g groupRecord) error {
		v, err := describeGroup(tx, g, uid)
		if err == missing {
			return nil
		}
		if err == nil {
			all = append(all, v)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if (a.Last == nil) != (b.Last == nil) {
			return b.Last == nil
		}
		if a.Last != nil && a.Last.At != b.Last.At {
			return a.Last.At > b.Last.At
		}
		return a.ID < b.ID
	})
	return all, nil
}

func (s *server) createGroup(w http.ResponseWriter, r *http.Request, who identity) error {
	var input struct {
		Members []string `json:"members"`
	}
	if err := decode(w, r, &input); err != nil {
		return err
	}
	if len(input.Members) < 2 || len(input.Members) > 3 {
		return problem(400, "Choose two or three other members.")
	}
	members := append(input.Members, who.UID)
	slices.Sort(members)
	for i, uid := range members {
		if !validID(uid) || (i > 0 && uid == members[i-1]) {
			return problem(400, "Choose distinct members other than yourself.")
		}
	}
	// A sorted, fixed-width set is unique regardless of selection order
	// and which participant created it. Group IDs themselves remain random.
	key := []byte(strings.Join(members, ""))
	var result groupView
	created := false
	s.events.Lock()
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		for _, uid := range members {
			if !sharedAccount(tx, uid) {
				return missing
			}
			if err := activeAccount(tx, uid); err != nil {
				if err == unauthenticated && uid != who.UID {
					return problem(403, "That member has been removed.")
				}
				return err
			}
		}
		sets := tx.Bucket([]byte(groupSets))
		existing := sets.Get(key)
		g := groupRecord{ID: string(existing), Members: members}
		if existing == nil {
			// A third member cannot create a group that circumvents a
			// block. Keep existing groups and their full encryption roster.
			for i, uid := range members {
				for _, other := range members[:i] {
					if contactBlocked(tx, uid, other) {
						return problem(403, "These members cannot start a new group together.")
					}
				}
			}
			g.ID = "g" + id()
			if err := put(tx, groupRecords, g.ID, g); err != nil {
				return err
			}
			if err := sets.Put(key, []byte(g.ID)); err != nil {
				return err
			}
			index := tx.Bucket([]byte(groupRoster))
			for _, uid := range members {
				if err := index.Put([]byte(uid+g.ID), []byte{1}); err != nil {
					return err
				}
			}
			created = true
		}
		var err error
		result, err = describeGroup(tx, g, who.UID)
		return err
	})
	if err == nil && created {
		s.hub.deliver(map[string]string{"type": "groups"}, members...)
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	return respond(w, result)
}

// Validate only the transport envelope, never the contents of each NaCl
// box. A streaming object parser rejects duplicate recipient keys instead
// of silently choosing the final duplicate during map unmarshalling.
func groupEnvelopeRecipients(text string) ([]string, error) {
	invalid := problem(400, "Invalid encrypted group message.")
	if len(text) > maxGroupEnvelope || !strings.HasPrefix(text, "g1.") || !encoded(text[3:]) {
		return nil, invalid
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(text[3:])
	if err != nil {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, invalid
	}
	ids := make([]string, 0, 4)
	for d.More() {
		k, err := d.Token()
		uid, ok := k.(string)
		if err != nil || !ok || !validID(uid) || len(ids) >= 4 || slices.Contains(ids, uid) {
			return nil, invalid
		}
		var box string
		if err = d.Decode(&box); err != nil || !encrypted(box, maxMemberEnvelope) {
			return nil, invalid
		}
		ids = append(ids, uid)
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || d.Decode(&struct{}{}) != io.EOF || len(ids) < 2 {
		return nil, invalid
	}
	slices.Sort(ids)
	return ids, nil
}
