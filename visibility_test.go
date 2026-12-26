package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"strings"
	"testing"
)

// None of the accounts or keys in these tests belong to a real member.
func TestOwnerOnlyDirectoryAndRestoration(t *testing.T) {
	f := startFixture(t, configuration{})
	owner, restricted, ordinary := f.friends(t)
	dir := f.app.dir
	oldLink := f.invite(t, restricted)
	old := as[message](t, f.request(t, ordinary, "POST", "/api/messages", obj{"peer": restricted.uid, "text": envelope("older")}, 200))
	secret := as[message](t, f.request(t, owner, "POST", "/api/messages", obj{"peer": restricted.uid, "text": envelope("owner")}, 200))
	original := f.me(t, restricted)
	f.stop()
	if !errors.Is(setMemberVisibility(dir, "Alice", true), invalidMember) || !errors.Is(setMemberVisibility(dir, "Bob1", true), invalidMember) {
		t.Fatal("wrong account accepted")
	}
	for _, mode := range []string{"owner-only", "owner-only", "status"} {
		var output bytes.Buffer
		check(t, visibilityCommand([]string{"-data", dir, "-mode", mode}, strings.NewReader("  bOb\n"), &output))
		for _, s := range []string{"Bob", owner.uid, ordinary.uid, restricted.uid, original.Backup} {
			if strings.Contains(output.String(), s) {
				t.Fatal("admin report contains private data")
			}
		}
		var report visibilityReport
		check(t, json.Unmarshal(output.Bytes(), &report))
		if report != (visibilityReport{OwnerOnly: true, OwnerAccess: true}) {
			t.Fatalf("unexpected scope %+v", report)
		}
	}
	f = startFixture(t, configuration{dir: dir})
	outsider := f.request(t, ordinary, "GET", "/api/me", nil, 200)
	for _, s := range []string{"Bob", restricted.uid, original.Me.PublicKey, old.Text, secret.Text, "directOnly", "ownerOnly"} {
		if bytes.Contains(outsider.body, []byte(s)) {
			t.Fatal("restricted metadata in ordinary directory")
		}
	}
	if p := as[profile](t, outsider); len(p.Users) != 1 || p.Users[0].ID != owner.uid {
		t.Fatal("incorrect ordinary directory")
	}
	o := f.me(t, owner)
	if len(o.Users) != 2 || o.Users[0].ID != restricted.uid || !o.Users[0].DirectOnly || o.Users[0].Last == nil || o.Users[0].Last.Text != secret.Text {
		t.Fatal("owner lost private contact or history")
	}
	r := f.me(t, restricted)
	if !r.Me.DirectOnly || r.Me.ID != restricted.uid || r.Backup != original.Backup || len(r.Users) != 1 || r.Users[0].ID != owner.uid || r.Users[0].Last == nil || r.Users[0].Last.Text != secret.Text {
		t.Fatal("wrong restricted directory or backup")
	}
	f.request(t, restricted, "POST", "/api/invites", obj{}, 403)
	f.request(t, actor{}, "POST", "/api/register", signup("NotAllowed", oldLink), 403)
	f.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200)
	// Legacy web windows must reach the unlock page on reconnect, without
	// expiring their cookie.
	f.request(t, ordinary, "GET", "/api/me", nil, 401, "Sec-Fetch-Mode", "cors")
	f.request(t, ordinary, "GET", "/api/me", nil, 200, "Sec-Fetch-Mode", "cors", "X-Harmony-Directory", "2")
	f.request(t, ordinary, "GET", "/api/me", nil, 401, "Sec-Fetch-Mode", "same-origin", "X-Forwarded-Uri", "/api/me")
	for _, pair := range [][2]actor{{restricted, ordinary}, {ordinary, restricted}} {
		a, b := pair[0], pair[1]
		f.request(t, a, "GET", "/api/messages?peer="+b.uid, nil, 404)
		f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("blocked")}, 404)
		f.request(t, a, "POST", "/api/read", obj{"peer": b.uid, "id": old.ID}, 404)
		f.request(t, a, "DELETE", "/api/messages/"+old.ID+"?peer="+b.uid, nil, 404)
		f.request(t, a, "DELETE", "/api/users/"+b.uid, nil, 404)
	}
	f.request(t, restricted, "POST", "/api/messages", obj{"peer": owner.uid, "text": envelope("allowed")}, 200)
	f.request(t, owner, "GET", "/api/messages?peer="+restricted.uid, nil, 200)
	newer := f.join(t, "Later", f.invite(t, owner))
	for _, u := range f.me(t, newer).Users {
		if u.ID == restricted.uid {
			t.Fatal("new member saw private account")
		}
	}
	f.stop()
	check(t, setMemberVisibility(dir, "BOB", false))
	f = startFixture(t, configuration{dir: dir})
	if p := f.me(t, restricted); p.Me.DirectOnly || len(p.Users) != 3 || p.Backup != original.Backup {
		t.Fatal("restoration damaged account")
	}
	if !bytes.Contains(f.request(t, ordinary, "GET", "/api/messages?peer="+restricted.uid, nil, 200).body, []byte(old.Text)) {
		t.Fatal("underlying conversation was changed")
	}
}

func TestOwnerOnlyPresenceAndSignals(t *testing.T) {
	f := startFixture(t, configuration{})
	owner, restricted, other := f.friends(t)
	dir := f.app.dir
	f.stop()
	check(t, setMemberVisibility(dir, "Bob", true))
	f = startFixture(t, configuration{dir: dir})
	ca := f.connect(t, owner)
	cx := f.connect(t, other)
	if e := receive(t, ca, "presence"); e.User.ID != other.uid || e.User.DirectOnly {
		t.Fatal("wrong regular peer")
	}
	cb := f.connect(t, restricted)
	if e := receive(t, ca, "presence"); e.User.ID != restricted.uid || !e.User.Online || !e.User.DirectOnly {
		t.Fatal("owner did not see private presence")
	}
	if p := f.me(t, other); len(p.Users) != 1 || p.Users[0].ID != owner.uid || !p.Users[0].Online {
		t.Fatal("wrong online directory")
	}
	send := func(from *websocket.Conn, to actor, text string) {
		check(t, wsjson.Write(t.Context(), from, obj{"type": "signal", "to": to.uid, "data": obj{"box": envelope(text)}}))
	}
	// Serialize with an allowed signal on each sender's connection. An unwanted
	// presence or blocked signal would then be at the front of the other queue.
	send(cx, restricted, "not delivered")
	send(cx, owner, "regular")
	if e := receive(t, ca, "signal"); e.From != other.uid {
		t.Fatal("regular signaling failed")
	}
	send(cb, other, "blocked")
	send(cb, owner, "private")
	if e := receive(t, ca, "signal"); e.From != restricted.uid {
		t.Fatal("private signaling failed")
	}
	send(ca, restricted, "ack")
	if e := receive(t, cb, "signal"); e.From != owner.uid || e.Data["box"] != envelope("ack") {
		t.Fatal("restricted session can be contacted by another member")
	}
	send(ca, other, "ack")
	if e := receive(t, cx, "signal"); e.From != owner.uid || e.Data["box"] != envelope("ack") {
		t.Fatal("ordinary member saw hidden presence or signal")
	}
	f.app.hub.profile(restricted.uid, id(), nil)
	if e := receive(t, ca, "profile"); e.ID != restricted.uid {
		t.Fatal("owner did not see profile update")
	}
	if e := receive(t, cb, "profile"); e.ID != restricted.uid {
		t.Fatal("missing private self update")
	}
	f.app.hub.profile(other.uid, id(), []string{restricted.uid, owner.uid})
	if e := receive(t, ca, "profile"); e.ID != other.uid {
		t.Fatal("profile key update failed")
	}
	send(ca, restricted, "barrier")
	if e := receive(t, cb, "signal"); e.From != owner.uid {
		t.Fatal("restricted session received other member's profile event")
	}
	f.request(t, restricted, "POST", "/api/logout", obj{}, 200)
	if e := receive(t, ca, "presence"); e.User.ID != restricted.uid || e.User.Online || !e.User.DirectOnly {
		t.Fatal("private disconnect incorrect")
	}
	send(ca, other, "after")
	if e := receive(t, cx, "signal"); e.From != owner.uid {
		t.Fatal("private event reached ordinary member")
	}
}
