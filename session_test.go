package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// Pause at the first body read, after the router has authenticated the
// request. A second HTTP request completes logout before the body arrives.
// This reproduces the ordering deterministically without sleeps.
type delayedBody struct {
	io.Reader
	beforeRead func()
}

func (b *delayedBody) Read(buf []byte) (int, error) {
	if fn := b.beforeRead; fn != nil {
		b.beforeRead = nil
		fn()
	}
	return b.Reader.Read(buf)
}

func TestLogoutDuringRequestBody(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	g := f.chatGroup(t, a, b, e)
	m := as[message](t, f.request(t, b, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("unread")}, 200))
	upload := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 64}, 200))
	avatar := f.profileUpload(t, a, "avatar", make([]byte, 32))
	p := f.writeProfile(t, a, editProfile("", avatar, "", a))
	handler := f.app.handler()

	for _, tc := range []struct {
		name, method, path string
		body               any
	}{
		{"direct message", "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("late")}},
		{"group message", "POST", "/api/messages", obj{"peer": g.ID, "text": testGroupEnvelope(g.Members, "late")}},
		{"read cursor", "POST", "/api/read", obj{"peer": b.uid, "id": m.ID}},
		{"new group", "POST", "/api/groups", obj{"members": []string{e.uid, d.uid}}},
		{"invite batch", "POST", "/api/invites", obj{"count": 3}},
		{"direct upload", "POST", "/api/uploads", obj{"peer": b.uid, "size": 128}},
		{"group upload", "POST", "/api/uploads", obj{"peer": g.ID, "size": 128}},
		{"profile upload", "POST", "/api/uploads", obj{"profile": "avatar", "size": 128}},
		{"upload bytes", "PATCH", "/api/uploads/" + upload.ID, make([]byte, 64)},
		{"profile edit", "PUT", "/api/profile", editProfile(p.Revision, "", "")},
		{"profile key", "PATCH", "/api/profile", obj{"revision": p.Revision, "keys": obj{b.uid: envelope(b.uid)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Leave the original session active. Logging out this tab must
			// invalidate its in-flight work even while the account is active.
			tab := actor{cookie: f.request(t, actor{}, "POST", "/api/login", signup("Alice", ""), 200).cookie}
			raw, binary := tc.body.([]byte)
			if !binary {
				var err error
				raw, err = json.Marshal(tc.body)
				check(t, err)
			}
			body := &delayedBody{Reader: bytes.NewReader(raw), beforeRead: func() {
				f.request(t, tab, "POST", "/api/logout", obj{}, 200)
			}}
			r := httptest.NewRequest(tc.method, f.URL+tc.path, body)
			r.ContentLength = int64(len(raw))
			r.AddCookie(tab.cookie)
			r.Header.Set("Origin", f.URL)
			r.Header.Set("Content-Type", "application/json")
			if binary {
				r.Header.Set("Upload-Offset", "0")
				r.Header.Set("Content-Type", binaryType)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if body.beforeRead != nil || w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 after reading the body, got %d: %s", w.Code, w.Body)
			}
		})
	}

	if peer := f.me(t, a).Users[0]; peer.ID != b.uid || peer.Unread != 1 || peer.Last == nil || peer.Last.ID != m.ID {
		t.Fatal("stale request changed direct messages or read state")
	}
	if chats := f.chats(t, a); len(chats) != 1 || chats[0].Last != nil || chats[0].UploadBy != "" {
		t.Fatal("stale request changed group membership, messages or upload lease")
	}
	if got := f.readProfile(t, b, a); got.Revision != p.Revision || got.Wrap != "" {
		t.Fatal("stale request changed profile access")
	}
	f.expectUsed(t, a, 96)
	fi, err := os.Stat(f.app.filePath(upload.ID))
	check(t, err)
	if fi.Size() != 0 {
		t.Fatal("stale upload wrote bytes")
	}
	f.request(t, a, "PATCH", "/api/uploads/"+upload.ID, make([]byte, 64), 200, "Upload-Offset", "0")
}

func TestLogoutBeforeQueuedWrites(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	m := as[message](t, f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("original")}, 200))
	create := func(peer string) string {
		return as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": peer, "size": 32}, 200)).ID
	}
	direct, grouped := create(b.uid), create(g.ID)
	// These handlers can wait for event, file or database locks after
	// authentication. Exercise them with the identity captured at that point.
	r := httptest.NewRequest("GET", f.URL, nil)
	r.AddCookie(f.request(t, actor{}, "POST", "/api/login", signup("Alice", ""), 200).cookie)
	who, err := f.app.authenticate(r)
	check(t, err)
	expired := who
	expired.Expires = time.Now().Unix() - 1
	if err := f.app.invite(httptest.NewRecorder(), r, expired); err != unauthenticated {
		t.Fatalf("expired session retained invite access: %v", err)
	}
	check(t, f.app.logout(httptest.NewRecorder(), r, who))
	for _, tc := range []struct {
		name, id string
		handle   endpoint
	}{
		{"invitation", "", f.app.invite},
		{"direct cancel", direct, f.app.abortUpload},
		{"group cancel", grouped, f.app.abortUpload},
		{"message deletion", m.ID, f.app.deleteMessage},
		{"member removal", b.uid, f.app.revoke},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("DELETE", f.URL+"/?peer="+b.uid, nil)
			req.SetPathValue("id", tc.id)
			if err := tc.handle(httptest.NewRecorder(), req, who); err != unauthenticated {
				t.Fatalf("queued request survived logout: %v", err)
			}
		})
	}
	f.expectUsed(t, a, 64)
	if got := f.chat(t, a, g.ID); got.UploadBy != a.uid {
		t.Fatal("stale cancel released a group upload")
	}
	for _, fid := range []string{direct, grouped} {
		f.request(t, a, "GET", "/api/uploads/"+fid, nil, 200)
	}
	if last := f.me(t, b).Users[0].Last; last == nil || last.ID != m.ID {
		t.Fatal("stale deletion removed the original message")
	}
}
