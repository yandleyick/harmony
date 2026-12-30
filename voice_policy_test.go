package main

import (
	"slices"
	"testing"

	"github.com/coder/websocket/wsjson"
)

func TestVoicePolicyMuteDeafenAndAudioOnly(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, c := f.friends(t)
	g := f.chatGroup(t, a, b, c)
	p := f.groupSockets(t, a, b, c)
	const one, two = "voice-1", "voice-2"
	policy := func(muted, deafened bool) {
		h := &f.app.hub
		h.mu.Lock()
		defer h.mu.Unlock()
		h.voiceRestrictions[b.uid] = voiceRestriction{Muted: muted, Deafened: deafened}
		h.applyVoicePolicyLocked(b.uid)
	}
	audio := func(room roomState) {
		t.Helper()
		check(t, wsjson.Write(t.Context(), p[1], obj{"type": "group-call", "group": room.Group,
			"action": "share", "call": room.Call, "audioOnly": true}))
	}
	// An old client without receive-side enforcement cannot join either mesh.
	for _, name := range []string{one, g.ID} {
		check(t, wsjson.Write(t.Context(), p[1], obj{"type": "group-call", "group": name, "action": "join"}))
		readRoom(t, p[1], name, "error")
	}
	controlRoom(t, p[0], one, "", "join")
	channelBroadcast(t, p, one, "join", 0)
	controlRoom(t, p[1], one, "", "join")
	r := channelBroadcast(t, p, one, "join", 0, 1)
	controlRoom(t, p[2], two, "", "join")
	outside := channelBroadcast(t, p, two, "join", 2)
	audio(r)
	if got := channelBroadcast(t, p, one, "share", 0, 1); got.Presenter != b.uid || !got.AudioOnly {
		t.Fatal("audio-only grant lost its mode or presenter")
	}
	controlRoom(t, p[2], two, outside.Call, "share")
	readRoom(t, p[2], two, "error")
	policy(true, false)
	if got := channelBroadcast(t, p, one, "policy", 0, 1); got.Presenter != "" || got.AudioOnly ||
		!slices.Equal(got.ServerMuted, []string{b.uid}) {
		t.Fatal("mute must revoke the presenter while keeping a listener")
	}
	audio(r)
	readRoom(t, p[1], one, "error")
	controlRoom(t, p[1], one, r.Call, "share")
	readRoom(t, p[1], one, "error")
	controlRoom(t, p[2], two, outside.Call, "share")
	if got := channelBroadcast(t, p, two, "share", 2); got.Presenter != c.uid || got.AudioOnly {
		t.Fatal("the presenter slot was not released for a screen")
	}
	policy(true, true)
	channelBroadcast(t, p, one, "leave", 0)
	for _, name := range []string{one, two} {
		controlRoom(t, p[1], name, "", "join")
		readRoom(t, p[1], name, "error")
	}
	// A shared-channel restriction must never spill into a private group.
	controlRoom(t, p[1], g.ID, "", "join")
	group := readRoomBroadcast(t, p, g.ID, "join")
	audio(group)
	if got := readRoomBroadcast(t, p, g.ID, "share"); !got.AudioOnly || got.Presenter != b.uid || len(got.ServerMuted) != 0 {
		t.Fatal("private-group sharing inherited a channel restriction")
	}
	policy(true, false)
	controlRoom(t, p[1], g.ID, group.Call, "leave")
	readRoomBroadcast(t, p, g.ID, "leave")
	controlRoom(t, p[1], one, "", "join")
	if got := channelBroadcast(t, p, one, "join", 0, 1); !slices.Equal(got.ServerMuted, []string{b.uid}) {
		t.Fatal("lifting a deafen also removed a separate mute")
	}
	policy(false, false)
	if got := channelBroadcast(t, p, one, "policy", 0, 1); len(got.ServerMuted) != 0 {
		t.Fatal("lifting a mute retained a silenced peer")
	}
}

func TestVoicePolicyBlockIsPairSpecific(t *testing.T) {
	for _, mode := range []string{"channel", "group"} {
		t.Run(mode, func(t *testing.T) {
			f := startFixture(t, configuration{})
			a, b, c := f.friends(t)
			name := "voice-1"
			if mode == "group" {
				name = f.chatGroup(t, a, b, c).ID
			}
			p := f.groupSockets(t, a, b, c)
			var room roomState
			for i := range p {
				controlRoom(t, p[i], name, "", "join")
				if mode == "group" {
					room = readRoomBroadcast(t, p, name, "join")
				} else {
					room = channelBroadcast(t, p, name, "join", []int{0, 1, 2}[:i+1]...)
				}
			}
			block := func(deny bool) {
				h := &f.app.hub
				h.mu.Lock()
				defer h.mu.Unlock()
				h.blockEdges[a.uid+b.uid] = deny
				h.applyVoiceBlockLocked(a.uid, b.uid)
			}
			block(true)
			for i, other := range []string{b.uid, a.uid} {
				if got := readRoom(t, p[i], name, "policy"); !slices.Equal(got.Unavailable, []string{other}) {
					t.Fatal("wrong pair exclusion")
				}
			}
			signal := func(i int, target string) {
				check(t, wsjson.Write(t.Context(), p[i], obj{"type": "group-signal", "group": name,
					"call": room.Call, "to": target, "data": obj{"box": envelope("fixture")}}))
			}
			for i, other := range []string{b.uid, a.uid} {
				signal(i, other)
				controlRoom(t, p[i], name, "", "state")
				readRoom(t, p[i], name, "state")
			}
			// Reading the next allowed signal is a barrier: a prior leaked
			// signal or a third-party policy notification fails this check.
			signal(0, c.uid)
			if receive(t, p[2], "group-signal").From != a.uid {
				t.Fatal("unrelated participant lost signaling")
			}
			controlRoom(t, p[2], name, "", "state")
			if got := readRoom(t, p[2], name, "state"); len(got.Unavailable) != 0 {
				t.Fatal("third participant learned another person's exclusion")
			}
			block(false)
			for _, c := range p[:2] {
				if got := readRoom(t, c, name, "policy"); len(got.Unavailable) != 0 {
					t.Fatal("unblock left a stale exclusion")
				}
			}
			signal(1, a.uid)
			if receive(t, p[0], "group-signal").From != b.uid {
				t.Fatal("unblocking failed to restore pair signaling")
			}
		})
	}
}
