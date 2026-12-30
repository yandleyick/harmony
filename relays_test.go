package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
)

func exampleRelay() relay {
	return relay{
		Name:   "West Coast",
		URLs:   []string{"turn:192.0.2.3:3478?transport=udp", "turn:192.0.2.3:3478?transport=tcp"},
		Secret: token(),
	}
}

func primaryTestConfig() configuration {
	return configuration{turnURLs: []string{"turn:192.0.2.1:3478"}, turnSecret: token(), relayOnly: true, region: "Primary"}
}

func relayEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{"ADDR", "DATA", "ORIGIN", "ALLOW_LOOPBACK_ORIGIN", "REGION", "TURN_URLS", "TURN_SECRET", "TURN_SECRET_FILE",
		"SECONDARY_TURN_URLS", "SECONDARY_TURN_SECRET", "SECONDARY_TURN_SECRET_FILE", "PRIMARY_RELAY_NAME", "RELAYS_FILE", "RELAY_ONLY",
		"STORAGE_GIB", "MIN_FREE_GIB", "DRIVE_CREDENTIALS", "BACKUP_DIR", "SHARED_QUOTA_FILE"} {
		t.Setenv("HARMONY_"+key, "")
	}
	t.Setenv("HARMONY_DATA", t.TempDir())
}

func TestPrimaryRelayConfiguration(t *testing.T) {
	relayEnvironment(t)
	t.Setenv("HARMONY_PRIMARY_RELAY_NAME", "West Coast")
	for _, urls := range []string{"", "stun:stun.invalid", "turn:relay.invalid:0"} {
		t.Setenv("HARMONY_TURN_URLS", urls)
		t.Setenv("HARMONY_TURN_SECRET", token())
		if _, err := readConfig(); err == nil {
			t.Fatal("name created an unavailable primary relay")
		}
	}
	t.Setenv("HARMONY_TURN_URLS", "turn:192.0.2.1:3478")
	t.Setenv("HARMONY_RELAY_ONLY", "1")
	t.Setenv("HARMONY_REGION", "West Coast")
	for _, name := range []string{"Direct", "LOCAL", "secondary", "<label>", "two  spaces", strings.Repeat("x", 49)} {
		t.Setenv("HARMONY_PRIMARY_RELAY_NAME", name)
		if _, err := readConfig(); err == nil {
			t.Fatalf("invalid primary name %q", name)
		}
	}
	t.Setenv("HARMONY_PRIMARY_RELAY_NAME", "")
	cfg, err := readConfig()
	check(t, err)
	if name, ok := cfg.callRegion(""); !ok || name != "Primary" {
		t.Fatal("default primary changed")
	}
	t.Setenv("HARMONY_PRIMARY_RELAY_NAME", "West Coast")
	cfg, err = readConfig()
	check(t, err)
	f := startFixture(t, cfg)
	a, b, c := f.friends(t)
	me := f.me(t, a)
	if !me.RelayOnly || len(me.Relays) != 1 || me.Relays[0].Name != "West Coast" || len(me.ICEServers) != 1 ||
		len(me.Relays[0].ICEServers) != 1 || me.Relays[0].ICEServers[0].Credential != me.ICEServers[0].Credential ||
		me.ICEServers[0].URLs[0] != "turn:192.0.2.1:3478" || len(me.SecondaryIceServers) != 0 {
		t.Fatal("mislabelled or missing single-site credentials")
	}
	g := f.chatGroup(t, a, b, c)
	sockets := f.groupSockets(t, a, b, c)
	check(t, wsjson.Write(t.Context(), sockets[0], obj{"type": "group-call", "group": g.ID, "action": "join", "region": "Primary", "voicePolicy": 1}))
	if state := readRoomBroadcast(t, sockets, g.ID, "join"); state.Region != "West Coast" {
		t.Fatal("old client received stale primary label")
	}
	file := filepath.Join(t.TempDir(), "relays.json")
	raw, err := json.Marshal([]relay{exampleRelay()})
	check(t, err)
	check(t, os.WriteFile(file, raw, 0600))
	t.Setenv("HARMONY_RELAYS_FILE", file)
	t.Setenv("HARMONY_PRIMARY_RELAY_NAME", "west coast")
	if _, err = readConfig(); err == nil {
		t.Fatal("duplicate primary/secondary relay name allowed")
	}
}

func TestNamedPrimaryFallback(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.primaryRelayName = "East Coast"
	r := exampleRelay()
	r.HealthSocket = "/run/relay.sock"
	r.online = new(atomic.Bool)
	cfg.extraRelays = []relay{r}
	for _, request := range []string{"", "Primary", "East Coast", r.Name} {
		if got, ok := cfg.callRegion(request); !ok || got != "East Coast" {
			t.Errorf("request %q resolved to %q", request, got)
		}
	}
	r.online.Store(true)
	if got, ok := cfg.callRegion(r.Name); !ok || got != r.Name {
		t.Fatal("active secondary unavailable")
	}
	for _, request := range []string{"Direct", "Local", "Unknown", "Secondary"} {
		if _, ok := cfg.callRegion(request); ok {
			t.Fatalf("selected unavailable route %q", request)
		}
	}
	cfg.turnURLs = nil
	for _, request := range []string{"", "Primary", "East Coast", "Direct"} {
		if _, ok := cfg.callRegion(request); ok {
			t.Fatalf("missing primary rerouted %q", request)
		}
	}
	r.online.Store(false)
	if _, ok := cfg.callRegion("Primary"); ok {
		t.Fatal("unavailable relays downgraded the call")
	}
}

func TestRelayFile(t *testing.T) {
	t.Setenv("HARMONY_RELAYS_FILE", "")
	t.Setenv("HARMONY_TURN_URLS", "turn:192.0.2.1:3478")
	t.Setenv("HARMONY_SECONDARY_TURN_URLS", "")
	if got, err := readExtraRelays(); err != nil || len(got) != 0 {
		t.Fatal("extras enabled without configuration")
	}
	filename := filepath.Join(t.TempDir(), "relays.json")
	t.Setenv("HARMONY_RELAYS_FILE", filename)
	if _, err := readExtraRelays(); err == nil {
		t.Fatal("missing relay file")
	}
	r := exampleRelay()
	r.HealthSocket = "/run/harmony-drive/slc.sock"
	write := func(data any) {
		raw, err := json.Marshal(data)
		check(t, err)
		check(t, os.WriteFile(filename, raw, 0600))
	}
	write([]relay{r})
	parsed, err := readExtraRelays()
	check(t, err)
	if len(parsed) != 1 || parsed[0].Name != r.Name || parsed[0].Secret != r.Secret || parsed[0].HealthSocket != r.HealthSocket || parsed[0].online.Load() {
		t.Fatal("probe should start unavailable")
	}
	if runtime.GOOS != "windows" {
		check(t, os.Chmod(filename, 0644))
		if _, err = readExtraRelays(); err == nil {
			t.Fatal("public relay credential file")
		}
		check(t, os.Chmod(filename, 0600))
	}
	for _, invalid := range []any{
		nil, []relay{r, r}, []obj{{"name": "Wrong", "urls": r.URLs, "secret": r.Secret, "password": "unknown"}},
		[]relay{{Name: "primary", URLs: r.URLs, Secret: r.Secret}},
		[]relay{{Name: "Direct", URLs: r.URLs, Secret: r.Secret}},
		[]relay{{Name: "<City>", URLs: r.URLs, Secret: r.Secret}},
		[]relay{{Name: r.Name, URLs: r.URLs}}, []relay{{Name: r.Name, URLs: r.URLs, Secret: r.Secret, HealthSocket: "relative.sock"}},
		[]relay{{Name: r.Name, URLs: []string{"stun:relay.invalid"}, Secret: r.Secret}},
		[]relay{{Name: r.Name, URLs: []string{"turn:192.0.2.1:3478"}, Secret: r.Secret}},
	} {
		write(invalid)
		if _, err := readExtraRelays(); err == nil || strings.Contains(err.Error(), r.Secret) {
			t.Fatal("invalid relay accepted or secret exposed")
		}
	}
	var all []relay
	for i := range 11 {
		num := strconv.Itoa(i)
		all = append(all, relay{Name: "City " + num, URLs: []string{"turn:relay-" + num + ".invalid:3478"}, Secret: token()})
	}
	write(all[:10])
	got, err := readExtraRelays()
	check(t, err)
	if len(got) != 10 {
		t.Fatal("ten additional relays should be supported")
	}
	write(all)
	if _, err := readExtraRelays(); err == nil {
		t.Fatal("more than ten additional relays accepted")
	}
}

func TestTURNValidationAndDefaults(t *testing.T) {
	for _, good := range []string{"turns:relay.invalid:5349?transport=tcp", "turn:[2001:db8::1]:3478", "turn:192.0.2.3?transport=udp"} {
		if !validTURN(good) {
			t.Errorf("rejected %s", good)
		}
	}
	for _, bad := range []string{"", "stun:a.invalid", "turn:", "turn://host", "turn:relay.invalid/abc", "turn:user:pass@relay.invalid", "turn:relay.invalid?token=x",
		"turn:relay.invalid:0", "turn:relay.invalid:65536", "turn:relay.invalid:", "turn:[bad]", "turn:bad name", "turn:relay.invalid?transport=tcp&token=abc"} {
		if validTURN(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	cfg := configuration{}
	for _, name := range []string{"", "Direct", "Primary"} {
		if got, ok := cfg.callRegion(name); !ok || got != "Direct" {
			t.Fatal("direct default")
		}
	}
	cfg.relayOnly = true
	if _, ok := cfg.callRegion("Direct"); ok {
		t.Fatal("relay-only server permitted direct fallback")
	}
	cfg.turnURLs = []string{"stun:stun.invalid"}
	cfg.turnSecret = token()
	if len(cfg.enabledRelays()) != 0 {
		t.Fatal("STUN mistaken for relay")
	}
}

func TestRelayCredentialIsolation(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.secondaryURLs = []string{"turn:192.0.2.2:3478"}
	cfg.secondarySecret = token()
	cfg.extraRelays = []relay{exampleRelay()}
	f := startFixture(t, cfg)
	f.app.startRelayChecks()
	a, b, _ := f.friends(t)
	for _, person := range []actor{a, b} {
		res := f.request(t, person, "GET", "/api/me", nil, 200)
		me := as[profile](t, res)
		if len(me.Relays) != 3 || me.Relays[0].Name != "Primary" || me.Relays[1].Name != "Secondary" || me.Relays[2].Name != "West Coast" {
			t.Fatal("missing or misordered relays")
		}
		for i, secret := range []string{cfg.turnSecret, cfg.secondarySecret, cfg.extraRelays[0].Secret} {
			if bytes.Contains(res.body, []byte(secret)) {
				t.Fatal("relay secret disclosed")
			}
			if len(me.Relays[i].ICEServers) != 1 {
				t.Fatal("missing relay credentials")
			}
			ice := me.Relays[i].ICEServers[0]
			ttl, uid, ok := strings.Cut(ice.Username, ":")
			end, err := strconv.ParseInt(ttl, 10, 64)
			check(t, err)
			remaining := time.Until(time.Unix(end, 0))
			m := hmac.New(sha1.New, []byte(secret))
			m.Write([]byte(ice.Username))
			if !ok || uid != person.uid || remaining < 11*time.Hour || remaining > 12*time.Hour || ice.Credential != base64.StdEncoding.EncodeToString(m.Sum(nil)) {
				t.Fatal("wrong per-user TURN credential")
			}
		}
		if me.Relays[0].ICEServers[0].Credential != me.ICEServers[0].Credential || me.Relays[1].ICEServers[0].Credential != me.SecondaryIceServers[0].Credential {
			t.Fatal("legacy credential mismatch")
		}
	}
}

func TestRelayHealthFallbackAndRecovery(t *testing.T) {
	// Keep the socket path below the platform sockaddr_un limit.
	dir, err := os.MkdirTemp("", "hr-")
	check(t, err)
	t.Cleanup(func() { _ = os.Remove(dir) })
	socket := filepath.Join(dir, "s.sock")
	if len(socket) > 103 {
		t.Skip("system temp directory exceeds the Unix socket length limit")
	}
	cfg := primaryTestConfig()
	extra := exampleRelay()
	extra.HealthSocket = socket
	cfg.extraRelays = []relay{extra}
	f := startFixture(t, cfg)
	f.app.startRelayChecks()
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	sockets := f.groupSockets(t, a, b, e)
	assertRelays := func(n int) {
		t.Helper()
		r := f.request(t, a, "GET", "/api/me", nil, 200)
		m := as[profile](t, r)
		if len(m.Relays) != n || m.Relays[0].Name != "Primary" || bytes.Contains(r.body, []byte("s.sock")) ||
			(n == 1 && (bytes.Contains(r.body, []byte(extra.Name)) || bytes.Contains(r.body, []byte(extra.URLs[0])))) {
			t.Fatal("incorrect advertised health or socket path disclosed")
		}
	}
	assertRelays(1)
	l, err := net.Listen("unix", socket)
	check(t, err)
	var status atomic.Int32
	probe := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/healthz" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("invalid health request")
		}
		if status.Load() == 302 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(int(status.Load()))
	})}
	t.Cleanup(func() { probe.Close(); l.Close(); _ = os.Remove(socket) })
	go probe.Serve(l)
	probeStatus := func(code int, changed bool) {
		t.Helper()
		status.Store(int32(code))
		f.app.checkRelays()
		if changed {
			for _, socket := range sockets {
				receive(t, socket, "relays")
			}
		}
	}
	probeStatus(302, false)
	assertRelays(1)
	probeStatus(200, true)
	assertRelays(2)
	probeStatus(200, false)
	start := func(name string) {
		t.Helper()
		check(t, wsjson.Write(t.Context(), sockets[0], obj{"type": "group-call", "group": g.ID, "action": "join", "region": name, "voicePolicy": 1}))
	}
	start("Unknown")
	readRoom(t, sockets[0], g.ID, "error")
	start(extra.Name)
	room := readRoomBroadcast(t, sockets, g.ID, "join")
	if room.Region != extra.Name {
		t.Fatal("healthy relay not selected")
	}
	controlRoom(t, sockets[1], g.ID, room.Call, "join")
	readRoomBroadcast(t, sockets, g.ID, "join")
	probeStatus(503, true)
	assertRelays(1)
	controlRoom(t, sockets[1], g.ID, room.Call, "share")
	if got := readRoomBroadcast(t, sockets, g.ID, "share"); got.Region != extra.Name || got.Call != room.Call || len(got.Participants) != 2 {
		t.Fatal("health failure interrupted the established call")
	}
	for _, socket := range sockets[:2] {
		controlRoom(t, socket, g.ID, room.Call, "leave")
		readRoomBroadcast(t, sockets, g.ID, "leave")
	}
	start(extra.Name)
	fallback := readRoomBroadcast(t, sockets, g.ID, "join")
	if fallback.Region != "Primary" {
		t.Fatal("stale choice did not fall back to Primary")
	}
	probeStatus(200, true)
	assertRelays(2)
	controlRoom(t, sockets[0], g.ID, fallback.Call, "state")
	if got := readRoom(t, sockets[0], g.ID, "state"); got.Region != "Primary" || got.Call != fallback.Call {
		t.Fatal("recovery rerouted active call")
	}
}
