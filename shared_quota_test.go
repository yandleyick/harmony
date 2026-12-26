package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
)

func meterData(used int64) obj {
	now := time.Now().Unix()
	return obj{"used": used, "limit": int64(280 << 30), "reserve": int64(4 << 30), "checkedAt": now, "resetAt": now + 86400, "blocked": false}
}
func writeMeter(t *testing.T, path string, data obj) {
	t.Helper()
	raw, err := json.Marshal(data)
	check(t, err)
	check(t, os.WriteFile(path+".tmp", raw, 0644))
	check(t, os.Rename(path+".tmp", path))
}

func TestSharedMeterValidation(t *testing.T) {
	relayEnvironment(t)
	path := filepath.Join(t.TempDir(), "status.json")
	t.Setenv("HARMONY_SHARED_QUOTA_FILE", path)
	t.Setenv("HARMONY_TURN_URLS", "turn:192.0.2.1:3478")
	t.Setenv("HARMONY_TURN_SECRET", token())
	if _, err := readConfig(); err == nil {
		t.Fatal("configured meter permitted a direct fallback")
	}
	t.Setenv("HARMONY_RELAY_ONLY", "1")
	cfg, err := readConfig()
	check(t, err)
	f := startFixture(t, cfg)
	if got := f.app.shared(); !got.Blocked || got.Available {
		t.Fatal("absent meter did not pause traffic")
	}
	a, b, _ := f.friends(t)
	if got := f.me(t, b); !got.RelayOnly || len(got.Relays) != 0 || len(got.ICEServers) != 0 {
		t.Fatal("missing meter granted credentials")
	}
	f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 50}, 423)
	for key, value := range (obj{"used": -1, "limit": 0, "reserve": 1, "checkedAt": time.Now().Unix() - 46, "resetAt": time.Now().Unix() - 1, "blocked": nil, "extra": true}) {
		data := meterData(0)
		data[key] = value
		writeMeter(t, path, data)
		if q := readSharedReport(path); q.Available || !q.Blocked {
			t.Errorf("invalid %s enabled transfers", key)
		}
	}
	data := meterData(0)
	data["checkedAt"] = time.Now().Unix() + 60
	writeMeter(t, path, data)
	if readSharedReport(path).Available {
		t.Fatal("future reading accepted")
	}
	data = meterData(0)
	data["blocked"] = true
	writeMeter(t, path, data)
	if !readSharedReport(path).Blocked {
		t.Fatal("host pause ignored")
	}
	for _, n := range []int64{252<<30 - 1, 252 << 30, 276 << 30, 280 << 30} {
		writeMeter(t, path, meterData(n))
		if got := readSharedReport(path); !got.Available || got.Blocked != (n >= 252<<30) {
			t.Fatalf("unexpected decision at %d", n)
		}
	}
}

func TestSharedPausePreservesMessagesAndThumbnails(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.primaryRelayName = "West Coast"
	cfg.secondaryURLs = []string{"turn:192.0.2.2:3478"}
	cfg.secondarySecret = token()
	cfg.sharedQuotaFile = filepath.Join(t.TempDir(), "status.json")
	writeMeter(t, cfg.sharedQuotaFile, meterData(0))
	f := startFixture(t, cfg)
	a, b, c := f.friends(t)
	g := f.chatGroup(t, a, b, c)
	data := sealedCloudBytes(100)
	avatar := f.profileUpload(t, a, "avatar", data)
	p := f.writeProfile(t, a, editProfile("", avatar, "", a, b))
	m := f.publishDM(t, a, b, f.stageChat(t, a, b.uid, data, len(data)))
	pending := f.stageChat(t, a, b.uid, data, 12)
	sockets := f.groupSockets(t, a, b, c)
	controlRoom(t, sockets[0], g.ID, "", "join")
	room := readRoomBroadcast(t, sockets, g.ID, "join")
	transition := func(used int64) {
		t.Helper()
		writeMeter(t, cfg.sharedQuotaFile, meterData(used))
		f.app.refreshShared()
		for _, conn := range sockets {
			receive(t, conn, "relays")
		}
	}
	transition(252 << 30)
	res := f.request(t, b, "GET", "/api/me", nil, 200)
	me := as[profile](t, res)
	if !me.RelayOnly || len(me.ICEServers) != 0 || len(me.SecondaryIceServers) != 0 || len(me.Relays) != 0 ||
		as[obj](t, res)["transferPause"] != monthlyPause || bytes.Contains(res.body, []byte("checkedAt")) {
		t.Fatal("quota pause leaked credentials or counters")
	}
	for _, url := range []string{"/api/setup", "/api/storage"} {
		if view := as[obj](t, f.request(t, b, "GET", url, nil, 200)); view["shared"] != nil || view["transferPause"] != nil {
			t.Fatal("unexpected quota disclosure")
		}
	}
	owner := as[struct {
		Shared       sharedReport
		MaxPlaintext int64
	}](t, f.request(t, a, "GET", "/api/storage", nil, 200))
	if !owner.Shared.Blocked || !owner.Shared.Available || owner.Shared.Used != 252<<30 || owner.Shared.Reserve != 4<<30 || owner.MaxPlaintext != 0 {
		t.Fatal("owner did not receive the shared budget")
	}
	controlRoom(t, sockets[1], g.ID, room.Call, "join")
	if state := readRoom(t, sockets[1], g.ID, "error"); state.Error != monthlyPause {
		t.Fatal("new participant not paused")
	}
	check(t, wsjson.Write(t.Context(), sockets[0], obj{"type": "signal", "to": b.uid, "data": obj{"box": envelope("active call")}}))
	receive(t, sockets[1], "signal")
	controlRoom(t, sockets[0], g.ID, room.Call, "leave")
	readRoomBroadcast(t, sockets, g.ID, "leave")
	controlRoom(t, sockets[1], g.ID, "", "join")
	readRoom(t, sockets[1], g.ID, "error")
	for _, fid := range []string{avatar, m.File.ID} {
		f.request(t, b, "GET", "/api/files/"+fid, nil, 423, "Range", "bytes=0-1")
	}
	f.request(t, b, "POST", "/api/uploads", obj{"profile": "banner", "size": 20}, 423)
	f.request(t, a, "PATCH", "/api/uploads/"+pending, data[12:], 423, "Upload-Offset", "12")
	if got := as[offsetResponse](t, f.request(t, a, "GET", "/api/uploads/"+pending, nil, 200)); got.Offset != 12 {
		t.Fatal("pause advanced the resume cursor")
	}
	f.request(t, a, "DELETE", "/api/uploads/"+pending, nil, 200)
	if view := f.readProfile(t, b, a); view.Box != p.Box || view.Wrap == "" {
		t.Fatal("thumbnail metadata unavailable")
	}
	f.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200)
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("text remains available")}, 200)
	for _, conn := range sockets[:2] {
		receive(t, conn, "message")
	}
	f.request(t, b, "GET", "/api/messages?peer="+a.uid, nil, 200)
	f.request(t, a, "DELETE", "/api/messages/"+m.ID+"?peer="+b.uid, nil, 200)
	for _, conn := range sockets[:2] {
		receive(t, conn, "deleted")
	}
	transition(0)
	if got := f.me(t, b); !got.RelayOnly || len(got.Relays) != 2 || got.Relays[0].Name != "West Coast" {
		t.Fatal("credentials not restored")
	}
	f.request(t, b, "GET", "/api/files/"+avatar, nil, 200)
	f.request(t, b, "GET", "/api/files/"+m.File.ID, nil, 404)
	controlRoom(t, sockets[0], g.ID, "", "join")
	readRoomBroadcast(t, sockets, g.ID, "join")
}

type meterTripWriter struct {
	*httptest.ResponseRecorder
	trip func()
}

func (w meterTripWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	w.trip()
	return n, err
}

func TestSharedPauseStopsActiveDownloads(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.sharedQuotaFile = filepath.Join(t.TempDir(), "meter.json")
	writeMeter(t, cfg.sharedQuotaFile, meterData(0))
	f := startFixture(t, cfg)
	a, b, _ := f.friends(t)
	data := sealedCloudBytes(128 << 10)
	fid := f.stageChat(t, a, b.uid, data, len(data))
	f.publishDM(t, a, b, fid)
	req := httptest.NewRequest("GET", f.URL+"/api/files/"+fid, nil)
	req.AddCookie(b.cookie)
	rec := httptest.NewRecorder()
	w := meterTripWriter{rec, func() {
		writeMeter(t, cfg.sharedQuotaFile, meterData(276<<30))
		f.app.refreshShared()
	}}
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Error("active download did not abort")
			}
		}()
		f.app.handler().ServeHTTP(w, req)
	}()
	if rec.Body.Len() == 0 || rec.Body.Len() >= len(data) {
		t.Fatal("quota did not stop the open transfer")
	}
}

func TestSharedPauseDuringRequestBody(t *testing.T) {
	cfg := primaryTestConfig()
	cfg.sharedQuotaFile = filepath.Join(t.TempDir(), "meter.json")
	writeMeter(t, cfg.sharedQuotaFile, meterData(0))
	f := startFixture(t, cfg)
	a, b, _ := f.friends(t)
	data := sealedCloudBytes(80)
	fid := f.stageChat(t, a, b.uid, data, 12)
	create, err := json.Marshal(obj{"peer": b.uid, "size": 50})
	check(t, err)
	for _, tc := range []struct {
		method, path, contentType string
		payload                   []byte
	}{
		{"POST", "/api/uploads", "application/json", create},
		{"PATCH", "/api/uploads/" + fid, binaryType, data[12:]},
	} {
		writeMeter(t, cfg.sharedQuotaFile, meterData(0))
		f.app.refreshShared()
		reader := &delayedBody{Reader: bytes.NewReader(tc.payload), beforeRead: func() {
			writeMeter(t, cfg.sharedQuotaFile, meterData(252<<30))
			f.app.refreshShared()
		}}
		r := httptest.NewRequest(tc.method, f.URL+tc.path, reader)
		r.ContentLength = int64(len(tc.payload))
		r.Header.Set("Content-Type", tc.contentType)
		r.Header.Set("Origin", f.URL)
		r.Header.Set("Upload-Offset", "12")
		r.AddCookie(a.cookie)
		rec := httptest.NewRecorder()
		f.app.handler().ServeHTTP(rec, r)
		if reader.beforeRead != nil || rec.Code != http.StatusLocked || !bytes.Contains(rec.Body.Bytes(), []byte(monthlyPause)) {
			t.Fatalf("missed monthly pause during %s body (%d)", tc.method, rec.Code)
		}
		if cursor := as[offsetResponse](t, f.request(t, a, "GET", "/api/uploads/"+fid, nil, 200)); cursor.Offset != 12 {
			t.Fatal("pause changed a resume cursor")
		}
		f.expectUsed(t, a, 80)
		if info, err := os.Stat(f.app.filePath(fid)); err != nil || info.Size() != 12 {
			t.Fatal("interrupted chunk remained on disk")
		}
	}
}

func TestSharedPauseRetiresCanceledDriveStream(t *testing.T) {
	var pool driveStreams
	defer pool.close()
	store := &reviewStore{}
	ctx, cancel := context.WithCancel(t.Context())
	stream := &driveStream{uid: "reader", fid: "blob", ctx: ctx, cancel: cancel,
		body: reviewBody{bytes.NewReader([]byte{1, 2, 3}), store}, end: 3}
	if got, err := pool.take("reader", "blob", 0, 1); err != nil || got != nil {
		t.Fatal("unexpected initial stream")
	}
	pool.release(stream, true)
	cancel() // The guard closes the previous interval before a quick reset.
	got, err := pool.take("reader", "blob", 0, 1)
	check(t, err)
	defer pool.release(got, false)
	if got != nil || store.closes.Load() != 1 {
		t.Fatal("a canceled upstream stream survived a quota pause")
	}
}

func TestSharedPauseStopsCloudTransferAndResumes(t *testing.T) {
	cfg, d := mockCloud(t.TempDir(), 1000)
	cfg.sharedQuotaFile = filepath.Join(t.TempDir(), "meter.json")
	cfg.relayOnly = true
	cfg.turnURLs = []string{"turn:192.0.2.1:3478"}
	cfg.turnSecret = token()
	writeMeter(t, cfg.sharedQuotaFile, meterData(0))
	f := startFixture(t, cfg)
	a, b, _ := f.friends(t)
	data := sealedCloudBytes(99)
	fid := f.stageChat(t, a, b.uid, data, len(data))
	f.publishDM(t, a, b, fid)
	reviewWait(t, "cloud upload", func() bool { return len(d.started) > 0 })
	writeMeter(t, cfg.sharedQuotaFile, meterData(252<<30))
	f.app.refreshShared()
	reviewWait(t, "cloud pause", func() bool { return reviewPaused(f.app) })
	if report := f.cloudStorage(t, a); report.Drive.Staged != 99 || report.Drive.Verified != 0 {
		t.Fatal("interrupted transfer lost its local copy")
	}
	close(d.release)
	writeMeter(t, cfg.sharedQuotaFile, meterData(0))
	f.app.refreshShared()
	f.settledCloud(t, a, 99, 0, 0)
	d.check(t, map[string][]byte{fid: data}, nil, 1, 0)
	f.cloudDownload(t, b, fid, data)
}
