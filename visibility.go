package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Only an offline administrator can modify visibility. The flag is on the
// existing account ID, independent of both its display name and its login.
// Shared history and attachment records remain intact for a later restoration.
func pairAllowed(a string, aOwner, aLimited bool, b string, bOwner, bLimited bool) bool {
	return a == b || aOwner || bOwner || (!aLimited && !bLimited)
}

// Read only authorization metadata, not password hashes or key backups.
// Revocation and membership checks are separate: historical messages can
// still refer to a revoked account.
type memberScope struct {
	User struct {
		ID    string
		Owner bool
	}
	OwnerOnly bool
}

func accessScope(tx *bolt.Tx, uid string) (memberScope, bool) {
	var s memberScope
	if !validID(uid) {
		return s, false
	}
	b := tx.Bucket([]byte(accounts))
	if b == nil || json.Unmarshal(b.Get([]byte(uid)), &s) != nil || s.User.ID != uid {
		return s, false
	}
	return s, true
}

func visiblePair(tx *bolt.Tx, a, b string) bool {
	left, ok := accessScope(tx, a)
	if !ok {
		return false
	}
	if a == b {
		return true
	}
	right, ok := accessScope(tx, b)
	return ok && pairAllowed(a, left.User.Owner, left.OwnerOnly, b, right.User.Owner, right.OwnerOnly)
}

func sharedAccount(tx *bolt.Tx, uid string) bool {
	a, ok := accessScope(tx, uid)
	return ok && !a.OwnerOnly
}

// Immutable for this server lifetime. Loading this at startup avoids database
// reads while hub.mu is held and on every ICE candidate or roster change.
func (h *hub) loadVisibility(tx *bolt.Tx) error {
	book, err := readInviteBook(tx)
	if err != nil {
		return err
	}
	h.ownerID = book.owner
	h.privateIDs = make(map[string]bool)
	for uid, m := range book.members {
		if m.OwnerOnly {
			h.privateIDs[uid] = true
		}
	}
	return nil
}
func (h *hub) directOnly(uid string) bool { return h.privateIDs[uid] }
func (h *hub) allowed(a, b string) bool {
	return pairAllowed(a, a == h.ownerID, h.directOnly(a), b, b == h.ownerID, h.directOnly(b))
}

// Only an old browser needs a forced refresh. This is a compatibility signal,
// never an authorization mechanism. Modern clients and non-browser consumers
// are subject to the same directory, history, media and realtime checks.
func (h *hub) legacyDirectory(r *http.Request) bool {
	return len(h.privateIDs) != 0 && r.Header.Get("X-Harmony-Directory") != "2" &&
		(r.Header.Get("Sec-Fetch-Mode") != "" || r.Header.Get("Sec-Fetch-Dest") != "")
}

var invalidMember = errors.New("expected one active non-owner account in this installation")

func visibilityDB(dir string, readOnly bool) (*bolt.DB, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("an absolute data directory is required")
	}
	path := filepath.Join(dir, "harmony.db")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("an existing Harmony database is required")
	}
	return bolt.Open(path, 0600, &bolt.Options{ReadOnly: readOnly, Timeout: time.Second})
}

func namedMember(tx *bolt.Tx, name string) (account, error) {
	index := tx.Bucket([]byte(names))
	if index == nil || tx.Bucket([]byte(accounts)) == nil {
		return account{}, invalidMember
	}
	uid := string(index.Get([]byte(nameKey(name))))
	if !validID(uid) {
		return account{}, invalidMember
	}
	a, err := get[account](tx, accounts, uid)
	if err != nil || a.User.ID != uid || nameKey(a.User.Name) != nameKey(name) || a.User.Owner || a.User.Revoked {
		return account{}, invalidMember
	}
	return a, nil
}

func setMemberVisibility(dir, name string, ownerOnly bool) error {
	db, err := visibilityDB(dir, false)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Update(func(tx *bolt.Tx) error {
		a, err := namedMember(tx, name)
		if err != nil {
			return err
		}
		if a.OwnerOnly != ownerOnly {
			a.OwnerOnly = ownerOnly
			if err = put(tx, accounts, a.User.ID, a); err != nil {
				return err
			}
		}
		_, err = readInviteBook(tx)
		return err
	})
}

type visibilityReport struct {
	OwnerOnly     bool `json:"ownerOnly"`
	OwnerAccess   bool `json:"ownerAccess"`
	OtherViewers  int  `json:"otherViewers"`
	OtherContacts int  `json:"otherContacts"`
	Shared        bool `json:"shared"`
	CanInvite     bool `json:"canInvite"`
	VisibleGroups int  `json:"visibleGroups"`
}

// Report counts and decisions only. No member IDs, keys, message bodies or
// names are printed. The administrative command has no HTTP equivalent.
func verifyVisibility(tx *bolt.Tx, name string) (visibilityReport, error) {
	var report visibilityReport
	a, err := namedMember(tx, name)
	if err != nil {
		return report, err
	}
	var h hub
	if err = h.loadVisibility(tx); err != nil {
		return report, err
	}
	if !validID(h.ownerID) {
		return report, invalidMember
	}
	uid := a.User.ID
	report.OwnerOnly = a.OwnerOnly
	report.OwnerAccess = visiblePair(tx, h.ownerID, uid) && visiblePair(tx, uid, h.ownerID) && h.allowed(h.ownerID, uid) && h.allowed(uid, h.ownerID)
	report.Shared = sharedAccount(tx, uid)
	inv, err := memberInvites(tx, uid, time.Now().Unix())
	if err != nil {
		return report, err
	}
	report.CanInvite = inv.Limit != 0
	groups, err := groupsFor(tx, uid)
	if err != nil {
		return report, err
	}
	report.VisibleGroups = len(groups)
	err = tx.Bucket([]byte(accounts)).ForEach(func(k, _ []byte) error {
		other := string(k)
		if other == uid || other == h.ownerID {
			return nil
		}
		if visiblePair(tx, other, uid) || h.allowed(other, uid) {
			report.OtherViewers++
		}
		if visiblePair(tx, uid, other) || h.allowed(uid, other) {
			report.OtherContacts++
		}
		return nil
	})
	return report, err
}

func visibilityCommand(args []string, input io.Reader, output io.Writer) error {
	f := flag.NewFlagSet("member-visibility", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	dir := f.String("data", "", "existing stopped data directory")
	mode := f.String("mode", "status", "status, owner-only, or shared")
	if f.Parse(args) != nil || f.NArg() != 0 || (*mode != "status" && *mode != "shared" && *mode != "owner-only") {
		return errors.New("expected member-visibility -data ABSOLUTE_DATA_DIRECTORY -mode status|owner-only|shared and one member name on stdin")
	}
	raw, err := io.ReadAll(io.LimitReader(input, 257))
	name := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 256 || name == "" || strings.ContainsAny(name, "\r\n") {
		return invalidMember
	}
	if *mode != "status" {
		if err = setMemberVisibility(*dir, name, *mode == "owner-only"); err != nil {
			return err
		}
	}
	db, err := visibilityDB(*dir, true)
	if err != nil {
		return err
	}
	defer db.Close()
	var out visibilityReport
	if err = db.View(func(tx *bolt.Tx) error {
		var err error
		out, err = verifyVisibility(tx, name)
		return err
	}); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(out)
}
