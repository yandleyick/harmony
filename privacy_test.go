package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
)

func TestBootstrapSurvivesRestartAndRegeneratesWhenMissing(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), origin: "https://test.invalid"}
	start := func() string {
		s, err := openServer(cfg)
		check(t, err)
		defer s.close()
		link, err := os.ReadFile(s.ownerLink())
		check(t, err)
		return string(link)
	}
	first := start()
	if first != start() {
		t.Fatal("setup link rotated during normal restart")
	}
	path := (&server{configuration: cfg}).ownerLink()
	check(t, os.Remove(path))
	fresh := start()
	if fresh == first {
		t.Fatal("missing owner link not rotated")
	}
	check(t, os.WriteFile(path, []byte("https://untrusted.invalid/#invite="+token()), 0600))
	fixed := start()
	if fresh == fixed || !strings.HasPrefix(fixed, cfg.origin+"/#invite=") {
		t.Fatal("invalid link not repaired")
	}
}

func TestPrivateKeysAndEnvelopeValidation(t *testing.T) {
	f := startFixture(t, configuration{turnURLs: []string{"turn:192.0.2.1:3478"}, turnSecret: token(), secondaryURLs: []string{"turn:192.0.2.2:3478"}, secondarySecret: token(), relayOnly: true, region: "Primary"})
	key := f.setup(t)
	res := f.request(t, actor{}, "GET", "/api/setup", nil, 200)
	setup := as[obj](t, res)
	salt, _ := setup["authSalt"].(string)
	if len(setup) != 2 || setup["needed"] != true || len(salt) != 64 || salt == key || !validID(salt[:32]) || !validID(salt[32:]) {
		t.Fatal("setup should contain only status and independent public salt")
	}
	for _, keyName := range []string{"publicKey", "backup", "password"} {
		bad := signup("Alice", key)
		delete(bad, keyName)
		f.request(t, actor{}, "POST", "/api/register", bad, 400)
	}
	bad := signup("Alice", key)
	bad["password"] = "a-clear-text-password"
	f.request(t, actor{}, "POST", "/api/register", bad, 400)
	bad = signup("Alice", key)
	bad["backup"] = strings.Repeat("x", 513)
	f.request(t, actor{}, "POST", "/api/register", bad, 400)
	a, b, _ := f.friends(t)
	if status := as[obj](t, f.request(t, actor{}, "GET", "/api/setup", nil, 200)); status["needed"] != false || status["authSalt"] != salt {
		t.Fatal("wrong claimed status")
	}
	me := f.me(t, a)
	if !me.RelayOnly || me.Region != "Primary" || len(me.ICEServers) != 1 || len(me.SecondaryIceServers) != 1 || me.ICEServers[0].Credential == me.SecondaryIceServers[0].Credential {
		t.Fatal("incorrect regional credentials")
	}
	if me.Me.PublicKey != testKey("Alice") || me.Backup != testKey("backupAlice") {
		t.Fatal("bad owner keys")
	}
	for _, u := range me.Users {
		if u.PublicKey != testKey(u.Name) {
			t.Fatal("missing member key")
		}
	}
	raw := f.request(t, b, "GET", "/api/me", nil, 200).body
	for _, secret := range []string{f.app.turnSecret, f.app.secondarySecret, testKey("backupAlice"), testKey("backupEve"), testKey("pass")} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("sensitive data disclosed")
		}
	}
	for _, bad := range []string{"ordinary text", "h1.", "h1.has whitespace", "h1.bad+padding=", "h1." + strings.Repeat("A", 32000)} {
		f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": bad}, 400)
	}
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": "h1." + strings.Repeat("A", 31997)}, 200)
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	cb.SetReadLimit(210 << 10)
	if ev := receive(t, ca, "presence"); ev.User.PublicKey != testKey("Bob") {
		t.Fatal("public contact key missing from presence")
	}
	for _, data := range []obj{{"offer": "unencrypted"}, {"box": "unencrypted"}, {"box": "h1." + strings.Repeat("z", 200000)}} {
		check(t, wsjson.Write(t.Context(), ca, obj{"type": "signal", "to": b.uid, "data": data}))
	}
	good := "h1." + strings.Repeat("z", 199997)
	check(t, wsjson.Write(t.Context(), ca, obj{"type": "signal", "to": b.uid, "data": obj{"box": good}}))
	if ev := receive(t, cb, "signal"); ev.Data["box"] != good {
		t.Fatal("cleartext or oversized signal forwarded")
	}
}

func TestDeleteOnlyByAuthorAndReadCursorOnDeletedItem(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	send := func(text string) message {
		return as[message](t, f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope(text)}, 200))
	}
	m1, m2, m3 := send("first"), send("second"), send("third")
	path := func(m message, peer actor) string { return "/api/messages/" + m.ID + "?peer=" + peer.uid }
	f.request(t, e, "DELETE", path(m1, a), nil, 404)
	f.request(t, b, "DELETE", path(m1, a), nil, 403)
	f.request(t, b, "POST", "/api/read", obj{"peer": a.uid, "id": m1.ID}, 200)
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	receive(t, ca, "presence")
	f.request(t, a, "DELETE", path(m1, b), nil, 200)
	if ev := receive(t, ca, "deleted"); ev.ID != m1.ID || ev.Peer != b.uid {
		t.Fatal("author delete event invalid")
	}
	if ev := receive(t, cb, "deleted"); ev.ID != m1.ID || ev.Peer != a.uid {
		t.Fatal("recipient delete event invalid")
	}
	f.request(t, b, "POST", "/api/read", obj{"peer": a.uid, "id": m2.ID}, 200)
	if p := f.me(t, b).Users[0]; p.Unread != 1 || p.Last.ID != m3.ID {
		t.Fatal("missed entry just after deleted cursor")
	}
	f.request(t, a, "DELETE", path(m3, b), nil, 200)
	for _, who := range []actor{a, b} {
		if p := f.me(t, who).Users[0]; p.Unread != 0 || p.Last.ID != m2.ID {
			t.Fatal("last/unread not repaired")
		}
	}
	f.request(t, a, "DELETE", path(m2, b), nil, 200)
	f.request(t, a, "DELETE", path(m2, b), nil, 404)
	for _, u := range f.me(t, b).Users {
		if u.Last != nil || u.Unread != 0 {
			t.Fatal("stale deleted summary")
		}
	}
}

func TestOwnerRevocation(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	other := actor{cookie: f.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200).cookie}
	msg := as[message](t, f.request(t, b, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("existing")}, 200))
	upload := as[offsetResponse](t, f.request(t, b, "POST", "/api/uploads", obj{"peer": a.uid, "size": 123}, 200))
	incoming := as[offsetResponse](t, f.request(t, e, "POST", "/api/uploads", obj{"peer": b.uid, "size": 456}, 200))
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	receive(t, ca, "presence")
	path := "/api/users/" + b.uid
	f.request(t, e, "DELETE", path, nil, 403)
	f.request(t, a, "DELETE", "/api/users/"+a.uid, nil, 403)
	f.request(t, a, "DELETE", path, nil, 200)
	ev := receive(t, ca, "presence")
	if ev.User.ID != b.uid || !ev.User.Revoked || ev.User.Online {
		t.Fatal("missing revocation event")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, _, err := cb.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("revocation did not close socket")
	}
	for _, who := range []actor{b, other} {
		f.request(t, who, "GET", "/api/me", nil, 401)
		f.request(t, who, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("late")}, 401)
		f.request(t, who, "DELETE", "/api/messages/"+msg.ID+"?peer="+a.uid, nil, 401)
	}
	f.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 401)
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("late")}, 403)
	f.request(t, e, "POST", "/api/uploads", obj{"peer": b.uid, "size": 321}, 403)
	f.request(t, e, "GET", "/api/uploads/"+incoming.ID, nil, 404)
	for _, id := range []string{upload.ID, incoming.ID} {
		if _, err := os.Stat(f.app.filePath(id)); !os.IsNotExist(err) {
			t.Fatal("revoked transfer survived")
		}
	}
	if p := f.me(t, a).Users[0]; !p.Revoked || p.Online || p.Last.ID != msg.ID || p.PublicKey != testKey("Bob") {
		t.Fatal("history or public key did not survive revocation")
	}
	f.request(t, a, "GET", "/api/messages?peer="+b.uid, nil, http.StatusOK)
	f.request(t, actor{}, "POST", "/api/register", signup("bob", f.invite(t, a)), 409)
}
