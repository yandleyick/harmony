package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func (f *fixture) inviteCounts(t *testing.T, who actor, limit, accepted, pending int) inviteStatus {
	t.Helper()
	want := max(0, limit-accepted-pending)
	checkCounts := func(s inviteStatus) {
		t.Helper()
		if s.Limit != limit || s.Accepted != accepted || s.Pending != pending || s.Remaining != want || s.Links == nil || len(s.Links) != pending {
			t.Fatalf("wrong invitation status %d/%d/%d/%d", s.Limit, s.Accepted, s.Pending, s.Remaining)
		}
	}
	result := f.request(t, who, "GET", "/api/invites", nil, 200)
	if result.headers.Get("Cache-Control") != "no-store" {
		t.Fatal("invitation status is cacheable")
	}
	status := as[inviteStatus](t, result)
	checkCounts(status)
	me := as[struct{ Invites inviteStatus }](t, f.request(t, who, "GET", "/api/me", nil, 200))
	checkCounts(me.Invites)
	if !slices.Equal(me.Invites.Links, status.Links) {
		t.Fatal("unmatched invitation listings")
	}
	return status
}

func (f *fixture) issue(t *testing.T, who actor, count int) issuedInvites {
	t.Helper()
	before := time.Now().Add(24*time.Hour).Unix() * 1000
	batch := as[issuedInvites](t, f.request(t, who, "POST", "/api/invites", obj{"count": count}, 200))
	if len(batch.Invites) != count || len(batch.IDs) != count || batch.ExpiresAt < before || batch.ExpiresAt > time.Now().Add(24*time.Hour).Unix()*1000 ||
		count == 1 && batch.Invite != batch.Invites[0] || count > 1 && batch.Invite != "" {
		t.Fatal("batch response has invalid size, expiry or legacy token")
	}
	seen := map[string]bool{}
	for i, v := range batch.Invites {
		opaque := batch.IDs[i]
		if !backupHash(v) || !validID(opaque) || seen[v] || seen[opaque] || strings.Contains(v, opaque) || strings.Contains(digest(v), opaque) ||
			!slices.Contains(batch.Status.Links, pendingInvite{ID: opaque, ExpiresAt: batch.ExpiresAt}) {
			t.Fatal("malformed, exposed, duplicated or unlisted invitation")
		}
		seen[v], seen[opaque] = true, true
	}
	return batch
}

func (f *fixture) expireInvite(t *testing.T, by actor, link string) {
	t.Helper()
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		return put(tx, invites, digest(link), session{UID: by.uid, Expires: time.Now().Unix()})
	}))
}

func TestInvitesTwoLevelsLifetimeRevocationAndExpiry(t *testing.T) {
	f := startFixture(t, configuration{})
	owner := f.join(t, "Owner", f.setup(t))
	f.inviteCounts(t, owner, 20, 0, 0)
	for _, body := range []any{obj{"count": -2}, obj{"count": 0}, obj{"count": 21}, obj{"count": 2.2}, obj{"count": "1"}, obj{"count": nil}, obj{"uid": "owner"}, []byte("null")} {
		f.request(t, owner, "POST", "/api/invites", body, 400)
	}
	f.inviteCounts(t, owner, 20, 0, 0)
	batch := f.issue(t, owner, 20)
	if batch.Status.Remaining != 0 || batch.Status.Pending != 20 {
		t.Fatal("batch reservation not reflected in reply")
	}
	f.request(t, owner, "POST", "/api/invites", obj{}, 409)
	f.expireInvite(t, owner, batch.Invites[0])
	f.request(t, actor{}, "POST", "/api/register", signup("Too late", batch.Invites[0]), 403)
	f.request(t, owner, "DELETE", "/api/invites/"+batch.IDs[0], nil, 404)
	f.request(t, owner, "POST", "/api/invites", obj{"count": 2}, 409)
	f.inviteCounts(t, owner, 20, 0, 19)
	replacement := f.issue(t, owner, 1)
	f.request(t, actor{}, "POST", "/api/register", signup("owner", replacement.Invite), 409)
	f.inviteCounts(t, owner, 20, 0, 20)
	direct := f.join(t, "Direct", replacement.Invite)
	f.inviteCounts(t, owner, 20, 1, 19)
	f.request(t, owner, "DELETE", "/api/invites/"+replacement.IDs[0], nil, 404)
	f.inviteCounts(t, direct, 1, 0, 0)
	f.request(t, direct, "POST", "/api/invites", obj{"count": 2}, 409)
	old := f.issue(t, direct, 1)
	f.expireInvite(t, direct, old.Invite)
	f.inviteCounts(t, direct, 1, 0, 0)
	f.request(t, actor{}, "POST", "/api/register", signup("Too late", old.Invite), 403)
	link := f.issue(t, direct, 1)
	f.request(t, direct, "POST", "/api/invites", obj{}, 409)
	second := f.join(t, "Second", link.Invite)
	f.inviteCounts(t, second, 0, 0, 0)
	f.request(t, second, "POST", "/api/invites", obj{}, 403)
	f.inviteCounts(t, direct, 1, 1, 0)
	f.request(t, direct, "DELETE", "/api/invites/"+link.IDs[0], nil, 404)
	f.request(t, owner, "DELETE", "/api/users/"+second.uid, nil, 200)
	f.request(t, direct, "POST", "/api/invites", obj{}, 409)
	f.inviteCounts(t, direct, 1, 1, 0)
	f.request(t, owner, "DELETE", "/api/users/"+direct.uid, nil, 200)
	f.request(t, owner, "POST", "/api/invites", obj{}, 409)
	f.inviteCounts(t, owner, 20, 1, 19)

	another := f.join(t, "Another", batch.Invites[1])
	pending := f.issue(t, another, 1)
	f.request(t, owner, "DELETE", "/api/users/"+another.uid, nil, 200)
	f.request(t, actor{}, "POST", "/api/register", signup("Orphan", pending.Invite), 403)
	f.request(t, another, "GET", "/api/invites", nil, 401)
	check(t, f.app.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(invites)).Get([]byte(digest(pending.Invite))) != nil {
			t.Fatal("revocation retained a live link")
		}
		return nil
	}))
	f.inviteCounts(t, owner, 20, 2, 18)
}

func TestInvitesIssuerOnlyPrivacyAndCancel(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, c := f.friends(t)
	ca, cb := f.connect(t, a), f.connect(t, b)
	receive(t, ca, "presence")
	links := f.issue(t, b, 1)
	receive(t, cb, "invites")
	path := "/api/invites/" + links.IDs[0]
	f.request(t, actor{}, "GET", "/api/invites", nil, 401)
	for _, who := range []actor{{}, a, c} {
		want := 404
		if who.uid == "" {
			want = 401
		}
		f.request(t, who, "DELETE", path, nil, want)
	}
	f.request(t, b, "DELETE", "/api/invites/"+links.Invite, nil, 404)
	for _, who := range []actor{a, b, c} {
		for _, url := range []string{"/api/me", "/api/invites"} {
			body := string(f.request(t, who, "GET", url, nil, 200).body)
			if strings.Contains(body, links.Invite) || strings.Contains(body, digest(links.Invite)) ||
				strings.Contains(body, "invitedBy") || strings.Contains(body, links.IDs[0]) != (who == b) {
				t.Fatal("invitation status leaked or omitted an opaque ID")
			}
		}
	}
	got := as[inviteStatus](t, f.request(t, b, "DELETE", path, nil, 200))
	if got.Remaining != 1 || got.Pending != 0 || len(got.Links) != 0 {
		t.Fatal("wrong post-cancel status")
	}
	receive(t, cb, "invites")
	f.request(t, b, "DELETE", path, nil, 404)
	f.request(t, actor{}, "POST", "/api/register", signup("Gone", links.Invite), 403)
	f.inviteCounts(t, b, 1, 0, 0)
	f.inviteCounts(t, a, 20, 2, 0)
	accepted := f.invite(t, b)
	receive(t, cb, "invites")
	f.join(t, "Child", accepted)
	receive(t, cb, "invites")
	receive(t, cb, "presence")
	// No invite refresh should have reached an uninvolved owner.
	receive(t, ca, "presence")
	f.inviteCounts(t, b, 1, 1, 0)
}

func TestInvitesAllAcceptedPlusPreLimitExtra(t *testing.T) {
	f := startFixture(t, configuration{})
	owner := f.join(t, "Owner", f.setup(t))
	batch := f.issue(t, owner, 20)
	// Older servers issued unlimited links. Neither duplicate public keys
	// nor surplus live links can bypass the account-based acceptance limit.
	extra := token()
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		return put(tx, invites, digest(extra), session{UID: owner.uid, Expires: time.Now().Add(time.Hour).Unix()})
	}))
	var first actor
	for i, value := range batch.Invites {
		in := signup(fmt.Sprintf("Guest-%02d", i), value)
		in["publicKey"] = testKey("shared test public key")
		got := f.request(t, actor{}, "POST", "/api/register", in, 200)
		if i == 0 {
			first.cookie = got.cookie
			first.uid = f.me(t, first).Me.ID
		}
	}
	f.inviteCounts(t, owner, 20, 20, 1)
	f.request(t, actor{}, "POST", "/api/register", signup("Over cap", extra), 403)
	f.request(t, owner, "DELETE", "/api/invites/"+linkID(digest(extra)), nil, 200)
	child := f.join(t, "Child", f.invite(t, first))
	f.request(t, owner, "DELETE", "/api/users/"+first.uid, nil, 200)
	f.inviteCounts(t, owner, 20, 20, 0)
	f.request(t, owner, "POST", "/api/invites", obj{}, 409)
	// The surviving second-hop account must never inherit its parent's slot.
	f.inviteCounts(t, child, 0, 0, 0)
	f.request(t, child, "POST", "/api/invites", obj{}, 403)
}

func (f *fixture) parallelInvite(t *testing.T, count int, who actor) {
	t.Helper()
	start := make(chan struct{})
	results := make(chan int, 12)
	for range 12 {
		go func() {
			<-start
			req, err := http.NewRequest("POST", f.URL+"/api/invites", strings.NewReader(fmt.Sprintf(`{"count":%d}`, count)))
			if err != nil {
				results <- 0
				return
			}
			req.AddCookie(who.cookie)
			req.Header.Set("Origin", f.URL)
			req.Header.Set("Content-Type", "application/json")
			resp, err := f.Client().Do(req)
			if err != nil {
				results <- 0
				return
			}
			defer resp.Body.Close()
			results <- resp.StatusCode
		}()
	}
	close(start)
	var successes int
	for range 12 {
		switch <-results {
		case 200:
			successes++
		case 409:
		default:
			t.Fatal("unexpected concurrent invitation status")
		}
	}
	if successes != 1 {
		t.Fatalf("%d successful concurrent batches", successes)
	}
}

func TestInvitesConcurrentReservations(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, _ := f.friends(t)
	f.parallelInvite(t, 18, a)
	f.parallelInvite(t, 1, b)
	f.inviteCounts(t, a, 20, 2, 18)
	f.inviteCounts(t, b, 1, 0, 1)
}

func TestInvitesCancellationCompetesWithRegistration(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, _ := f.friends(t)
	link := f.issue(t, b, 1)
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for _, cancel := range []bool{true, false} {
		go func() {
			<-start
			var req *http.Request
			if cancel {
				req, _ = http.NewRequest("DELETE", f.URL+"/api/invites/"+link.IDs[0], nil)
				req.AddCookie(b.cookie)
			} else {
				data, _ := json.Marshal(signup("Potential", link.Invite))
				req, _ = http.NewRequest("POST", f.URL+"/api/register", bytes.NewReader(data))
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("Origin", f.URL)
			resp, err := f.Client().Do(req)
			if err != nil {
				statuses <- 0
				return
			}
			defer resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	close(start)
	x, y := <-statuses, <-statuses
	if min(x, y) != 200 || (max(x, y) != 403 && max(x, y) != 404) {
		t.Fatalf("race %d %d", x, y)
	}
	accepted := 0
	if max(x, y) == 404 {
		accepted = 1
	}
	f.inviteCounts(t, b, 1, accepted, 0)
	f.inviteCounts(t, a, 20, 2, 0)
}

func restoreInviteSnapshot(t *testing.T, data []byte) (string, error) {
	t.Helper()
	dir := t.TempDir()
	db, err := bolt.Open(filepath.Join(dir, "harmony.db"), 0600, nil)
	check(t, err)
	defer db.Close()
	r := &backupRestore{ctx: t.Context()}
	return dir, r.readSnapshot(db, bufio.NewScanner(bytes.NewReader(data)))
}

func TestInvitesDurableLineageOfflineStatusAndLegacy(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	a, b, c := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, b))
	f.request(t, a, "DELETE", "/api/users/"+d.uid, nil, 200)
	p := f.issue(t, c, 1)
	q := f.issue(t, a, 2)
	f.expireInvite(t, a, q.Invites[1])
	var data bytes.Buffer
	check(t, f.app.db.View(func(tx *bolt.Tx) error { return f.app.writeBackup(t.Context(), tx, &data) }))
	for _, token := range []string{p.Invite, q.Invites[0], q.Invites[1], a.cookie.Value} {
		if bytes.Contains(data.Bytes(), []byte(token)) || bytes.Contains(data.Bytes(), []byte(digest(token))) {
			t.Fatal("transient credential in archive")
		}
	}
	f.stop()
	var output bytes.Buffer
	dbFile := filepath.Join(cfg.dir, "harmony.db")
	before, err := os.ReadFile(dbFile)
	check(t, err)
	check(t, inviteSummary([]string{"-data", cfg.dir}, &output))
	var report map[string]int
	check(t, json.Unmarshal(output.Bytes(), &report))
	want := map[string]int{"accounts": 4, "owners": 1, "direct": 2, "secondHop": 1, "legacy": 0, "revoked": 1,
		"ownerLimit": 20, "ownerAccepted": 2, "ownerPending": 1, "ownerRemaining": 17, "pending": 2, "expired": 1}
	if len(report) != len(want) {
		t.Fatal("extra CLI fields")
	}
	for k, v := range want {
		if got, present := report[k]; !present || got != v {
			t.Fatalf("wrong %s: %d", k, got)
		}
	}
	after, err := os.ReadFile(dbFile)
	check(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("offline inventory altered database")
	}
	f = startFixture(t, cfg)
	f.inviteCounts(t, a, 20, 2, 1)
	f.inviteCounts(t, b, 1, 1, 0)
	f.inviteCounts(t, c, 1, 0, 1)
	f.stop()

	dir, err := restoreInviteSnapshot(t, data.Bytes())
	check(t, err)
	restore := startFixture(t, configuration{dir: dir})
	restore.request(t, a, "GET", "/api/me", nil, 401)
	login := func(name string) actor {
		return actor{cookie: restore.request(t, actor{}, "POST", "/api/login", signup(name, ""), 200).cookie}
	}
	restore.inviteCounts(t, login("Alice"), 20, 2, 0)
	restore.inviteCounts(t, login("Bob"), 1, 1, 0)
	restore.inviteCounts(t, login("Eve"), 1, 0, 0)
	restore.request(t, actor{}, "POST", "/api/register", signup("Stale", p.Invite), 403)
	restore.stop()

	// A malformed parent must never grant a fresh onward invitation.
	parent := []byte(`"invitedBy":"` + b.uid + `"`)
	if !bytes.Contains(data.Bytes(), parent) {
		t.Fatal("missing archived provenance")
	}
	broken := bytes.Replace(data.Bytes(), parent, []byte(`"invitedBy":"`+d.uid+`"`), 1)
	if _, err := restoreInviteSnapshot(t, broken); !errors.Is(err, backupInvalid) {
		t.Fatal("accepted corrupt ancestry")
	}

	// Older logical archives carried no inviter field. Their users remain
	// accessible but cannot create onward grants, including after restart.
	legacy := data.Bytes()
	for _, uid := range []string{a.uid, b.uid} {
		legacy = bytes.ReplaceAll(legacy, []byte(`,"invitedBy":"`+uid+`"`), nil)
	}
	dir, err = restoreInviteSnapshot(t, legacy)
	check(t, err)
	restore = startFixture(t, configuration{dir: dir})
	restore.inviteCounts(t, login("Alice"), 20, 3, 0)
	old := login("Bob")
	restore.inviteCounts(t, old, 0, 0, 0)
	restore.request(t, old, "POST", "/api/invites", obj{}, 403)
}
