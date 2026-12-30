package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestModerationAuthorityAndRecovery(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	owner, delegate, member := f.friends(t)
	moderate := func(who, target actor, action string, status int) {
		t.Helper()
		f.request(t, who, "POST", "/api/moderate", obj{"id": target.uid, "action": action}, status)
	}
	if !f.me(t, owner).Me.Admin || f.me(t, delegate).Me.Admin {
		t.Fatal("wrong initial permissions")
	}
	moderate(actor{}, member, "ban", 401)
	moderate(delegate, member, "mute", 403)
	moderate(owner, owner, "ban", 403)
	moderate(owner, member, "grant", 400)
	f.stop()
	type result struct {
		Admin       bool
		Fingerprint string
	}
	role := func(name, mode, expect string, ok bool) result {
		t.Helper()
		buf := new(bytes.Buffer)
		err := adminCommand([]string{"-data", cfg.dir, "-mode", mode, "-expect", expect}, strings.NewReader(name+"\n"), buf)
		if !ok {
			if err == nil {
				t.Fatal("unsafe role lookup or change")
			}
			return result{}
		}
		check(t, err)
		var r result
		check(t, json.Unmarshal(buf.Bytes(), &r))
		return r
	}
	role("Alice", "status", "", false)
	role("Nobody", "status", "", false)
	s := role("bob", "status", "", true)
	if s.Admin || len(s.Fingerprint) != 64 {
		t.Fatal("bad status")
	}
	role("Bob", "grant", "", false)
	role("Eve", "grant", s.Fingerprint, false)
	if !role("Bob", "grant", s.Fingerprint, true).Admin {
		t.Fatal("grant failed")
	}
	f = startFixture(t, cfg)
	if u := f.me(t, delegate).Me; !u.Admin || u.Owner {
		t.Fatal("incorrect delegated powers")
	}
	moderate(delegate, owner, "ban", 403)
	moderate(owner, delegate, "deafen", 403)
	moderate(delegate, member, "mute", 200)
	moderate(delegate, member, "deafen", 200)
	pending := f.invite(t, member)
	session2 := actor{cookie: f.request(t, actor{}, "POST", "/api/login", signup("Eve", ""), 200).cookie}
	f.stop()
	f = startFixture(t, cfg)
	if u := f.me(t, member).Me; !u.ServerMuted || !u.ServerDeafened {
		t.Fatal("voice policy lost on restart")
	}
	moderate(delegate, member, "ban", 200)
	moderate(delegate, member, "ban", 200)
	f.request(t, actor{}, "POST", "/api/register", signup("Late", pending), 403)
	f.request(t, actor{}, "POST", "/api/login", signup("Eve", ""), 401)
	f.stop()
	f = startFixture(t, cfg)
	f.request(t, member, "GET", "/api/me", nil, 401)
	moderate(delegate, member, "unban", 200)
	for _, old := range []actor{member, session2} {
		f.request(t, old, "GET", "/api/me", nil, 401)
	}
	fresh := actor{cookie: f.request(t, actor{}, "POST", "/api/login", signup("Eve", ""), 200).cookie}
	if u := f.me(t, fresh).Me; u.ID != member.uid || u.Banned || !u.ServerMuted || !u.ServerDeafened {
		t.Fatal("unban changed identity or other restrictions")
	}
	moderate(delegate, member, "unmute", 200)
	moderate(delegate, member, "undeafen", 200)
	if u := f.me(t, fresh).Me; u.ServerMuted || u.ServerDeafened {
		t.Fatal("voice restrictions persisted")
	}
	f.stop()
	if role("Bob", "remove", s.Fingerprint, true).Admin {
		t.Fatal("cannot remove role")
	}
	check(t, setMemberVisibility(cfg.dir, "Eve", true))
	role("Eve", "status", "", false)
	role("Bob", "grant", s.Fingerprint, true)
	f = startFixture(t, cfg)
	moderate(delegate, member, "ban", 404)
	f.stop()
	role("Bob", "remove", s.Fingerprint, true)
	f = startFixture(t, cfg)
	moderate(delegate, owner, "mute", 403)
}
