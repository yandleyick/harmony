package main

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func controlRoom(t *testing.T, c *websocket.Conn, gid, call, action string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	check(t, wsjson.Write(ctx, c, obj{"type": "group-call", "group": gid, "call": call, "action": action, "voicePolicy": 1}))
}
func readRoom(t *testing.T, c *websocket.Conn, gid, action string) roomState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var state roomState
	check(t, wsjson.Read(ctx, c, &state))
	if state.Type != "group-call" || state.Group != gid || state.Action != action {
		t.Fatalf("expected group-call %q, got %q %q", action, state.Type, state.Action)
	}
	if (action == "error") != (state.Error != "") {
		t.Fatal("inconsistent control error status")
	}
	expectSessions := len(state.Participants)
	if validVoiceChannel(gid) {
		if state.Initiator != "" {
			t.Fatal("voice channels should never ring other members")
		}
		if !state.Self {
			expectSessions = 0
		}
	}
	if !slices.IsSorted(state.Participants) || len(state.Participants) > 4 || state.Sessions == nil || len(state.Sessions) != expectSessions {
		t.Fatal("unexpected room membership")
	}
	if state.Presenter != "" && !slices.Contains(state.Participants, state.Presenter) {
		t.Fatal("nonparticipant screen grant")
	}
	for _, uid := range state.Participants {
		if !validID(uid) || expectSessions > 0 && !validID(state.Sessions[uid]) {
			t.Fatal("missing join nonce")
		}
	}
	if len(state.Participants) == 0 {
		if state.Call != "" || state.Initiator != "" || state.StartedAt != 0 || state.Self || state.Region != "" {
			t.Fatal("inactive or unavailable room leaked state")
		}
	} else if !validID(state.Call) || state.StartedAt <= 0 {
		t.Fatal("invalid active call")
	}
	return state
}
func readRoomBroadcast(t *testing.T, sockets []*websocket.Conn, gid, action string) roomState {
	t.Helper()
	var first roomState
	for i, c := range sockets {
		got := readRoom(t, c, gid, action)
		if i == 0 {
			first = got
			continue
		}
		if got.Call != first.Call || got.Presenter != first.Presenter || got.Region != first.Region ||
			!slices.Equal(got.Participants, first.Participants) || !maps.Equal(got.Sessions, first.Sessions) {
			t.Fatal("different views of the same room event")
		}
	}
	return first
}
func joinedRoom(t *testing.T, sockets []*websocket.Conn, gid string) roomState {
	t.Helper()
	var state roomState
	for i, c := range sockets {
		controlRoom(t, c, gid, state.Call, "join")
		state = readRoomBroadcast(t, sockets, gid, "join")
		if len(state.Participants) != i+1 || !state.Self {
			t.Fatal("participant did not join")
		}
	}
	return state
}

func TestGroupCallFourMembersConcurrentScreensAndStaleControls(t *testing.T) {
	f := startFixture(t, configuration{turnURLs: []string{"turn:192.0.2.1:3478"}, turnSecret: token(), relayOnly: true})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	g := f.chatGroup(t, a, b, e, d)
	alternate := f.chatGroup(t, b, e, d)
	users := []actor{a, b, e, d}
	sockets := f.groupSockets(t, users...)
	state := joinedRoom(t, sockets, g.ID)
	if state.Region != "Primary" || state.Initiator != a.uid || !slices.Equal(state.Participants, g.Members) {
		t.Fatal("four-way group call did not initialize")
	}
	controlRoom(t, sockets[1], alternate.ID, "", "join")
	readRoom(t, sockets[1], alternate.ID, "error")
	// Both callers get to the server independently. All four must observe
	// exactly one grant and the losing socket must receive a rejection.
	for round := 0; round < 12; round++ {
		start := make(chan struct{})
		done := make(chan error, 2)
		for _, c := range sockets[:2] {
			go func() {
				<-start
				done <- wsjson.Write(t.Context(), c, obj{"type": "group-call", "action": "share", "group": g.ID, "call": state.Call})
			}()
		}
		close(start)
		check(t, <-done)
		check(t, <-done)
		granted := readRoomBroadcast(t, sockets, g.ID, "share")
		if granted.Presenter != a.uid && granted.Presenter != b.uid {
			t.Fatal("wrong presenter")
		}
		winner := 0
		if granted.Presenter == b.uid {
			winner = 1
		}
		loser := 1 - winner
		if rejected := readRoom(t, sockets[loser], g.ID, "error"); rejected.Presenter != granted.Presenter {
			t.Fatal("competing grant replaced owner")
		}
		controlRoom(t, sockets[loser], g.ID, state.Call, "release")
		if got := readRoom(t, sockets[loser], g.ID, "state"); got.Presenter != users[winner].uid {
			t.Fatal("non-owner released presentation")
		}
		for _, action := range []string{"share", "release", "leave", "join"} {
			controlRoom(t, sockets[winner], g.ID, id(), action)
			if got := readRoom(t, sockets[winner], g.ID, "error"); got.Call != state.Call || got.Presenter != granted.Presenter || len(got.Participants) != 4 {
				t.Fatal("stale call control changed the active room")
			}
		}
		controlRoom(t, sockets[winner], g.ID, state.Call, "release")
		if got := readRoomBroadcast(t, sockets, g.ID, "release"); got.Presenter != "" {
			t.Fatal("screen release failed")
		}
	}
	controlRoom(t, sockets[2], g.ID, state.Call, "share")
	if got := readRoomBroadcast(t, sockets, g.ID, "share"); got.Presenter != e.uid {
		t.Fatal("presenter reassignment failed")
	}
	controlRoom(t, sockets[2], g.ID, state.Call, "leave")
	if got := readRoomBroadcast(t, sockets, g.ID, "leave"); got.Presenter != "" || len(got.Participants) != 3 {
		t.Fatal("leaving kept a screen grant")
	}
	controlRoom(t, sockets[3], g.ID, state.Call, "share")
	if got := readRoomBroadcast(t, sockets, g.ID, "share"); got.Presenter != d.uid {
		t.Fatal("screen slot did not reopen")
	}
}

func TestGroupCallLateMemberDuplicateTabAndOutsider(t *testing.T) {
	f := startFixture(t, configuration{turnURLs: []string{"turn:192.0.2.1:3478"}, turnSecret: token(), secondaryURLs: []string{"turn:192.0.2.2:3478"}, secondarySecret: token(), relayOnly: true})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	g := f.chatGroup(t, a, b, e)
	sockets := f.groupSockets(t, a, b, d)
	ca, cb, outsider := sockets[0], sockets[1], sockets[2]
	check(t, wsjson.Write(t.Context(), ca, obj{"type": "group-call", "action": "join", "group": g.ID, "region": "Secondary", "voicePolicy": 1}))
	first := readRoom(t, ca, g.ID, "join")
	if !first.Self || first.Region != "Secondary" || len(first.Participants) != 1 {
		t.Fatal("caller state mismatch")
	}
	if invited := readRoom(t, cb, g.ID, "join"); invited.Self || invited.Call != first.Call {
		t.Fatal("observer auto-joined")
	}
	for _, action := range []string{"state", "join", "share", "leave"} {
		controlRoom(t, outsider, g.ID, first.Call, action)
		if got := readRoom(t, outsider, g.ID, "error"); got.Call != "" || len(got.Participants) > 0 {
			t.Fatal("outsider received group state")
		}
	}
	controlRoom(t, ca, g.ID, first.Call, "share")
	readRoomBroadcast(t, sockets[:2], g.ID, "share")
	late := f.connect(t, e)
	got := readRoom(t, late, g.ID, "state")
	if got.Self || got.Presenter != a.uid || got.Call != first.Call || got.Region != "Secondary" || !maps.Equal(got.Sessions, first.Sessions) {
		t.Fatal("late member did not see current room")
	}
	for _, c := range sockets {
		receive(t, c, "presence")
	}
	duplicate := f.connect(t, a)
	if state := readRoom(t, duplicate, g.ID, "state"); state.Self || state.Presenter != a.uid {
		t.Fatal("second tab inherited active participation")
	}
	for _, action := range []string{"join", "share", "release", "leave"} {
		controlRoom(t, duplicate, g.ID, first.Call, action)
		if state := readRoom(t, duplicate, g.ID, "error"); state.Self || state.Presenter != a.uid || len(state.Participants) != 1 {
			t.Fatal("duplicate tab changed active state")
		}
	}
	controlRoom(t, late, g.ID, first.Call, "join")
	if next := readRoomBroadcast(t, []*websocket.Conn{ca, cb, late, duplicate}, g.ID, "join"); len(next.Participants) != 2 || next.Presenter != a.uid {
		t.Fatal("late member failed to join")
	}
	controlRoom(t, outsider, g.ID, "", "state")
	readRoom(t, outsider, g.ID, "error")
}

func TestGroupCallSignalAuthorizationAndOldSocket(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	g := f.chatGroup(t, a, b, e)
	sockets := f.groupSockets(t, a, b, e, d)
	ca, cb, observer, outsider := sockets[0], sockets[1], sockets[2], sockets[3]
	controlRoom(t, ca, g.ID, "", "join")
	first := readRoomBroadcast(t, sockets[:3], g.ID, "join")
	controlRoom(t, cb, g.ID, first.Call, "join")
	second := readRoomBroadcast(t, sockets[:3], g.ID, "join")
	signal := func(from *websocket.Conn, to, call, box string) {
		t.Helper()
		check(t, wsjson.Write(t.Context(), from, obj{"type": "group-signal", "group": g.ID, "call": call, "from": d.uid, "to": to, "data": obj{"box": box, "ignored": "omit"}}))
	}
	// Ordered commands on one socket provide a deterministic barrier. A
	// rejected signal would be ahead of the next control event if relayed.
	barrier := func(c *websocket.Conn) {
		t.Helper()
		controlRoom(t, c, g.ID, "", "state")
		action := "state"
		if c == outsider {
			action = "error"
		}
		readRoom(t, c, g.ID, action)
	}
	for _, source := range []*websocket.Conn{outsider, observer} {
		signal(source, a.uid, first.Call, envelope("forged"))
		barrier(source)
		barrier(ca)
	}
	signal(cb, a.uid, id(), envelope("stale"))
	signal(cb, a.uid, first.Call, "clear")
	signal(cb, e.uid, first.Call, envelope("not joined"))
	signal(cb, d.uid, first.Call, envelope("outside"))
	barrier(cb)
	barrier(ca)
	barrier(observer)
	barrier(outsider)
	good := envelope("directed")
	signal(cb, a.uid, first.Call, good)
	if ev := receive(t, ca, "group-signal"); ev.From != b.uid || len(ev.Data) != 1 || ev.Data["box"] != good {
		t.Fatal("authenticated sender or payload changed")
	}
	barrier(cb)
	barrier(observer)
	barrier(outsider)
	controlRoom(t, cb, g.ID, first.Call, "leave")
	readRoomBroadcast(t, sockets[:3], g.ID, "leave")
	fresh := f.connect(t, b)
	readRoom(t, fresh, g.ID, "state")
	controlRoom(t, fresh, g.ID, first.Call, "join")
	joined := readRoomBroadcast(t, []*websocket.Conn{ca, cb, observer, fresh}, g.ID, "join")
	if joined.Call != first.Call || joined.Sessions[b.uid] == second.Sessions[b.uid] {
		t.Fatal("rejoin did not rotate the join nonce")
	}
	signal(cb, a.uid, first.Call, envelope("departed socket"))
	barrier(cb)
	barrier(ca)
	controlRoom(t, cb, g.ID, first.Call, "leave")
	readRoom(t, cb, g.ID, "error")
	signal(fresh, a.uid, first.Call, good)
	if ev := receive(t, ca, "group-signal"); ev.From != b.uid || ev.Data["box"] != good {
		t.Fatal("new participant cannot signal")
	}
	signal(ca, b.uid, first.Call, good)
	if ev := receive(t, fresh, "group-signal"); ev.From != a.uid {
		t.Fatal("wrong destination socket")
	}
	barrier(cb)
	barrier(observer)
}

func TestGroupCallDisconnectLogoutAndRevocationRelease(t *testing.T) {
	for _, cause := range []string{"disconnect", "logout", "revoke"} {
		t.Run(cause, func(t *testing.T) {
			f := startFixture(t, configuration{})
			a, b, e := f.friends(t)
			g := f.chatGroup(t, a, b, e)
			sockets := f.groupSockets(t, a, b, e)
			ca, cb, ce := sockets[0], sockets[1], sockets[2]
			state := joinedRoom(t, sockets, g.ID)
			controlRoom(t, cb, g.ID, state.Call, "share")
			readRoomBroadcast(t, sockets, g.ID, "share")
			switch cause {
			case "disconnect":
				check(t, cb.CloseNow())
			case "logout":
				f.request(t, b, "POST", "/api/logout", obj{}, 200)
			case "revoke":
				f.request(t, a, "DELETE", "/api/users/"+b.uid, nil, 200)
			}
			remaining := []*websocket.Conn{ca, ce}
			left := readRoomBroadcast(t, remaining, g.ID, "leave")
			if left.Presenter != "" || len(left.Participants) != 2 || slices.Contains(left.Participants, b.uid) || left.Sessions[b.uid] != "" {
				t.Fatal("departed participant kept a slot")
			}
			for _, c := range remaining {
				event := receive(t, c, "presence")
				if event.User.ID != b.uid || event.User.Online || event.User.Revoked != (cause == "revoke") {
					t.Fatal("bad post-departure presence")
				}
				if cause == "revoke" {
					receive(t, c, "groups")
				}
			}
			controlRoom(t, ce, g.ID, state.Call, "share")
			if got := readRoomBroadcast(t, remaining, g.ID, "share"); got.Presenter != e.uid {
				t.Fatal("failed to reassign screen")
			}
			controlRoom(t, ce, g.ID, state.Call, "leave")
			readRoomBroadcast(t, remaining, g.ID, "leave")
			controlRoom(t, ca, g.ID, state.Call, "leave")
			if got := readRoomBroadcast(t, remaining, g.ID, "leave"); got.Call != "" || got.Presenter != "" {
				t.Fatal("room remained active")
			}
			h := &f.app.hub
			h.mu.Lock()
			clean := len(h.rooms) == 0 && len(h.voiceByUser) == 0
			h.mu.Unlock()
			if !clean {
				t.Fatal("empty call leaked hub state")
			}
			controlRoom(t, ca, g.ID, state.Call, "join")
			readRoom(t, ca, g.ID, "error")
			controlRoom(t, ca, g.ID, "", "join")
			if got := readRoomBroadcast(t, remaining, g.ID, "join"); got.Call == state.Call || got.Presenter != "" {
				t.Fatal("ended room inherited old state")
			}
		})
	}
}

func TestGroupCallArchiveStopsLastPresenter(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	sockets := f.groupSockets(t, a, b)
	state := joinedRoom(t, sockets, g.ID)
	controlRoom(t, sockets[0], g.ID, state.Call, "share")
	readRoomBroadcast(t, sockets, g.ID, "share")
	// Removing an observer leaves two authorized participants in this call.
	f.request(t, a, "DELETE", "/api/users/"+e.uid, nil, 200)
	for _, socket := range sockets {
		receive(t, socket, "presence")
		receive(t, socket, "groups")
	}
	controlRoom(t, sockets[0], g.ID, state.Call, "state")
	if got := readRoom(t, sockets[0], g.ID, "state"); len(got.Participants) != 2 || got.Presenter != a.uid {
		t.Fatal("observer removal ended a valid call")
	}
	// Removing the second participant archives the whole group and must
	// clean up the final presenter even while that browser stays online.
	f.request(t, a, "DELETE", "/api/users/"+b.uid, nil, 200)
	last := readRoom(t, sockets[0], g.ID, "leave")
	if len(last.Participants) == 1 {
		last = readRoom(t, sockets[0], g.ID, "leave")
	}
	if last.Call != "" || last.Presenter != "" || len(last.Participants) != 0 {
		t.Fatal("archived voice room is still live")
	}
	receive(t, sockets[0], "presence")
	receive(t, sockets[0], "groups")
	controlRoom(t, sockets[0], g.ID, "", "join")
	readRoom(t, sockets[0], g.ID, "error")
	h := &f.app.hub
	h.mu.Lock()
	empty := len(h.rooms) == 0 && len(h.voiceByUser) == 0
	h.mu.Unlock()
	if !empty {
		t.Fatal("archive did not release all voice state")
	}
}
