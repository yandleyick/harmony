package main

import (
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
)

func switchSharedFixture(t *testing.T, f *fixture, private *actor, enabled bool) *fixture {
	t.Helper()
	dir := f.app.dir
	f.stop()
	check(t, setMemberVisibility(dir, "Eve", enabled))
	f = startFixture(t, configuration{dir: dir})
	private.cookie = f.request(t, actor{}, "POST", "/api/login", signup("Eve", ""), 200).cookie
	return f
}

func TestOwnerOnlySharedHistory(t *testing.T) {
	f := startFixture(t, configuration{})
	owner, member, private := f.friends(t)
	other := f.join(t, "Dana", f.invite(t, owner))
	hidden := f.chatGroup(t, owner, member, private)
	public := f.chatGroup(t, owner, member, other)
	old := f.groupPost(t, member, hidden, "old", "")
	first := as[lobbyView](t, f.request(t, owner, "POST", "/api/lobby", fakeLobbyCipher("first", owner, member, private, other), 200))
	stale := fakeLobbyCipher("private", owner, member, private, other)
	secret := as[lobbyView](t, f.request(t, private, "POST", "/api/lobby", stale, 200))

	f = switchSharedFixture(t, f, &private, true)
	for _, who := range []actor{owner, member, private} {
		groups := f.chats(t, who)
		if who.uid == private.uid {
			if len(groups) != 0 {
				t.Fatal("private account can still list a group")
			}
		} else if len(groups) != 1 || groups[0].ID != public.ID {
			t.Fatal("unexpected group directory")
		}
		f.request(t, who, "GET", "/api/messages?peer="+hidden.ID, nil, 404)
		f.request(t, who, "POST", "/api/messages", obj{"peer": hidden.ID, "text": testGroupEnvelope(hidden.Members, "stale")}, 404)
		f.request(t, who, "POST", "/api/read", obj{"peer": hidden.ID, "id": old.ID}, 404)
		f.request(t, who, "POST", "/api/uploads", obj{"peer": hidden.ID, "size": 50}, 404)
		if _, err := f.app.groupMembers(who.uid, hidden.ID); err != missing {
			t.Fatal("existing group can still be called")
		}
	}
	f.request(t, member, "DELETE", "/api/messages/"+old.ID+"?peer="+hidden.ID, nil, 404)
	f.request(t, owner, "POST", "/api/groups", obj{"members": []string{member.uid, private.uid}}, 404)
	f.request(t, member, "POST", "/api/groups", obj{"members": []string{private.uid, other.uid}}, 404)
	f.request(t, private, "POST", "/api/groups", obj{"members": []string{owner.uid, other.uid}}, 404)
	f.groupPost(t, member, public, "still public", "")

	f.request(t, private, "GET", "/api/lobby", nil, 404)
	f.request(t, private, "POST", "/api/lobby", stale, 404)
	f.request(t, private, "DELETE", "/api/lobby/"+secret.ID, nil, 404)
	f.request(t, owner, "POST", "/api/lobby", stale, 409)
	latest := as[lobbyView](t, f.request(t, owner, "POST", "/api/lobby", fakeLobbyCipher("latest", owner, member, other), 200))
	for _, who := range []actor{owner, member, other} {
		rows := lobbyPage(t, f, who, "")
		if len(rows) != 2 || rows[0].ID != first.ID || rows[1].ID != latest.ID {
			t.Fatal("wrong visible lobby history")
		}
	}

	f = switchSharedFixture(t, f, &private, false)
	if got := f.chat(t, private, hidden.ID); got.Last == nil || *got.Last != old || !slices.Equal(got.Members, hidden.Members) {
		t.Fatal("restoring access lost group history")
	}
	if rows := lobbyPage(t, f, private, ""); len(rows) != 2 || rows[0].ID != first.ID || rows[1].ID != secret.ID {
		t.Fatal("restoring access lost history or exposed a post from the restricted interval")
	}
}

func TestOwnerOnlySharedTraffic(t *testing.T) {
	f := startFixture(t, configuration{})
	owner, member, private := f.friends(t)
	g := f.chatGroup(t, owner, member, private)
	f.request(t, member, "POST", "/api/uploads", obj{"peer": g.ID, "size": 100}, 200)
	old := as[lobbyView](t, f.request(t, owner, "POST", "/api/lobby", fakeLobbyCipher("old", owner, member, private), 200))
	f = switchSharedFixture(t, f, &private, true)
	for _, stale := range []*voiceRoom{
		{initiator: private.uid},
		{presenter: private.uid},
		{members: g.Members},
		{sessions: map[string]string{private.uid: id()}},
	} {
		if f.app.hub.sharedRoom(stale) {
			t.Fatal("stale room state included an owner-only identity")
		}
	}
	public := f.groupSockets(t, owner, member)
	controlRoom(t, public[0], "voice-1", "", "join")
	room := channelBroadcast(t, public, "voice-1", "join", 0)
	limited := f.connect(t, private)
	if receive(t, public[0], "presence").User.ID != private.uid {
		t.Fatal("owner did not receive direct presence")
	}
	for _, action := range []string{"state", "join", "share"} {
		controlRoom(t, limited, "voice-1", room.Call, action)
		controlRoom(t, limited, g.ID, "", action)
	}
	// A permitted direct signal orders the preceding rejected controls.
	check(t, wsjson.Write(t.Context(), limited, obj{"type": "signal", "to": owner.uid, "data": obj{"box": envelope("direct")}}))
	if receive(t, public[0], "signal").From != private.uid {
		t.Fatal("direct call to the owner failed")
	}
	controlRoom(t, public[1], "voice-1", room.Call, "join")
	channelBroadcast(t, public, "voice-1", "join", 0, 1)
	controlRoom(t, public[1], g.ID, "", "state")
	readRoom(t, public[1], g.ID, "error")
	check(t, f.app.expireGroupTransfers(time.Now().Add(groupUploadLifetime+time.Minute), ""))
	f.expectUsed(t, owner, 0)
	f.request(t, owner, "DELETE", "/api/lobby/"+old.ID, nil, 200)
	f.request(t, member, "POST", "/api/lobby", fakeLobbyCipher("public", owner, member), 200)
	for _, c := range public {
		if receive(t, c, "lobby-deleted").ID != old.ID {
			t.Fatal("wrong lobby deletion")
		}
		receive(t, c, "lobby")
	}
	// No initial voice snapshot, control reply, group or lobby event may
	// precede the owner's direct signal on the private socket.
	check(t, wsjson.Write(t.Context(), public[0], obj{"type": "signal", "to": private.uid, "data": obj{"box": envelope("reply")}}))
	if receive(t, limited, "signal").From != owner.uid {
		t.Fatal("direct call from the owner failed")
	}
}
