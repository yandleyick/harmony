package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func publicSignup(name string) obj {
	payload := signup(name, "unused")
	delete(payload, "invite")
	payload["public"] = true
	return payload
}

func (f *fixture) joinPublic(t *testing.T, name string) actor {
	t.Helper()
	res := f.request(t, actor{}, "POST", "/api/register", publicSignup(name), 200)
	who := actor{cookie: res.cookie}
	me := f.me(t, who).Me
	if !validID(me.ID) || me.Owner || me.Name != name {
		t.Fatal("public signup must create a regular account")
	}
	who.uid = me.ID
	return who
}

func (f *fixture) checkEnrollment(t *testing.T, owner actor, want enrollmentStatus) {
	t.Helper()
	paths := []string{"/api/setup"}
	if owner.cookie != nil {
		paths = append(paths, "/api/me", "/api/invites")
	}
	for _, path := range paths {
		res := f.request(t, owner, "GET", path, nil, 200)
		got := as[struct{ Enrollment *enrollmentStatus }](t, res)
		if got.Enrollment == nil || *got.Enrollment != want || res.headers.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s enrollment = %+v, want %+v", path, got.Enrollment, want)
		}
		if path == "/api/setup" {
			body := as[obj](t, res)
			if len(body) != 3 || body["needed"] != (owner.cookie == nil) || len(body["enrollment"].(map[string]any)) != 3 {
				t.Fatal("setup must contain only public salt, bootstrap state and enrollment aggregate")
			}
		}
	}
}

func TestPublicLimitConfigAndPrivateIsolation(t *testing.T) {
	for raw, want := range map[string]int{"": 0, "0": 0, "1": 1, " 12 ": 12, "40": 40} {
		t.Setenv("HARMONY_PUBLIC_LIMIT", raw)
		cfg, err := readConfig()
		check(t, err)
		if cfg.publicLimit != want {
			t.Fatalf("limit %q parsed as %d", raw, cfg.publicLimit)
		}
	}
	for _, raw := range []string{"-1", "+1", "01", "1.2", "41", "4000", "true", "unlimited", "1e1"} {
		t.Setenv("HARMONY_PUBLIC_LIMIT", raw)
		if _, err := readConfig(); err == nil || !strings.Contains(err.Error(), "HARMONY_PUBLIC_LIMIT") {
			t.Fatalf("accepted invalid limit %q", raw)
		}
	}
	for _, claimed := range []bool{false, true} {
		cfg := configuration{dir: t.TempDir()}
		f := startFixture(t, cfg)
		cfg.origin = f.URL
		f.request(t, actor{}, "POST", "/api/register", publicSignup("Stranger"), 403)
		if claimed {
			a := f.join(t, "Owner", f.setup(t))
			b := f.join(t, "First", f.invite(t, a))
			c := f.join(t, "Next", f.invite(t, b))
			f.inviteCounts(t, a, 20, 1, 0)
			f.inviteCounts(t, b, 1, 1, 0)
			f.inviteCounts(t, c, 0, 0, 0)
			f.request(t, a, "PUT", "/api/enrollment", obj{"paused": false}, 403)
			f.request(t, actor{}, "POST", "/api/register", publicSignup("Stranger"), 403)
		}
		if len(as[obj](t, f.request(t, actor{}, "GET", "/api/setup", nil, 200))) != 2 {
			t.Fatal("private setup response changed")
		}
		f.stop()
		cfg.publicLimit = 40
		if opened, err := openServer(cfg); err == nil {
			opened.close()
			t.Fatal("private database silently became public")
		}
		cfg.publicLimit = 0
		f = startFixture(t, cfg)
		f.request(t, actor{}, "POST", "/api/register", publicSignup("Stranger"), 403)
		if !claimed {
			f.join(t, "Owner", f.setup(t))
		}
	}
}

func TestPublicMembersBeforeOwnerAndBootstrapRestart(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), publicLimit: 2}
	f := startFixture(t, cfg)
	anon := actor{}
	key := f.setup(t)
	f.checkEnrollment(t, anon, enrollmentStatus{Limit: 2, Remaining: 2})
	both := publicSignup("Mixed")
	both["invite"] = key
	f.request(t, anon, "POST", "/api/register", both, 400)
	for _, field := range []string{"owner", "publicJoin", "invitedBy"} {
		bad := publicSignup("Rejected")
		bad[field] = true
		f.request(t, anon, "POST", "/api/register", bad, 400)
	}
	missingFlag := publicSignup("No flag")
	delete(missingFlag, "public")
	f.request(t, anon, "POST", "/api/register", missingFlag, 403)
	first := f.joinPublic(t, "Alice")
	f.request(t, anon, "POST", "/api/register", publicSignup("ALICE"), 409)
	f.request(t, anon, "POST", "/api/register", signup("Alice", key), 409)
	f.request(t, first, "PUT", "/api/enrollment", obj{"paused": true}, 403)
	f.request(t, first, "POST", "/api/invites", obj{}, 403)
	f.request(t, anon, "GET", "/owner-link.txt", nil, 404)
	f.checkEnrollment(t, anon, enrollmentStatus{Limit: 2, Remaining: 1})
	for _, path := range []string{"/api/setup", "/api/me", "/api/invites"} {
		body := string(f.request(t, first, "GET", path, nil, 200).body)
		if strings.Contains(body, key) || strings.Contains(body, digest(key)) || strings.Contains(body, "publicJoin") ||
			(path != "/api/setup" && strings.Contains(body, "enrollment")) {
			t.Fatal("setup credential or private enrollment detail exposed")
		}
	}
	var snapshot bytes.Buffer
	if err := f.app.db.View(func(tx *bolt.Tx) error { return f.app.writeBackup(t.Context(), tx, &snapshot) }); err == nil || snapshot.Len() != 0 {
		t.Fatal("unclaimed installation exported a logical backup")
	}
	cfg.origin = f.URL
	f.stop()
	migrationSummary(t, cfg.dir, false, key)
	restart, err := openServer(cfg)
	check(t, err)
	saved, err := os.ReadFile(restart.ownerLink())
	restart.close()
	check(t, err)
	if strings.TrimSpace(string(saved)) != cfg.origin+"/#invite="+key {
		t.Fatal("same-origin restart lost the pending owner link")
	}
	check(t, os.Remove(filepath.Join(cfg.dir, "owner-link.txt")))
	f = startFixture(t, cfg)
	newKey := f.setup(t)
	if key == newKey {
		t.Fatal("missing owner link was not replaced")
	}
	f.request(t, anon, "POST", "/api/register", signup("Not owner", key), 403)
	second := f.joinPublic(t, "Bob")
	f.checkEnrollment(t, anon, enrollmentStatus{Limit: 2})
	f.request(t, anon, "POST", "/api/register", publicSignup("Too late"), 409)
	owner := f.join(t, "Owner", newKey)
	if !f.me(t, owner).Me.Owner || f.me(t, first).Me.Owner || f.me(t, second).Me.Owner {
		t.Fatal("misassigned ownership")
	}
	if _, err := os.Stat(f.app.ownerLink()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("claimed owner link left on disk")
	}
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 2})
	f.request(t, anon, "POST", "/api/register", signup("Another", newKey), 403)
	f.request(t, first, "DELETE", "/api/users/"+second.uid, nil, 403)
	for _, who := range []actor{owner, first, second} {
		f.inviteCounts(t, who, 0, 0, 0)
		f.request(t, who, "POST", "/api/invites", obj{}, 403)
	}
	f.request(t, owner, "DELETE", "/api/users/"+first.uid, nil, 200)
	f.request(t, first, "GET", "/api/me", nil, 401)
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 2})
	f.request(t, anon, "POST", "/api/register", publicSignup("Replacement"), 409)
}

func TestPublicLastSlotRacesWithOwnerClaim(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), publicLimit: 40}
	f := startFixture(t, cfg)
	for i := range 39 {
		if i == 20 {
			// Use a second process lifetime so each loopback address stays
			// within the same sign-in throttle as a real client.
			f.stop()
			f = startFixture(t, cfg)
		}
		f.joinPublic(t, fmt.Sprintf("Member %02d", i))
	}
	f.checkEnrollment(t, actor{}, enrollmentStatus{Limit: 40, Remaining: 1})
	key := f.setup(t)
	type observed struct {
		owner bool
		code  int
	}
	start := make(chan struct{})
	replies := make(chan observed, 10)
	for i := range 10 {
		body := publicSignup(fmt.Sprintf("Last %d", i))
		claim := i >= 8
		if claim {
			body = signup(fmt.Sprintf("Claim %d", i), key)
		}
		data, err := json.Marshal(body)
		check(t, err)
		req, err := http.NewRequest("POST", f.URL+"/api/register", bytes.NewReader(data))
		check(t, err)
		req.Header.Set("Origin", f.URL)
		req.Header.Set("Content-Type", "application/json")
		go func() {
			<-start
			res, err := f.Client().Do(req)
			if err != nil {
				replies <- observed{}
				return
			}
			res.Body.Close()
			replies <- observed{claim, res.StatusCode}
		}()
	}
	close(start)
	var owners, members int
	for range 10 {
		reply := <-replies
		switch {
		case reply.owner && reply.code == 200:
			owners++
		case !reply.owner && reply.code == 200:
			members++
		case reply.owner && reply.code == 403, !reply.owner && reply.code == 409:
		default:
			t.Errorf("unexpected registration response %+v", reply)
		}
	}
	if owners != 1 || members != 1 {
		t.Fatalf("last slot issued %d owners and %d members", owners, members)
	}
	f.stop()
	report := migrationSummary(t, cfg.dir, true, key)
	if report.Accounts != 41 || report.Owners != 1 {
		t.Fatal("lifetime limit was not enforced in the stored accounts")
	}
	f = startFixture(t, cfg)
	f.request(t, actor{}, "POST", "/api/register", publicSignup("Over limit"), 409)
}

func TestPublicPauseOwnerRefreshAndRestart(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), publicLimit: 4}
	f := startFixture(t, cfg)
	owner := f.join(t, "Owner", f.setup(t))
	member := f.joinPublic(t, "One")
	a, b := f.connect(t, owner), f.connect(t, member)
	receive(t, a, "presence")
	path := "/api/enrollment"
	pause := obj{"paused": true}
	resume := obj{"paused": false}
	f.request(t, actor{}, "PUT", path, pause, 401)
	f.request(t, member, "PUT", path, pause, 403)
	f.request(t, owner, "PUT", path, pause, 403, "Origin", "https://other.invalid")
	for _, bad := range []any{obj{}, obj{"paused": nil}, obj{"paused": 0}, obj{"paused": "yes"}, obj{"paused": true, "limit": 99}, []byte("null")} {
		f.request(t, owner, "PUT", path, bad, 400)
	}
	want := enrollmentStatus{Limit: 4, Remaining: 3, Paused: true}
	if got := as[enrollmentStatus](t, f.request(t, owner, "PUT", path, pause, 200)); got != want {
		t.Fatalf("pause response %+v", got)
	}
	receive(t, a, "invites")
	f.checkEnrollment(t, owner, want)
	f.request(t, actor{}, "POST", "/api/register", publicSignup("Later"), 403)
	f.request(t, member, "PUT", path, resume, 403)
	f.request(t, owner, "PUT", path, resume, 200)
	receive(t, a, "invites")
	f.joinPublic(t, "Two")
	receive(t, a, "invites")
	receive(t, a, "presence")
	// A different member gets presence without enrollment notifications.
	receive(t, b, "presence")
	f.request(t, owner, "PUT", path, pause, 200)
	a.CloseNow()
	b.CloseNow()
	f.stop()
	cfg.publicLimit = 0
	f = startFixture(t, cfg)
	f.checkEnrollment(t, owner, enrollmentStatus{Paused: true})
	f.request(t, owner, "PUT", path, resume, 403)
	f.request(t, actor{}, "POST", "/api/register", publicSignup("Closed"), 403)
	f.request(t, owner, "POST", "/api/invites", obj{}, 403)
	f.stop()
	cfg.publicLimit = 1
	f = startFixture(t, cfg)
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 1, Paused: true})
	f.request(t, owner, "PUT", path, resume, 200)
	f.request(t, actor{}, "POST", "/api/register", publicSignup("No room"), 409)
	f.stop()
	cfg.publicLimit = 4
	f = startFixture(t, cfg)
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 4, Remaining: 2})
	// A request that passed the router before logout must not be able to
	// commit a toggle once the owner session has ended.
	body := &delayedBody{Reader: strings.NewReader(`{"paused":true}`), beforeRead: func() {
		f.request(t, owner, "POST", "/api/logout", obj{}, 200)
	}}
	req := httptest.NewRequest("PUT", f.URL+path, body)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(owner.cookie)
	out := httptest.NewRecorder()
	f.app.handler().ServeHTTP(out, req)
	if body.beforeRead != nil || out.Code != 401 {
		t.Fatalf("stale session changed public enrollment: %d", out.Code)
	}
	f.request(t, owner, "PUT", path, pause, 401)
	f.joinPublic(t, "After logout")
}

func TestPublicDisabledStillAllowsOwnerOnly(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), publicLimit: 2}
	f := startFixture(t, cfg)
	member := f.joinPublic(t, "First")
	f.stop()
	cfg.publicLimit = 0
	f = startFixture(t, cfg)
	f.checkEnrollment(t, actor{}, enrollmentStatus{Paused: true})
	f.request(t, actor{}, "POST", "/api/register", publicSignup("Late"), 403)
	owner := f.join(t, "Owner", f.setup(t))
	f.checkEnrollment(t, owner, enrollmentStatus{Paused: true})
	f.inviteCounts(t, owner, 0, 0, 0)
	f.inviteCounts(t, member, 0, 0, 0)
	f.request(t, owner, "PUT", "/api/enrollment", obj{"paused": false}, 403)
	f.stop()
	cfg.publicLimit = 2
	f = startFixture(t, cfg)
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 2, Remaining: 1})
	f.joinPublic(t, "Late")
	f.stop()
	migrationFixtureEdit(t, cfg.dir, func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(meta)).Put([]byte(enrollmentKey), []byte("invalid"))
	})
	cfg.publicLimit = 0
	if opened, err := openServer(cfg); err == nil {
		opened.close()
		t.Fatal("corrupt enrollment state silently fell back to private invites")
	}
}

func TestPublicBackupRestoreAndRestrictedVisibility(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), publicLimit: 3}
	f := startFixture(t, cfg)
	key := f.setup(t)
	first := f.joinPublic(t, "First")
	owner := f.join(t, "Owner", key)
	revoked := f.joinPublic(t, "Revoked")
	f.request(t, owner, "DELETE", "/api/users/"+revoked.uid, nil, 200)
	f.request(t, owner, "PUT", "/api/enrollment", obj{"paused": true}, 200)
	f.stop()
	check(t, setMemberVisibility(cfg.dir, "First", true))
	f = startFixture(t, cfg)
	var snapshot bytes.Buffer
	check(t, f.app.db.View(func(tx *bolt.Tx) error { return f.app.writeBackup(t.Context(), tx, &snapshot) }))
	for _, part := range []string{key, digest(key), owner.cookie.Value, digest(first.cookie.Value)} {
		if bytes.Contains(snapshot.Bytes(), []byte(part)) {
			t.Fatal("setup or session credential in public snapshot")
		}
	}
	f.stop()
	var summary bytes.Buffer
	check(t, inviteSummary([]string{"-data", cfg.dir}, &summary))
	var counts struct {
		Owners, OwnerLimit, OwnerRemaining, PublicMembers, Revoked int
		PublicPaused                                               bool
	}
	check(t, json.Unmarshal(summary.Bytes(), &counts))
	if counts.Owners != 1 || counts.OwnerLimit != 0 || counts.OwnerRemaining != 0 || counts.PublicMembers != 2 || counts.Revoked != 1 || !counts.PublicPaused {
		t.Fatalf("wrong public installation summary %+v", counts)
	}
	for _, edit := range [][2]string{
		{policyBackupVersion, backupVersion},
		{`"enrollment":"paused"`, `"enrollment":"other"`},
		{`"publicJoin":true`, `"publicJoin":false`},
		{`"publicJoin":true`, `"publicJoin":true,"invitedBy":"` + owner.uid + `"`},
	} {
		bad := strings.Replace(snapshot.String(), edit[0], edit[1], 1)
		if _, err := restoreInviteSnapshot(t, []byte(bad)); !errors.Is(err, backupInvalid) {
			t.Fatal("accepted incompatible public membership history")
		}
	}
	// A public v2 snapshot carries the same enrollment state, before blocks.
	legacy := strings.Replace(snapshot.String(), policyBackupVersion, publicBackupVersion, 1)
	_, err := restoreInviteSnapshot(t, []byte(legacy))
	check(t, err)
	dir, err := restoreInviteSnapshot(t, snapshot.Bytes())
	check(t, err)
	f = startFixture(t, configuration{dir: dir})
	f.request(t, owner, "GET", "/api/me", nil, 401)
	login := func(name string) actor {
		return actor{cookie: f.request(t, actor{}, "POST", "/api/login", signup(name, ""), 200).cookie}
	}
	owner = login("Owner")
	f.checkEnrollment(t, owner, enrollmentStatus{Paused: true})
	f.request(t, actor{}, "POST", "/api/register", publicSignup("New"), 403)
	f.stop()
	f = startFixture(t, configuration{dir: dir, publicLimit: 3})
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 3, Remaining: 1, Paused: true})
	f.request(t, actor{}, "POST", "/api/register", publicSignup("New"), 403)
	f.request(t, owner, "PUT", "/api/enrollment", obj{"paused": false}, 200)
	newcomer := f.joinPublic(t, "New")
	for _, u := range f.me(t, newcomer).Users {
		if u.ID == first.uid {
			t.Fatal("restored owner-only member appeared in public directory")
		}
	}
	limited := f.me(t, login("First"))
	if !limited.Me.DirectOnly || len(limited.Users) != 1 || !limited.Users[0].Owner {
		t.Fatal("restricted visibility not preserved through backup")
	}
	f.checkEnrollment(t, owner, enrollmentStatus{Limit: 3})
	f.request(t, actor{}, "POST", "/api/register", publicSignup("Fourth"), 409)
}
