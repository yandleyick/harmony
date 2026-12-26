package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/coder/websocket/wsjson"
	bolt "go.etcd.io/bbolt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeLobbyCipher(label string, members ...actor) lobbyCipher {
	c := lobbyCipher{Body: envelope(label) + testKey(label), Keys: map[string]string{}}
	for _, u := range members {
		c.Keys[u.uid] = envelope("key-"+label+u.uid) + testKey(label+u.uid)
	}
	return c
}
func lobbyPage(t *testing.T, f *fixture, u actor, before string) []lobbyView {
	t.Helper()
	return as[struct{ Messages []lobbyView }](t, f.request(t, u, "GET", "/api/lobby?before="+before, nil, 200)).Messages
}
func TestLobbyScopeAndFanout(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, d := f.friends(t)
	f.request(t, actor{}, "GET", "/api/lobby", nil, 401)
	f.request(t, actor{}, "POST", "/api/lobby", obj{}, 401)
	f.request(t, a, "POST", "/api/lobby", obj{"body": "plaintext"}, 400)
	f.request(t, a, "POST", "/api/lobby", fakeLobbyCipher("partial", a, b), 409)
	f.request(t, b, "POST", "/api/lobby", fakeLobbyCipher("sender missing", a, d), 400)
	f.request(t, a, "POST", "/api/lobby", fakeLobbyCipher("extra", a, b, d, actor{uid: id()}), 409)
	f.request(t, a, "GET", "/api/lobby?before=bad", nil, 400)
	if len(lobbyPage(t, f, a, "")) != 0 {
		t.Fatal("unexpected history")
	}
	conn := f.connect(t, b)
	payload := fakeLobbyCipher("first", a, b, d)
	res := f.request(t, a, "POST", "/api/lobby", payload, 200)
	m := as[lobbyView](t, res)
	if !validID(m.ID) || m.From != a.uid || m.Key != payload.Keys[a.uid] || bytes.Contains(res.body, []byte(payload.Keys[b.uid])) {
		t.Fatal("wrong sender view")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var ev struct {
		Type string
		Post lobbyView
	}
	check(t, wsjson.Read(ctx, conn, &ev))
	if ev.Type != "lobby" || ev.Post.Key != payload.Keys[b.uid] || ev.Post.Body != m.Body || ev.Post.ID != m.ID {
		t.Fatal("incorrect live fanout")
	}
	for _, u := range []actor{a, b, d} {
		all := f.request(t, u, "GET", "/api/lobby", nil, 200)
		if !bytes.Contains(all.body, []byte(payload.Keys[u.uid])) || bytes.Contains(all.body, []byte(`"keys"`)) || all.headers.Get("Cache-Control") != "no-store" {
			t.Fatal("wrong history envelope")
		}
		for id, k := range payload.Keys {
			if id != u.uid && bytes.Contains(all.body, []byte(k)) {
				t.Fatal("another member's envelope exposed")
			}
		}
	}
	conn.CloseNow()
	z := f.join(t, "Zed", f.invite(t, a))
	if len(lobbyPage(t, f, z, "")) != 0 {
		t.Fatal("later member saw old posts")
	}
	f.request(t, a, "POST", "/api/lobby", payload, 409)
	current := fakeLobbyCipher("new", a, b, d, z)
	m2 := as[lobbyView](t, f.request(t, b, "POST", "/api/lobby", current, 200))
	if zed := lobbyPage(t, f, z, ""); len(zed) != 1 || zed[0].ID != m2.ID {
		t.Fatal("wrong join boundary")
	}
	f.request(t, z, "DELETE", "/api/lobby/"+m2.ID, nil, 404)
	f.request(t, a, "DELETE", "/api/lobby/"+m2.ID, nil, 404)
	f.request(t, a, "DELETE", "/api/users/"+d.uid, nil, 200)
	f.request(t, d, "GET", "/api/lobby", nil, 401)
	f.request(t, d, "POST", "/api/lobby", current, 401)
	f.request(t, b, "POST", "/api/lobby", current, 409)
	f.request(t, b, "DELETE", "/api/lobby/"+m2.ID, nil, 200)
	f.request(t, b, "DELETE", "/api/lobby/"+m2.ID, nil, 404)
	if len(lobbyPage(t, f, z, "")) != 0 || len(lobbyPage(t, f, a, "")) != 1 {
		t.Fatal("wrong after deletion")
	}
	f.request(t, z, "POST", "/api/lobby", fakeLobbyCipher("latest", a, b, z), 200)
}
func TestLobbyPaginationRestartAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	a, b, c := f.friends(t)
	var prev string
	for i := 0; i < 55; i++ {
		m := as[lobbyView](t, f.request(t, a, "POST", "/api/lobby", fakeLobbyCipher(fmt.Sprint(i), a, b, c), 200))
		if m.ID <= prev {
			t.Fatal("post order")
		}
		prev = m.ID
	}
	f.stop()
	f = startFixture(t, configuration{dir: dir})
	tail := lobbyPage(t, f, b, "")
	if len(tail) != 50 || tail[49].ID != prev || len(lobbyPage(t, f, c, tail[0].ID)) != 5 {
		t.Fatal("wrong pagination after restart")
	}
	var data bytes.Buffer
	check(t, f.app.db.View(func(tx *bolt.Tx) error { return f.app.writeBackup(t.Context(), tx, &data) }))
	if !strings.Contains(data.String(), `"kind":"lobby-post"`) {
		t.Fatal("lobby missing")
	}
	dst := t.TempDir()
	db, err := bolt.Open(filepath.Join(dst, "harmony.db"), 0600, nil)
	check(t, err)
	state := backupRestore{ctx: t.Context()}
	check(t, state.readSnapshot(db, bufio.NewScanner(bytes.NewReader(data.Bytes()))))
	check(t, db.Close())
	var summary bytes.Buffer
	check(t, migrationCheck([]string{"-data", dst}, &summary))
	var mr migrationReport
	check(t, json.Unmarshal(summary.Bytes(), &mr))
	if mr.LobbyMessages != 55 {
		t.Fatal("wrong migration count")
	}
	restored := startFixture(t, configuration{dir: dst})
	restored.request(t, b, "GET", "/api/lobby", nil, 401)
	b.cookie = restored.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200).cookie
	if rows := lobbyPage(t, restored, b, ""); len(rows) != 50 || rows[49] != tail[49] {
		t.Fatal("snapshot mismatch")
	}
	newer := as[lobbyView](t, restored.request(t, b, "POST", "/api/lobby", fakeLobbyCipher("after restore", a, b, c), 200))
	if newer.ID <= prev {
		t.Fatal("sequence did not survive restore")
	}
}
