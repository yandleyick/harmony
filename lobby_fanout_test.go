package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestLobbyFanoutSkipsOfflineAndSharesOnlyWithinOneAccount(t *testing.T) {
	h := &hub{clients: make(map[string]map[*client]struct{})}
	tab := func(uid string) *client {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		c := &client{ctx: ctx, cancel: cancel, user: user{ID: uid}, out: make(chan []byte, 1)}
		if h.clients[uid] == nil {
			h.clients[uid] = map[*client]struct{}{}
		}
		h.clients[uid][c] = struct{}{}
		return c
	}
	a, b := actor{uid: id()}, actor{uid: id()}
	post := lobbyPost{ID: id(), From: a.uid, At: 1, lobbyCipher: fakeLobbyCipher("synthetic", a, b)}
	post.Body = "h1." + strings.Repeat("A", 23997)
	for i := 0; i < 39; i++ {
		post.Keys[id()] = envelope(fmt.Sprint(i))
	}
	outsider := tab(id())
	closed := tab(a.uid)
	closed.cancel()
	if n := testing.AllocsPerRun(10, func() { h.deliverLobby(post) }); n != 0 {
		t.Fatalf("allocated %.1f times per post without eligible online recipients", n)
	}
	first, second, other := tab(a.uid), tab(a.uid), tab(b.uid)
	h.deliverLobby(post)
	if len(outsider.out) != 0 || len(closed.out) != 0 {
		t.Fatal("delivered a post to a later member or a closed socket")
	}
	frame := func(c *client) []byte {
		t.Helper()
		if len(c.out) != 1 {
			t.Fatal("recipient did not receive exactly one post")
		}
		raw := <-c.out
		var event struct {
			Type string
			Post lobbyView
		}
		check(t, json.Unmarshal(raw, &event))
		if event.Type != "lobby" || event.Post != post.view(c.user.ID) {
			t.Fatal("wrong recipient envelope")
		}
		return raw
	}
	x, y, z := frame(first), frame(second), frame(other)
	if &x[0] != &y[0] || &x[0] == &z[0] {
		t.Fatal("frame reuse crossed an account boundary or skipped a matching tab")
	}
}
