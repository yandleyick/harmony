package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

type obj = map[string]any

type fixture struct {
	*httptest.Server
	app  *server
	stop func()
}
type result struct {
	status  int
	headers http.Header
	body    []byte
	cookie  *http.Cookie
}
type actor struct {
	uid    string
	cookie *http.Cookie
}
type profile struct {
	Me                  user
	Users               []member
	ICEServers          []iceServer
	SecondaryIceServers []iceServer
	Relays              []relayOffer
	Backup              string
	Region              string
	RelayOnly           bool
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func as[T any](t *testing.T, res result) T {
	t.Helper()
	var v T
	check(t, json.Unmarshal(res.body, &v))
	return v
}

func startFixture(t *testing.T, cfg configuration) *fixture {
	t.Helper()
	if cfg.dir == "" {
		cfg.dir = t.TempDir()
	}
	ts := httptest.NewUnstartedServer(nil)
	cfg.addr = ts.Listener.Addr().String()
	cfg.origin = "http://" + cfg.addr
	s, err := openServer(cfg)
	check(t, err)
	s.passwordCost = bcrypt.MinCost
	ts.Config.Handler = s.handler()
	ts.Start()
	var once sync.Once
	f := &fixture{Server: ts, app: s}
	f.stop = func() { once.Do(func() { ts.Close(); s.close() }) }
	t.Cleanup(f.stop)
	return f
}

func (f *fixture) request(t *testing.T, who actor, method, path string, body any, want int, headers ...string) result {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch b := body.(type) {
		case []byte:
			reader = bytes.NewReader(b)
		case io.Reader:
			reader = b
		default:
			raw, err := json.Marshal(body)
			check(t, err)
			reader = bytes.NewReader(raw)
		}
	}
	r, err := http.NewRequest(method, f.URL+path, reader)
	check(t, err)
	if who.cookie != nil {
		r.AddCookie(who.cookie)
	}
	r.Header.Set("Origin", f.URL)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			r.Host = headers[i+1]
		} else {
			r.Header.Set(headers[i], headers[i+1])
		}
	}
	resp, err := f.Client().Do(r)
	check(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	check(t, err)
	res := result{status: resp.StatusCode, body: raw, headers: resp.Header}
	if cookies := resp.Cookies(); len(cookies) > 0 {
		res.cookie = cookies[0]
	}
	if want != 0 && res.status != want {
		t.Fatalf("%s %s: got %d, want %d, body %.300s", method, path, res.status, want, raw)
	}
	return res
}

func (f *fixture) me(t *testing.T, who actor) profile {
	t.Helper()
	return as[profile](t, f.request(t, who, "GET", "/api/me", nil, 200))
}
func (f *fixture) setup(t *testing.T) string {
	t.Helper()
	link, err := os.ReadFile(f.app.ownerLink())
	check(t, err)
	key, ok := strings.CutPrefix(strings.TrimSpace(string(link)), f.URL+"/#invite=")
	if !ok || len(key) != 64 {
		t.Fatal("invalid owner setup link")
	}
	return key
}
func (f *fixture) invite(t *testing.T, owner actor) string {
	t.Helper()
	v := as[struct{ Invite string }](t, f.request(t, owner, "POST", "/api/invites", obj{}, 200))
	if len(v.Invite) != 64 {
		t.Fatal("invite missing")
	}
	return v.Invite
}
func testKey(seed string) string {
	b := sha256.Sum256([]byte(seed))
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// Synthetic envelopes let server tests check validation and routing without
// needing access to any client's private keys.
func envelope(s string) string { return "h1." + testKey(s) }
func signup(name, invite string) obj {
	p := obj{"name": name, "password": testKey("pass")}
	if invite != "" {
		p["invite"] = invite
		p["publicKey"] = testKey(name)
		p["backup"] = testKey("backup" + name)
	}
	return p
}
func (f *fixture) join(t *testing.T, name, key string) actor {
	t.Helper()
	res := f.request(t, actor{}, "POST", "/api/register", signup(name, key), 200)
	if res.cookie == nil || !res.cookie.HttpOnly || res.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("incorrect session cookie")
	}
	who := actor{cookie: res.cookie}
	who.uid = f.me(t, who).Me.ID
	if !validID(who.uid) {
		t.Fatal("invalid account ID")
	}
	return who
}
func (f *fixture) friends(t *testing.T) (actor, actor, actor) {
	t.Helper()
	owner := f.join(t, "Alice", f.setup(t))
	bob := f.join(t, "Bob", f.invite(t, owner))
	eve := f.join(t, "Eve", f.invite(t, owner))
	return owner, bob, eve
}

func TestSetupAndMembership(t *testing.T) {
	f := startFixture(t, configuration{})
	anon := actor{}
	f.request(t, anon, "GET", "/healthz", nil, 200)
	site := f.request(t, anon, "GET", "/", nil, 200)
	if !strings.Contains(site.headers.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal("missing CSP")
	}
	f.request(t, anon, "GET", "/owner-link.txt", nil, 404)
	f.request(t, anon, "GET", "/api/me", nil, 401)
	f.request(t, anon, "POST", "/api/invites", obj{}, 401)
	f.request(t, anon, "POST", "/api/register", signup("Stranger", token()), 403)
	key := f.setup(t)
	f.request(t, anon, "POST", "/api/register", signup("Alice", key), 403, "Origin", "https://attacker.invalid")
	f.request(t, anon, "POST", "/api/register", signup("Alice", key), 403, "Host", "attacker.invalid")
	f.request(t, anon, "POST", "/api/register", signup("Alice", key), 403, "Sec-Fetch-Site", "cross-site")
	owner := f.join(t, "Alice", key)
	if _, err := os.Stat(f.app.ownerLink()); !os.IsNotExist(err) {
		t.Fatal("bootstrap secret was not removed")
	}
	f.request(t, anon, "POST", "/api/register", signup("Second", key), 403)
	if p := f.me(t, owner); !p.Me.Owner || len(p.Users) != 0 {
		t.Fatalf("unexpected initial users: %+v", p)
	}
	invite := f.invite(t, owner)
	f.request(t, anon, "POST", "/api/register", signup("aLiCe", invite), 409)
	bob := f.join(t, "Bob", invite)
	f.request(t, bob, "POST", "/api/invites", obj{}, 200)
	f.request(t, bob, "POST", "/api/invites", obj{}, 409)
	f.request(t, anon, "POST", "/api/register", signup("Friend", invite), 403)
	bad := signup("Alice", "")
	bad["password"] = testKey("wrong-passphrase")
	f.request(t, anon, "POST", "/api/login", bad, 401)
	session2 := actor{cookie: f.request(t, anon, "POST", "/api/login", signup("ALICE", ""), 200).cookie}
	f.request(t, owner, "POST", "/api/logout", obj{}, 200)
	f.request(t, owner, "GET", "/api/me", nil, 401)
	p := f.me(t, session2)
	if p.Me.ID != owner.uid || len(p.Users) != 1 || p.Users[0].ID != bob.uid || p.Users[0].Owner {
		t.Fatal("directory mismatch")
	}
	if bytes.Contains(f.request(t, bob, "GET", "/api/me", nil, 200).body, []byte("Hash")) {
		t.Fatal("credential metadata in directory")
	}
	check(t, f.app.prune(time.Now().Add(31*24*time.Hour)))
	f.request(t, session2, "GET", "/api/me", nil, 401)
	f.request(t, bob, "GET", "/api/me", nil, 401)
}

func TestAtomicInviteAndExpiry(t *testing.T) {
	f := startFixture(t, configuration{})
	owner := f.join(t, "Alice", f.setup(t))
	invite := f.invite(t, owner)
	start := make(chan struct{})
	statuses := make(chan int, 2)
	for _, name := range []string{"Alan", "Alex"} {
		go func() {
			<-start
			b, _ := json.Marshal(signup(name, invite))
			resp, err := f.Client().Post(f.URL+"/api/register", "application/json", bytes.NewReader(b))
			if err != nil {
				statuses <- 0
				return
			}
			resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	close(start)
	a, b := <-statuses, <-statuses
	if min(a, b) != 200 || max(a, b) != 403 {
		t.Fatalf("concurrent invite statuses %d %d", a, b)
	}
	expired := f.invite(t, owner)
	check(t, f.app.db.Update(func(tx *bolt.Tx) error { return put(tx, invites, digest(expired), session{UID: owner.uid, Expires: 1}) }))
	f.request(t, actor{}, "POST", "/api/register", signup("Late", expired), 403)
}

func TestMessageIsolationOrderingAndReadState(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	f.request(t, a, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("self")}, 404)
	f.request(t, e, "POST", "/api/messages", obj{"peer": a.uid, "text": "fake", "from": b.uid}, 400)
	f.request(t, b, "POST", "/api/messages", obj{"peer": a.uid, "text": " "}, 400)
	f.request(t, b, "POST", "/api/messages", obj{"peer": a.uid, "text": "h1." + strings.Repeat("x", 31998)}, 400)
	var sent []message
	for i := 0; i < 55; i++ {
		res := f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope(fmt.Sprintf("hello %d", i))}, 200)
		m := as[message](t, res)
		if m.From != a.uid || m.To != b.uid || m.At <= 0 || (i > 0 && m.ID <= sent[i-1].ID) {
			t.Fatal("invalid ordering")
		}
		sent = append(sent, m)
	}
	history := func(who actor, path string) []message {
		return as[struct{ Messages []message }](t, f.request(t, who, "GET", "/api/messages?peer="+path, nil, 200)).Messages
	}
	recent := history(b, a.uid)
	if len(recent) != 50 || recent[0] != sent[5] || recent[49] != sent[54] {
		t.Fatal("incorrect latest page")
	}
	earlier := history(a, b.uid+"&before="+recent[0].ID)
	if len(earlier) != 5 || earlier[4] != sent[4] {
		t.Fatal("incorrect previous page")
	}
	if len(history(e, a.uid)) != 0 || len(history(e, b.uid)) != 0 {
		t.Fatal("third account saw private history")
	}
	for _, u := range f.me(t, e).Users {
		if u.Last != nil || u.Unread != 0 {
			t.Fatal("third account saw private summary")
		}
	}
	f.request(t, e, "POST", "/api/read", obj{"peer": b.uid, "id": sent[30].ID}, 404)
	unread := func(who actor, want int) {
		t.Helper()
		m := f.me(t, who).Users[0]
		if m.Unread != want || m.Last == nil || m.Last.ID != sent[54].ID {
			t.Fatalf("bad summary %+v, want %d", m, want)
		}
	}
	unread(b, 55)
	unread(a, 0)
	for _, pos := range []int{30, 10} {
		f.request(t, b, "POST", "/api/read", obj{"peer": a.uid, "id": sent[pos].ID}, 200)
		unread(b, 24)
	}
	f.request(t, b, "POST", "/api/read", obj{"peer": a.uid, "id": sent[54].ID}, 200)
	unread(b, 0)
}

func (f *fixture) connect(t *testing.T, who actor) *websocket.Conn {
	t.Helper()
	headers := http.Header{"Origin": {f.URL}}
	if who.cookie != nil {
		headers.Add("Cookie", who.cookie.Name+"="+who.cookie.Value)
	}
	// An HTTP upgrade can complete before the server registers this tab.
	// A duplicate tab has no presence event to synchronize with. Track actual
	// sockets so an existing tab cannot satisfy this connection's readiness.
	h := &f.app.hub
	h.mu.Lock()
	before := maps.Clone(h.clients[who.uid])
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.URL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: headers})
	check(t, err)
	t.Cleanup(func() { c.CloseNow() })
	for {
		h.mu.Lock()
		for tab := range h.clients[who.uid] {
			if _, existed := before[tab]; !existed {
				h.mu.Unlock()
				return c
			}
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			t.Fatal("WebSocket upgraded but did not register with the hub")
		case <-time.After(time.Millisecond):
		}
	}
}

type event struct {
	Type    string
	User    user
	Message message
	From    string
	Data    map[string]any
	ID      string
	Peer    string
}

func receive(t *testing.T, c *websocket.Conn, kind string) event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var e event
	check(t, wsjson.Read(ctx, c, &e))
	if e.Type != kind {
		t.Fatalf("got %s event, want %s", e.Type, kind)
	}
	return e
}

func TestSocketPresencePrivateSignalingAndLogout(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	for _, test := range []struct {
		cookie, origin string
		status         int
	}{
		{"", f.URL, 401},
		{a.cookie.Name + "=" + a.cookie.Value, "https://attacker.invalid", 403},
	} {
		h := http.Header{"Cookie": {test.cookie}, "Origin": {test.origin}}
		c, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(f.URL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: h})
		if err == nil {
			c.CloseNow()
			t.Fatal("unauthorized WebSocket accepted")
		}
		if resp == nil || resp.StatusCode != test.status {
			t.Fatalf("unexpected WebSocket response %v", resp)
		}
	}
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	if ev := receive(t, ca, "presence"); ev.User.ID != b.uid || !ev.User.Online {
		t.Fatal("missing Bob presence")
	}
	cb2 := f.connect(t, b)
	ce := f.connect(t, e)
	for _, c := range []*websocket.Conn{ca, cb, cb2} {
		if ev := receive(t, c, "presence"); ev.User.ID != e.uid || !ev.User.Online {
			t.Fatal("missing Eve presence")
		}
	}
	signal := obj{"type": "signal", "to": b.uid, "from": e.uid, "data": obj{"box": "h1." + strings.Repeat("x", 20000), "extra": "dropped"}}
	check(t, wsjson.Write(t.Context(), ca, signal))
	for _, c := range []*websocket.Conn{cb, cb2} {
		if ev := receive(t, c, "signal"); ev.From != a.uid || ev.Data["box"] != "h1."+strings.Repeat("x", 20000) || len(ev.Data) != 1 {
			t.Fatal("bad signal sender or payload")
		}
	}
	m := as[message](t, f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("private")}, 200))
	for _, c := range []*websocket.Conn{ca, cb, cb2} {
		if ev := receive(t, c, "message"); ev.Message != m {
			t.Fatal("socket message mismatch")
		}
	}
	f.request(t, b, "POST", "/api/read", obj{"peer": a.uid, "id": m.ID}, 200)
	for _, c := range []*websocket.Conn{cb, cb2} {
		if ev := receive(t, c, "read"); ev.Peer != a.uid || ev.ID != m.ID {
			t.Fatal("missing read sync")
		}
	}
	check(t, cb2.CloseNow())
	f.request(t, b, "POST", "/api/logout", obj{}, 200)
	for _, c := range []*websocket.Conn{ca, ce} {
		if ev := receive(t, c, "presence"); ev.User.ID != b.uid || ev.User.Online {
			t.Fatal("logout presence mismatch")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, _, err := cb.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("logout did not close WebSocket")
	}
}

func TestConfigurationAndTURN(t *testing.T) {
	relayEnvironment(t)
	for _, key := range []string{"ADDR", "DATA", "ORIGIN", "TURN_URLS", "TURN_SECRET_FILE", "TURN_SECRET", "SECONDARY_TURN_URLS", "SECONDARY_TURN_SECRET", "SECONDARY_TURN_SECRET_FILE", "RELAYS_FILE", "REGION", "RELAY_ONLY", "STORAGE_GIB", "MIN_FREE_GIB"} {
		t.Setenv("HARMONY_"+key, "")
	}
	cfg, err := readConfig()
	check(t, err)
	if cfg.addr != "127.0.0.1:9394" || cfg.origin != "http://127.0.0.1:9394" || cfg.secure || cfg.minFree != 2<<30 {
		t.Fatal("bad local defaults")
	}
	t.Setenv("HARMONY_MIN_FREE_GIB", "-1")
	if _, err := readConfig(); err == nil {
		t.Fatal("accepted a negative disk floor")
	}
	t.Setenv("HARMONY_MIN_FREE_GIB", "5")
	t.Setenv("HARMONY_ADDR", "0.0.0.0:9394")
	if _, err = readConfig(); err == nil {
		t.Fatal("accepted open bind without TLS origin")
	}
	t.Setenv("HARMONY_ORIGIN", "https://192.0.2.1:9443")
	t.Setenv("HARMONY_RELAY_ONLY", "1")
	if _, err = readConfig(); err == nil {
		t.Fatal("accepted relay-only without TURN")
	}
	t.Setenv("HARMONY_TURN_URLS", "turn:192.0.2.1:3478?transport=udp, turns:192.0.2.1:5349?transport=tcp")
	if _, err = readConfig(); err == nil {
		t.Fatal("accepted TURN without a secret")
	}
	path := filepath.Join(t.TempDir(), "turn-secret")
	t.Setenv("HARMONY_TURN_SECRET_FILE", path)
	check(t, os.WriteFile(path, []byte("  \n"), 0600))
	if _, err = readConfig(); err == nil {
		t.Fatal("accepted empty secret file")
	}
	const secret = "a-test-secret-never-expose"
	check(t, os.WriteFile(path, []byte(secret+"\r\n"), 0600))
	t.Setenv("HARMONY_STORAGE_GIB", "21")
	t.Setenv("HARMONY_SECONDARY_TURN_URLS", "turn:192.0.2.2:3478?transport=udp")
	if _, err = readConfig(); err == nil {
		t.Fatal("accepted secondary relay without its own secret")
	}
	t.Setenv("HARMONY_SECONDARY_TURN_SECRET_FILE", path)
	cfg, err = readConfig()
	check(t, err)
	if cfg.secondarySecret != secret {
		t.Fatal("failed to read secondary secret file")
	}
	t.Setenv("HARMONY_SECONDARY_TURN_SECRET_FILE", "")
	t.Setenv("HARMONY_SECONDARY_TURN_SECRET", "separate-key")
	cfg, err = readConfig()
	check(t, err)
	if !cfg.secure || !cfg.relayOnly || cfg.storageLimit != 21<<30 || cfg.minFree != 5<<30 {
		t.Fatal("bad proxy configuration")
	}
	s := &server{configuration: cfg}
	rec := httptest.NewRecorder()
	s.setCookie(rec, token())
	cookie := rec.Result().Cookies()[0]
	if !cookie.Secure || cookie.Name != "__Host-harmony" {
		t.Fatal("insecure public cookie")
	}
	uid := id()
	ice := iceServers(uid, s.turnURLs, s.turnSecret)
	if len(ice) != 1 || len(ice[0].URLs) != 2 {
		t.Fatal("missing ICE configuration")
	}
	timestamp, who, ok := strings.Cut(ice[0].Username, ":")
	expiry, err := strconv.ParseInt(timestamp, 10, 64)
	check(t, err)
	if !ok || who != uid || time.Until(time.Unix(expiry, 0)) < 11*time.Hour || time.Until(time.Unix(expiry, 0)) > 12*time.Hour {
		t.Fatal("incorrect TURN lifetime")
	}
	mac := hmac.New(sha1.New, []byte(secret))
	mac.Write([]byte(ice[0].Username))
	if ice[0].Credential != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("bad TURN credential")
	}
	raw, _ := json.Marshal(ice)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("disclosed TURN secret")
	}
	secondary := iceServers(uid, s.secondaryURLs, s.secondarySecret)
	if len(secondary) != 1 || len(secondary[0].URLs) != 1 || secondary[0].URLs[0] != "turn:192.0.2.2:3478?transport=udp" || secondary[0].Credential == ice[0].Credential {
		t.Fatal("bad secondary relay configuration")
	}
}
