package main

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func channelBroadcast(t *testing.T, sockets []*websocket.Conn, name, action string, members ...int) roomState {
	t.Helper()
	var first roomState
	var sessions map[string]string
	for i, c := range sockets {
		got := readRoom(t, c, name, action)
		if got.Self != slices.Contains(members, i) || len(got.Participants) != len(members) {
			t.Fatalf("unexpected participation at socket %d: action %s self %v participants %d", i, action, got.Self, len(got.Participants))
		}
		if i == 0 {
			first = got
		} else if got.Call != first.Call || got.Region != first.Region || got.Presenter != first.Presenter || !slices.Equal(got.Participants, first.Participants) {
			t.Fatal("channel observers see different rosters")
		}
		if got.Self {
			if sessions != nil && !maps.Equal(sessions, got.Sessions) {
				t.Fatal("participants see different join nonces")
			}
			sessions = got.Sessions
		}
	}
	return first
}

func TestVoiceChannelsMembershipCapacityAndDuplicateSockets(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.primaryRelayName = "West Coast"
	f := startFixture(t, cfg)
	a, b, c := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	e := f.join(t, "Elijah", f.invite(t, a))
	lateUser := f.join(t, "Fran", f.invite(t, a))
	g := f.chatGroup(t, a, b, c)
	p := f.groupSockets(t, a, b, c, d, e)
	const channel = "voice-1"
	for _, bad := range []string{"voice-0", "voice-6", "voice-01", "voice1", "VOICE-1", "voice-1extra", "voice-", "voice-2/", "lobby"} {
		if validVoiceChannel(bad) {
			t.Fatal("accepted bad voice channel")
		}
		controlRoom(t, p[0], bad, "", "join")
	}
	for _, name := range []string{"voice-1", "voice-2", "voice-3", "voice-4", "voice-5"} {
		controlRoom(t, p[0], name, "", "state")
		if got := readRoom(t, p[0], name, "state"); got.Call != "" {
			t.Fatal("empty channel was occupied")
		}
	}
	if got := f.request(t, a, "GET", "/api/messages?peer="+channel, nil, 0); got.status < 400 {
		t.Fatal("channel accepted as message history")
	}
	if got := f.request(t, a, "POST", "/api/uploads", obj{"peer": channel, "size": 56}, 0); got.status < 400 {
		t.Fatal("channel accepted as an attachment destination")
	}
	var state roomState
	active := []int{}
	for i := 0; i < 4; i++ {
		active = append(active, i)
		controlRoom(t, p[i], channel, state.Call, "join")
		state = channelBroadcast(t, p, channel, "join", active...)
	}
	if state.Region != "West Coast" || !slices.Equal(state.Participants, slices.Sorted(slices.Values([]string{a.uid, b.uid, c.uid, d.uid}))) {
		t.Fatal("wrong voice membership or relay region")
	}
	controlRoom(t, p[4], channel, state.Call, "join")
	if full := readRoom(t, p[4], channel, "error"); full.Self || len(full.Participants) != 4 {
		t.Fatal("fifth participant entered")
	}
	duplicate := f.connect(t, a)
	late := f.connect(t, lateUser)
	for _, tab := range []*websocket.Conn{duplicate, late} {
		initial := readRoom(t, tab, channel, "state")
		if initial.Self || initial.Call != state.Call || !slices.Equal(initial.Participants, state.Participants) {
			t.Fatal("opening a socket changed channel membership")
		}
	}
	p = append(p, duplicate)
	for _, tab := range p {
		receive(t, tab, "presence")
	}
	p = append(p, late)
	for _, name := range []string{channel, "voice-2", g.ID} {
		controlRoom(t, duplicate, name, "", "join")
		if readRoom(t, duplicate, name, "error").Self {
			t.Fatal("duplicate socket entered another room")
		}
	}
	for _, action := range []string{"share", "release", "leave"} {
		controlRoom(t, duplicate, channel, state.Call, action)
		readRoom(t, duplicate, channel, "error")
	}
	controlRoom(t, p[0], g.ID, "", "join")
	readRoom(t, p[0], g.ID, "error")
	controlRoom(t, p[0], channel, state.Call, "leave")
	left := channelBroadcast(t, p, channel, "leave", 1, 2, 3)
	if slices.Contains(left.Participants, a.uid) {
		t.Fatal("departed user remained in the roster")
	}
	controlRoom(t, p[4], channel, state.Call, "join")
	next := channelBroadcast(t, p, channel, "join", 1, 2, 3, 4)
	if !slices.Contains(next.Participants, e.uid) {
		t.Fatal("freed seat unavailable")
	}
	f.app.hub.mu.Lock()
	actual := slices.Clone(f.app.hub.rooms[channel].members)
	f.app.hub.mu.Unlock()
	if !slices.Equal(actual, next.Participants) {
		t.Fatal("channel retained a stale participant")
	}
}

func TestVoiceChannelSignalsStayBetweenCurrentParticipants(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, c := f.friends(t)
	e := f.join(t, "Extra", f.invite(t, a))
	p := f.groupSockets(t, a, b, c, e)
	p = append(p, f.connect(t, a))
	const one, two = "voice-1", "voice-2"
	controlRoom(t, p[0], one, "", "join")
	first := channelBroadcast(t, p, one, "join", 0)
	controlRoom(t, p[1], one, first.Call, "join")
	second := channelBroadcast(t, p, one, "join", 0, 1)
	controlRoom(t, p[2], two, "", "join")
	other := channelBroadcast(t, p, two, "join", 2)

	send := func(from int, to, name, call string) {
		t.Helper()
		check(t, wsjson.Write(t.Context(), p[from], obj{"type": "group-signal", "group": name, "call": call, "to": to, "from": e.uid, "data": obj{"box": envelope("synthetic"), "extra": "not forwarded"}}))
	}
	barrier := func(socket int) {
		t.Helper()
		controlRoom(t, p[socket], one, "", "state")
		readRoom(t, p[socket], one, "state")
	}
	for _, idx := range []int{2, 3, 4} {
		send(idx, b.uid, one, second.Call) // Other channel, observer, duplicate.
		barrier(idx)
	}
	send(0, c.uid, one, second.Call)
	send(0, c.uid, two, other.Call)
	send(0, e.uid, one, second.Call)
	send(0, b.uid, "voice-0", second.Call)
	send(0, b.uid, one, id())
	barrier(0)
	for idx := range p {
		barrier(idx)
	}
	send(0, b.uid, one, second.Call)
	if got := receive(t, p[1], "group-signal"); got.From != a.uid || len(got.Data) != 1 || got.Data["box"] != envelope("synthetic") {
		t.Fatal("authenticated routing altered")
	}
	controlRoom(t, p[0], one, second.Call, "leave")
	channelBroadcast(t, p, one, "leave", 1)
	controlRoom(t, p[4], one, second.Call, "join")
	channelBroadcast(t, p, one, "join", 1, 4)
	controlRoom(t, p[4], one, "", "state")
	if readRoom(t, p[4], one, "state").Sessions[a.uid] == second.Sessions[a.uid] {
		t.Fatal("rejoin kept old nonce")
	}
	send(0, b.uid, one, second.Call)
	barrier(0)
	barrier(1)
	send(1, a.uid, one, second.Call)
	if receive(t, p[4], "group-signal").From != b.uid {
		t.Fatal("peer couldn't reach rejoined socket")
	}
	barrier(0)
}

func TestVoiceChannelsOneScreenAndIndependentPrivateGroup(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, c := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	e := f.join(t, "Elijah", f.invite(t, a))
	g := f.chatGroup(t, c, d, e)
	p := f.groupSockets(t, a, b, c, d, e)
	controlRoom(t, p[2], g.ID, "", "join")
	group := readRoomBroadcast(t, p[2:], g.ID, "join")
	controlRoom(t, p[2], g.ID, group.Call, "share")
	readRoomBroadcast(t, p[2:], g.ID, "share")
	controlRoom(t, p[2], "voice-5", "", "join")
	readRoom(t, p[2], "voice-5", "error")
	names := []string{"voice-3", "voice-5"}
	users := []actor{a, b}
	states := make([]roomState, 2)
	for i, name := range names {
		controlRoom(t, p[i], name, "", "join")
		states[i] = channelBroadcast(t, p, name, "join", i)
	}
	for range 6 {
		start := make(chan struct{})
		done := make(chan error, 2)
		for i := range names {
			go func() {
				<-start
				done <- wsjson.Write(t.Context(), p[i], obj{"type": "group-call", "group": names[i], "call": states[i].Call, "action": "share"})
			}()
		}
		close(start)
		check(t, <-done)
		check(t, <-done)
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		var observed roomState
		err := wsjson.Read(ctx, p[4], &observed)
		cancel()
		check(t, err)
		winner := slices.Index(names, observed.Group)
		if winner < 0 || observed.Action != "share" || observed.Presenter != users[winner].uid || len(observed.Sessions) != 0 || observed.Self {
			t.Fatal("nonparticipant received invalid public screen state")
		}
		loser := 1 - winner
		channelBroadcast(t, p[:4], names[winner], "share", winner)
		if rejected := readRoom(t, p[loser], names[loser], "error"); rejected.Presenter != "" {
			t.Fatal("two simultaneous voice screens")
		}
		controlRoom(t, p[winner], names[winner], states[winner].Call, "release")
		channelBroadcast(t, p, names[winner], "release", winner)
		controlRoom(t, p[loser], names[loser], states[loser].Call, "share")
		if got := channelBroadcast(t, p, names[loser], "share", loser); got.Presenter != users[loser].uid {
			t.Fatal("screen not released to next room")
		}
		controlRoom(t, p[loser], names[loser], states[loser].Call, "release")
		channelBroadcast(t, p, names[loser], "release", loser)
	}
	controlRoom(t, p[2], g.ID, group.Call, "state")
	if got := readRoom(t, p[2], g.ID, "state"); got.Presenter != c.uid {
		t.Fatal("voice handoff changed private group sharing")
	}
}

func TestVoiceChannelReleaseOnDisconnectLogoutOrRevocation(t *testing.T) {
	for _, cause := range []string{"disconnect", "logout", "revoke"} {
		t.Run(cause, func(t *testing.T) {
			f := startFixture(t, configuration{})
			a, b, c := f.friends(t)
			p := f.groupSockets(t, a, b, c)
			const one, two = "voice-3", "voice-4"
			controlRoom(t, p[0], one, "", "join")
			room := channelBroadcast(t, p, one, "join", 0)
			controlRoom(t, p[1], one, room.Call, "join")
			channelBroadcast(t, p, one, "join", 0, 1)
			controlRoom(t, p[2], two, "", "join")
			other := channelBroadcast(t, p, two, "join", 2)
			controlRoom(t, p[1], one, room.Call, "share")
			channelBroadcast(t, p, one, "share", 0, 1)
			switch cause {
			case "disconnect":
				check(t, p[1].CloseNow())
			case "logout":
				f.request(t, b, "POST", "/api/logout", obj{}, 200)
			case "revoke":
				f.request(t, a, "DELETE", "/api/users/"+b.uid, nil, 200)
			}
			survivors := []*websocket.Conn{p[0], p[2]}
			left := channelBroadcast(t, survivors, one, "leave", 0)
			if left.Presenter != "" || left.Call != room.Call || left.Participants[0] != a.uid {
				t.Fatal("stale presenter or orphaned room")
			}
			for _, socket := range survivors {
				receive(t, socket, "presence")
			}
			controlRoom(t, p[2], two, other.Call, "share")
			channelBroadcast(t, survivors, two, "share", 1)
			controlRoom(t, p[0], one, room.Call, "leave")
			channelBroadcast(t, survivors, one, "leave")
			controlRoom(t, p[2], two, other.Call, "leave")
			channelBroadcast(t, survivors, two, "leave")
			f.app.hub.mu.Lock()
			empty := len(f.app.hub.rooms) == 0 && len(f.app.hub.voiceByUser) == 0
			f.app.hub.mu.Unlock()
			if !empty {
				t.Fatal("empty voice channel retained a seat")
			}
		})
	}
}

func TestVoiceChannelRespectsHostedBudget(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.sharedQuotaFile = filepath.Join(t.TempDir(), "status.json")
	f := startFixture(t, cfg)
	a, _, _ := f.friends(t)
	p := f.connect(t, a)
	controlRoom(t, p, "voice-4", "", "join")
	if state := readRoom(t, p, "voice-4", "error"); state.Error != meterPause || state.Call != "" {
		t.Fatal("voice channel joined despite a missing budget meter")
	}
}
