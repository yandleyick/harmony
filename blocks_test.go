package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func (f *fixture) setContactBlock(t *testing.T, by, target actor, value bool) {
	t.Helper()
	res := f.request(t, by, "POST", "/api/block", obj{"id": target.uid, "blocked": value}, 200)
	if !as[struct{ OK bool }](t, res).OK {
		t.Fatal("no block acknowledgement")
	}
}

func TestContactBlockValidationAndVisibility(t *testing.T) {
	f := startFixture(t, configuration{})
	owner, restricted, other := f.friends(t)
	valid := obj{"id": restricted.uid, "blocked": true}
	f.request(t, actor{}, "POST", "/api/block", valid, 401)
	f.request(t, other, "POST", "/api/block", valid, 403, "Origin", "https://other.invalid")
	for _, bad := range []obj{
		{"id": restricted.uid}, {"id": restricted.uid, "blocked": nil},
		{"id": restricted.uid, "blocked": "true"}, {"id": restricted.uid, "blocked": true, "from": owner.uid},
		{"id": other.uid, "blocked": true}, {"id": "g" + id(), "blocked": true},
	} {
		f.request(t, other, "POST", "/api/block", bad, 400)
	}
	f.request(t, other, "POST", "/api/block", obj{"id": id(), "blocked": false}, 404)
	dir := f.app.dir
	f.stop()
	check(t, setMemberVisibility(dir, "Bob", true))
	f = startFixture(t, configuration{dir: dir})
	f.request(t, other, "POST", "/api/block", valid, 404)
	f.request(t, restricted, "POST", "/api/block", obj{"id": other.uid, "blocked": true}, 404)
	f.setContactBlock(t, restricted, owner, true)
	f.request(t, owner, "POST", "/api/messages", obj{"peer": restricted.uid, "text": envelope("no override")}, 403)
}

func TestContactBlockBothWaysAndRestart(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	a, b, e := f.friends(t)
	payload := bytes.Repeat([]byte{27}, 48)
	old := f.publishDM(t, a, b, f.stageChat(t, a, b.uid, payload, len(payload)))
	pendingA := f.stageChat(t, a, b.uid, payload, len(payload))
	pendingB := f.stageChat(t, b, a.uid, payload, 17)
	other := f.stageChat(t, b, e.uid, payload, 17)
	f.setContactBlock(t, b, a, true)
	f.setContactBlock(t, b, a, true)
	f.expectUsed(t, a, 96)
	f.stop()
	f = startFixture(t, cfg)
	for _, pair := range [][2]actor{{a, b}, {b, a}} {
		from, to := pair[0], pair[1]
		f.request(t, from, "POST", "/api/messages", obj{"peer": to.uid, "text": envelope("not sent")}, 403)
		f.request(t, from, "POST", "/api/uploads", obj{"peer": to.uid, "size": len(payload)}, 403)
		h := as[struct{ Messages []message }](t, f.request(t, from, "GET", "/api/messages?peer="+to.uid, nil, 200))
		if len(h.Messages) != 1 || h.Messages[0].ID != old.ID {
			t.Fatal("blocking changed prior direct history")
		}
		if got := f.request(t, from, "GET", "/api/files/"+old.File.ID, nil, 200); !bytes.Equal(got.body, payload) {
			t.Fatal("previously delivered attachment changed")
		}
	}
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "file": pendingA, "text": envelope("send")}, 404)
	f.request(t, b, "PATCH", "/api/uploads/"+pendingB, payload[17:], 404, "Upload-Offset", "17")
	f.request(t, b, "GET", "/api/uploads/"+other, nil, 200)
	f.request(t, a, "POST", "/api/messages", obj{"peer": e.uid, "text": envelope("unrelated")}, 200)
	f.request(t, e, "POST", "/api/groups", obj{"members": []string{a.uid, b.uid}}, 403)
	f.request(t, b, "POST", "/api/groups", obj{"members": []string{a.uid, e.uid}}, 403)
	f.setContactBlock(t, a, b, true)
	f.setContactBlock(t, b, a, false)
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("still blocked")}, 403)
	f.setContactBlock(t, a, b, false)
	f.request(t, a, "GET", "/api/uploads/"+pendingA, nil, 404)
	f.request(t, b, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("resumed")}, 200)
	f.chatGroup(t, e, a, b)
}

func TestContactBlockSignalingAfterRestart(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	a, b, e := f.friends(t)
	f.setContactBlock(t, b, a, true)
	f.stop()
	f = startFixture(t, cfg)
	// Wait for both senders' next messages at a third peer before the
	// sentinel, so the test never relies on timing for a negative assertion.
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	ce := f.connect(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	write := func(sender *websocket.Conn, target actor, text string) {
		check(t, wsjson.Write(ctx, sender, obj{"type": "signal", "to": target.uid, "data": obj{"box": envelope(text)}}))
	}
	write(ca, b, "drop")
	write(ca, e, "barrier A")
	write(cb, a, "drop")
	write(cb, e, "barrier B")
	for i := 0; i < 2; i++ {
		receive(t, ce, "signal")
	}
	write(ce, a, "ready")
	write(ce, b, "ready")
	for _, reader := range []*websocket.Conn{ca, cb} {
		for {
			var frame event
			check(t, wsjson.Read(ctx, reader, &frame))
			if frame.Type == "presence" {
				continue
			}
			if frame.Type != "signal" || frame.From != e.uid {
				t.Fatal("blocked signal reached a peer")
			}
			break
		}
	}
}

func TestContactBlockGroupViews(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	first := f.groupPost(t, a, g, "first", "")
	blocked := f.groupPost(t, e, g, "second", "")
	f.setContactBlock(t, b, e, true)
	visible := f.chat(t, b, g.ID)
	if visible.Last == nil || visible.Last.ID != first.ID || visible.Unread != 1 || !slices.Equal(visible.ActiveMembers, g.ActiveMembers) {
		t.Fatal("blocked group preview or roster changed")
	}
	cb := f.connect(t, b)
	f.groupPost(t, e, g, "hidden", "")
	last := f.groupPost(t, a, g, "visible", "")
	if got := receive(t, cb, "message"); got.Message.ID != last.ID {
		t.Fatal("blocked sender generated a group notification")
	}
	h := as[struct{ Messages []message }](t, f.request(t, b, "GET", "/api/messages?peer="+g.ID, nil, 200))
	if !slices.Equal(h.Messages, []message{first, last}) || f.chat(t, b, g.ID).Unread != 2 {
		t.Fatal("incorrect per-reader history or unread count")
	}
	f.request(t, b, "POST", "/api/read", obj{"peer": g.ID, "id": first.ID}, 200)
	f.request(t, e, "DELETE", "/api/messages/"+blocked.ID+"?peer="+g.ID, nil, 200)
	if f.chat(t, b, g.ID).Unread != 1 {
		t.Fatal("hidden deletion removed visible unread message")
	}
	f.request(t, a, "DELETE", "/api/messages/"+last.ID+"?peer="+g.ID, nil, 200)
	if state := f.chat(t, b, g.ID); state.Last == nil || state.Last.ID != first.ID || state.Unread != 0 {
		t.Fatal("deletion resurrected blocked summary")
	}
	fid := f.stageChat(t, e, g.ID, make([]byte, 45), 45)
	attachment := f.groupPost(t, e, g, "hidden attachment", fid)
	f.request(t, b, "GET", "/api/files/"+fid, nil, 404)
	f.request(t, a, "GET", "/api/files/"+fid, nil, 200)
	f.setContactBlock(t, b, e, false)
	f.request(t, b, "GET", "/api/files/"+fid, nil, 200)
	if state := f.chat(t, b, g.ID); state.Last == nil || state.Last.ID != attachment.ID || state.Unread != 2 {
		t.Fatal("unblocking did not restore original encrypted group history")
	}
}

func TestContactBlockLobby(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	post := func(by actor, label string) lobbyView {
		return as[lobbyView](t, f.request(t, by, "POST", "/api/lobby", fakeLobbyCipher(label, a, b, e), 200))
	}
	old := post(e, "old")
	f.setContactBlock(t, b, e, true)
	cb := f.connect(t, b)
	post(e, "hidden")
	f.request(t, e, "DELETE", "/api/lobby/"+old.ID, nil, 200)
	allowed := post(a, "visible")
	var ev struct {
		Type string
		Post lobbyView
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	check(t, wsjson.Read(ctx, cb, &ev))
	if ev.Type != "lobby" || ev.Post.ID != allowed.ID {
		t.Fatal("blocked sender generated a lobby notification")
	}
	post(b, "outgoing")
	if got := lobbyPage(t, f, b, ""); len(got) != 2 || got[0].ID != allowed.ID {
		t.Fatal("incorrect lobby history for blocker")
	}
	if len(lobbyPage(t, f, e, "")) != 3 || len(lobbyPage(t, f, a, "")) != 3 {
		t.Fatal("personal block changed other members' lobby history")
	}
	f.setContactBlock(t, b, e, false)
	if len(lobbyPage(t, f, b, "")) != 3 {
		t.Fatal("unblocking did not restore lobby history")
	}
}

func TestContactBlockAfterTemporaryGroupBan(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	first := f.groupPost(t, a, g, "before", "")
	f.setContactBlock(t, b, e, true)
	f.request(t, a, "POST", "/api/moderate", obj{"id": b.uid, "action": "ban"}, 200)
	active := f.chat(t, a, g.ID)
	if len(active.ActiveMembers) != 2 || slices.Contains(active.ActiveMembers, b.uid) {
		t.Fatal("banned account still in group encryption roster")
	}
	f.request(t, a, "POST", "/api/lobby", fakeLobbyCipher("stale", a, b, e), 409)
	f.request(t, a, "POST", "/api/lobby", fakeLobbyCipher("during ban", a, e), 200)
	fid := f.stageChat(t, a, g.ID, make([]byte, 45), 45)
	gap := f.groupPost(t, a, active, "during ban", fid)
	f.request(t, a, "POST", "/api/moderate", obj{"id": b.uid, "action": "unban"}, 200)
	b.cookie = f.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200).cookie
	f.setContactBlock(t, b, e, false)
	f.request(t, e, "GET", "/api/files/"+fid, nil, 200)
	f.request(t, b, "GET", "/api/files/"+fid, nil, 404)
	f.request(t, b, "POST", "/api/read", obj{"peer": g.ID, "id": gap.ID}, 404)
	h := as[struct{ Messages []message }](t, f.request(t, b, "GET", "/api/messages?peer="+g.ID, nil, 200))
	if !slices.Equal(h.Messages, []message{first}) || len(lobbyPage(t, f, b, "")) != 0 {
		t.Fatal("unbanning exposed posts without a matching encryption envelope")
	}
	last := f.groupPost(t, e, g, "after", "")
	f.request(t, e, "DELETE", "/api/messages/"+last.ID+"?peer="+g.ID, nil, 200)
	if state := f.chat(t, b, g.ID); state.Last == nil || state.Last.ID != first.ID || state.Unread != 1 {
		t.Fatal("group summary surfaced a message sent during the ban")
	}
}

func TestContactBlockInFlight(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, _ := f.friends(t)
	fid := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 36}, 200)).ID
	body := &delayedBody{Reader: bytes.NewReader(make([]byte, 36)), beforeRead: func() {
		f.setContactBlock(t, b, a, true)
	}}
	req := httptest.NewRequest("PATCH", f.URL+"/api/uploads/"+fid, body)
	req.AddCookie(a.cookie)
	req.Header.Set("Upload-Offset", "0")
	req.Header.Set("Content-Type", binaryType)
	out := httptest.NewRecorder()
	f.app.handler().ServeHTTP(out, req)
	if body.beforeRead != nil || out.Code != 404 {
		t.Fatalf("in-flight upload committed across a block: %d", out.Code)
	}
	f.app.cleanupRemoved()
	f.expectUsed(t, a, 0)
	raw, err := json.Marshal(obj{"id": a.uid, "blocked": false})
	check(t, err)
	body = &delayedBody{Reader: bytes.NewReader(raw), beforeRead: func() {
		f.request(t, b, "POST", "/api/logout", obj{}, 200)
	}}
	req = httptest.NewRequest("POST", f.URL+"/api/block", body)
	req.AddCookie(b.cookie)
	req.Header.Set("Content-Type", "application/json")
	out = httptest.NewRecorder()
	f.app.handler().ServeHTTP(out, req)
	if body.beforeRead != nil || out.Code != 401 {
		t.Fatalf("stale session unblocked a member: %d", out.Code)
	}
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("still blocked")}, 403)
}
