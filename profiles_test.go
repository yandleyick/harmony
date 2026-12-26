package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	bolt "go.etcd.io/bbolt"
)

func (f *fixture) profileUpload(t *testing.T, who actor, slot string, data []byte) string {
	t.Helper()
	res := f.request(t, who, "POST", "/api/uploads", obj{"profile": slot, "size": len(data)}, 200)
	info := as[offsetResponse](t, res)
	for start := 0; start < len(data); start += int(plainChunk + 16) {
		end := min(start+int(plainChunk+16), len(data))
		result := f.request(t, who, "PATCH", "/api/uploads/"+info.ID, data[start:end], 200, "Upload-Offset", strconv.Itoa(start))
		if as[offsetResponse](t, result).Offset != int64(end) {
			t.Fatal("profile cursor mismatch")
		}
	}
	return info.ID
}
func editProfile(base, avatar, banner string, users ...actor) obj {
	keys := map[string]string{}
	box := ""
	if avatar != "" || banner != "" {
		for _, u := range users {
			keys[u.uid] = envelope(u.uid)
		}
		box = "p1." + testKey(avatar+banner)
	}
	return obj{"base": base, "avatar": avatar, "banner": banner, "box": box, "keys": keys}
}
func (f *fixture) writeProfile(t *testing.T, who actor, body obj) profileReply {
	t.Helper()
	saved := as[profileReply](t, f.request(t, who, "PUT", "/api/profile", body, 200))
	if !validID(saved.Revision) || saved.Revision == body["base"] || saved.Missing == nil {
		t.Fatal("invalid new revision or owner response")
	}
	return saved
}
func (f *fixture) readProfile(t *testing.T, reader, owner actor) profileReply {
	t.Helper()
	result := as[profileReply](t, f.request(t, reader, "GET", "/api/profile/"+owner.uid, nil, 200))
	if (reader.uid == owner.uid) != (result.Missing != nil) {
		t.Fatal("missing keys list has incorrect visibility")
	}
	return result
}
func (f *fixture) expectUsed(t *testing.T, owner actor, want int64) {
	t.Helper()
	status := as[struct{ Used int64 }](t, f.request(t, owner, "GET", "/api/storage", nil, 200))
	if status.Used != want {
		t.Fatalf("attachment usage %d, expected %d", status.Used, want)
	}
}
func profileEvent(t *testing.T, c *websocket.Conn, uid, revision string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var m obj
	check(t, wsjson.Read(ctx, c, &m))
	if len(m) != 3 || m["type"] != "profile" || m["id"] != uid || m["revision"] != revision {
		t.Fatal("incorrect or oversized profile update event")
	}
}

func TestProfilePrivacyKeysDirectoryAndPresence(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	f.request(t, actor{}, "GET", "/api/profile/"+a.uid, nil, 401)
	f.request(t, actor{}, "PUT", "/api/profile", obj{}, 401)
	f.request(t, actor{}, "PATCH", "/api/profile", obj{}, 401)
	if p := f.readProfile(t, a, a); p.Revision != "" || len(*p.Missing) != 0 {
		t.Fatal("new member has a nonempty profile")
	}
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	receive(t, ca, "presence")
	ce := f.connect(t, e)
	receive(t, ca, "presence")
	receive(t, cb, "presence")
	avatar := f.profileUpload(t, a, "avatar", bytes.Repeat([]byte("a"), 123))
	bannerData := bytes.Repeat([]byte("b"), int(plainChunk+99))
	banner := f.profileUpload(t, a, "banner", bannerData)
	body := editProfile("", avatar, banner, a, b)
	body["box"] = "p1." + strings.Repeat("z", maxProfileBox-3)
	saved := f.writeProfile(t, a, body)
	if saved.Avatar != avatar || saved.Banner != banner || saved.Box != body["box"] || saved.Wrap != envelope(a.uid) || !slices.Equal(*saved.Missing, []string{e.uid}) {
		t.Fatal("bad committed profile")
	}
	for _, c := range []*websocket.Conn{ca, cb, ce} {
		profileEvent(t, c, a.uid, saved.Revision)
	}
	if p := f.readProfile(t, b, a); p.mediaProfile != saved.mediaProfile || p.Wrap != envelope(b.uid) {
		t.Fatal("recipient could not see its own key")
	}
	if p := f.readProfile(t, e, a); p.Revision != saved.Revision || p.Wrap != "" || p.Box != "" || p.Avatar != "" || p.Banner != "" {
		t.Fatal("unwrapped reader saw protected data")
	}
	for _, who := range []actor{a, b, e} {
		res := f.request(t, who, "GET", "/api/me", nil, 200)
		if len(res.body) > 8192 || !bytes.Contains(res.body, []byte(saved.Revision)) || bytes.Contains(res.body, []byte(avatar)) || bytes.Contains(res.body, []byte(envelope(b.uid))) {
			t.Fatal("profile directory is missing revision or leaking media")
		}
	}
	if f.me(t, a).Me.Profile != saved.Revision {
		t.Fatal("self revision mismatch")
	}
	path := "/api/files/" + banner
	f.request(t, e, "GET", path, nil, 404, "Range", "bytes=1-2")
	got := f.request(t, b, "GET", path, nil, 206, "Range", "bytes=4194310-4194333")
	if !bytes.Equal(got.body, bannerData[4194310:4194334]) {
		t.Fatal("cross-block profile range failed")
	}
	keyPath := "/api/profile"
	patch := func(keys obj) obj { return obj{"revision": saved.Revision, "keys": keys} }
	// Partial changes must roll back if one recipient's wrap conflicts.
	f.request(t, b, "PATCH", keyPath, patch(obj{e.uid: envelope(e.uid)}), 409)
	f.request(t, a, "PATCH", keyPath, patch(obj{e.uid: envelope(e.uid), b.uid: envelope("different")}), 409)
	f.request(t, e, "GET", path, nil, 404, "Range", "bytes=0-0")
	added := as[profileReply](t, f.request(t, a, "PATCH", keyPath, patch(obj{b.uid: envelope(b.uid), e.uid: envelope(e.uid)}), 200))
	if added.Revision != saved.Revision || len(*added.Missing) != 0 {
		t.Fatal("PATCH changed revision or did not add reader")
	}
	profileEvent(t, ce, a.uid, saved.Revision)
	f.request(t, e, "GET", path, nil, 206, "Range", "bytes=0-0")
	f.request(t, a, "PATCH", keyPath, patch(obj{e.uid: envelope(e.uid)}), 200)
	// No duplicate event on an identical retry, nor notifications for old
	// readers. Disconnect and reconnect must both carry the latest revision.
	check(t, ca.CloseNow())
	for _, c := range []*websocket.Conn{cb, ce} {
		ev := receive(t, c, "presence")
		if ev.User.ID != a.uid || ev.User.Online || ev.User.Profile != saved.Revision {
			t.Fatal("stale offline revision")
		}
	}
	ca = f.connect(t, a)
	for _, c := range []*websocket.Conn{cb, ce} {
		ev := receive(t, c, "presence")
		if !ev.User.Online || ev.User.Profile != saved.Revision {
			t.Fatal("stale reconnect revision")
		}
	}
	cleared := f.writeProfile(t, a, editProfile(saved.Revision, "", ""))
	if cleared.Avatar != "" || cleared.Banner != "" || cleared.Box != "" || cleared.Wrap != "" || len(*cleared.Missing) != 0 {
		t.Fatal("cleared profile retained media")
	}
	for _, c := range []*websocket.Conn{ca, cb, ce} {
		profileEvent(t, c, a.uid, cleared.Revision)
	}
	if p := f.readProfile(t, b, a); p.Revision != cleared.Revision || p.Wrap != "" {
		t.Fatal("clear tombstone missing")
	}
	f.request(t, a, "PATCH", keyPath, patch(obj{b.uid: envelope(b.uid)}), 409)
	f.request(t, a, "PUT", keyPath, editProfile("", "", ""), 409)
	for _, id := range []string{avatar, banner} {
		f.request(t, a, "GET", "/api/files/"+id, nil, 404)
		if _, err := os.Stat(f.app.filePath(id)); !os.IsNotExist(err) {
			t.Fatal("cleared file survived")
		}
	}
	f.expectUsed(t, a, 0)
}

func TestProfileScopeValidationAndAtomicFailure(t *testing.T) {
	f := startFixture(t, configuration{storageLimit: maxFile})
	f.mockFree(64 << 30)
	a, b, e := f.friends(t)
	f.request(t, a, "POST", "/api/uploads", obj{"profile": "avatar", "peer": b.uid, "size": 100}, 400)
	f.request(t, a, "POST", "/api/uploads", obj{"profile": "other", "size": 100}, 400)
	f.request(t, a, "POST", "/api/uploads", obj{"profile": "avatar", "size": maxFile + 1}, 413)
	huge := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"profile": "banner", "size": maxFile}, 200))
	f.expectUsed(t, a, maxFile)
	f.request(t, b, "POST", "/api/uploads", obj{"profile": "avatar", "size": 123}, 507)
	f.request(t, b, "DELETE", "/api/uploads/"+huge.ID, nil, 404)
	f.request(t, a, "DELETE", "/api/uploads/"+huge.ID, nil, 200)
	f.expectUsed(t, a, 0)
	avatar := f.profileUpload(t, a, "avatar", make([]byte, 100))
	banner := f.profileUpload(t, a, "banner", make([]byte, 110))
	foreign := f.profileUpload(t, b, "avatar", make([]byte, 120))
	dm := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 123}, 200))
	f.request(t, a, "PATCH", "/api/uploads/"+dm.ID, make([]byte, 123), 200, "Upload-Offset", "0")
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "file": avatar, "text": envelope("wrong scope")}, 404)
	for _, wrong := range []string{banner, foreign, dm.ID} {
		f.request(t, a, "PUT", "/api/profile", editProfile("", wrong, "", a), 404)
	}
	f.request(t, a, "PUT", "/api/profile", editProfile("", avatar, avatar, a), 400)
	f.request(t, a, "PUT", "/api/profile", editProfile("", avatar, banner, b), 400)
	for _, bad := range []string{"clear", "p1.", "p1.in valid", "h1.abc"} {
		body := editProfile("", avatar, banner, a)
		body["box"] = bad
		f.request(t, a, "PUT", "/api/profile", body, 400)
	}
	body := editProfile("", avatar, banner, a)
	body["box"] = "p1." + strings.Repeat("a", maxProfileBox-2)
	f.request(t, a, "PUT", "/api/profile", body, 413)
	for _, bad := range []string{"plain", "p1.abc", "h1." + strings.Repeat("a", 1022)} {
		body = editProfile("", avatar, banner, a)
		body["keys"] = obj{a.uid: bad}
		f.request(t, a, "PUT", "/api/profile", body, 400)
	}
	saved := f.writeProfile(t, a, editProfile("", avatar, banner, a, b, e))
	f.request(t, b, "PUT", "/api/profile", editProfile("", avatar, "", b), 404)
	fresh := f.profileUpload(t, a, "avatar", make([]byte, 121))
	partial := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"profile": "banner", "size": 99}, 200))
	f.request(t, a, "PATCH", "/api/uploads/"+partial.ID, make([]byte, 34), 200, "Upload-Offset", "0")
	badEdit := editProfile(saved.Revision, fresh, partial.ID, a, b)
	f.request(t, a, "PUT", "/api/profile", badEdit, 409)
	if p := f.readProfile(t, b, a); p.mediaProfile != saved.mediaProfile || p.Wrap != envelope(b.uid) {
		t.Fatal("failed replacement lost previous data")
	}
	f.request(t, a, "GET", "/api/uploads/"+fresh, nil, 200)
	f.request(t, a, "GET", "/api/files/"+fresh, nil, 404)
	f.request(t, e, "GET", "/api/files/"+avatar, nil, 200)
	f.request(t, a, "DELETE", "/api/uploads/"+partial.ID, nil, 200)
	f.expectUsed(t, a, 100+110+120+123+121)
	next := f.writeProfile(t, a, editProfile(saved.Revision, fresh, banner, a, b))
	if next.Banner != banner || next.Avatar != fresh {
		t.Fatal("retained media slot changed")
	}
	f.expectUsed(t, a, 110+120+123+121)
	f.request(t, b, "GET", "/api/files/"+avatar, nil, 404)
	f.request(t, e, "GET", "/api/files/"+banner, nil, 404)
	f.request(t, b, "GET", "/api/files/"+banner, nil, 200)
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "file": dm.ID, "text": envelope("still usable")}, 200)
	f.request(t, e, "GET", "/api/files/"+dm.ID, nil, 404)
}

func TestProfileRevokeAndReclaim(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	first := f.writeProfile(t, a, editProfile("", f.profileUpload(t, a, "avatar", make([]byte, 110)), "", a, b))
	avatar := f.profileUpload(t, b, "avatar", make([]byte, 100))
	banner := f.profileUpload(t, b, "banner", make([]byte, 200))
	f.writeProfile(t, b, editProfile("", avatar, banner, b, a, e))
	f.profileUpload(t, b, "avatar", make([]byte, 300))
	f.expectUsed(t, a, 710)
	ca := f.connect(t, a)
	cb := f.connect(t, b)
	receive(t, ca, "presence")
	f.request(t, a, "DELETE", "/api/users/"+b.uid, nil, 200)
	ev := receive(t, ca, "presence")
	if !ev.User.Revoked || ev.User.Profile != "" {
		t.Fatal("revoked profile visible in directory")
	}
	profileEvent(t, ca, b.uid, "")
	cb.CloseNow()
	f.request(t, a, "GET", "/api/profile/"+b.uid, nil, 404)
	f.request(t, b, "GET", "/api/files/"+first.Avatar, nil, 401)
	f.request(t, e, "GET", "/api/files/"+banner, nil, 404)
	f.request(t, a, "GET", "/api/files/"+avatar, nil, 404)
	f.request(t, a, "PATCH", "/api/profile", obj{"revision": first.Revision, "keys": obj{b.uid: envelope("late")}}, 409)
	f.expectUsed(t, a, 110)
	if !slices.Equal(*f.readProfile(t, a, a).Missing, []string{e.uid}) {
		t.Fatal("removed reader present in missing list")
	}
	check(t, f.app.db.View(func(tx *bolt.Tx) error {
		if profileWrap(tx, a.uid, b.uid) != "" || profileWrap(tx, b.uid, a.uid) != "" {
			t.Fatal("revoked profile wrap retained")
		}
		return nil
	}))
}

func TestProfileConcurrentUpdates(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, _ := f.friends(t)
	old := f.writeProfile(t, a, editProfile("", f.profileUpload(t, a, "avatar", make([]byte, 64)), "", a))
	x := f.profileUpload(t, a, "avatar", make([]byte, 101))
	y := f.profileUpload(t, a, "avatar", make([]byte, 101))
	race := func(method string, edits ...obj) {
		start := make(chan struct{})
		results := make(chan int, 2)
		for _, change := range edits {
			go func() {
				body, _ := json.Marshal(change)
				req, _ := http.NewRequestWithContext(t.Context(), method, f.URL+"/api/profile", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(a.cookie)
				<-start
				res, err := f.Client().Do(req)
				if err != nil {
					results <- 0
					return
				}
				res.Body.Close()
				results <- res.StatusCode
			}()
		}
		close(start)
		one, two := <-results, <-results
		if min(one, two) != 200 || max(one, two) != 409 {
			t.Fatalf("parallel profile update %d, %d", one, two)
		}
	}
	race("PUT", editProfile(old.Revision, x, "", a), editProfile(old.Revision, y, "", a))
	current := f.readProfile(t, a, a)
	if current.Avatar != x && current.Avatar != y {
		t.Fatal("neither revision won")
	}
	loser := x
	if current.Avatar == x {
		loser = y
	}
	f.request(t, a, "GET", "/api/uploads/"+loser, nil, 200)
	f.request(t, a, "GET", "/api/files/"+loser, nil, 404)
	f.request(t, a, "GET", "/api/files/"+current.Avatar, nil, 200)
	f.request(t, a, "GET", "/api/files/"+old.Avatar, nil, 404)
	f.expectUsed(t, a, 202)
	patch := func(value string) obj { return obj{"revision": current.Revision, "keys": obj{b.uid: value}} }
	race("PATCH", patch(envelope("one")), patch(envelope("two")))
	granted := f.readProfile(t, b, a)
	if granted.Revision != current.Revision || (granted.Wrap != envelope("one") && granted.Wrap != envelope("two")) {
		t.Fatal("concurrent wrap update lost")
	}
	f.request(t, a, "PATCH", "/api/profile", patch(granted.Wrap), 200)
	f.request(t, a, "PATCH", "/api/profile", patch(envelope("three")), 409)
	if f.readProfile(t, b, a).Wrap != granted.Wrap {
		t.Fatal("previously committed wrap changed")
	}
}

func TestProfileDeferredCleanup(t *testing.T) {
	f := startFixture(t, configuration{storageLimit: 128})
	a, b, _ := f.friends(t)
	avatar := f.profileUpload(t, a, "avatar", make([]byte, 128))
	saved := f.writeProfile(t, a, editProfile("", avatar, "", a, b))
	// Simulate another request still holding this file's stripe at commit.
	func() {
		unlock := f.app.lockFile(avatar)
		defer unlock()
		f.writeProfile(t, a, editProfile(saved.Revision, "", ""))
		f.request(t, b, "GET", "/api/files/"+avatar, nil, 404)
		f.expectUsed(t, a, 128)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var used int64
		check(t, f.app.db.View(func(tx *bolt.Tx) error {
			var err error
			used, err = get[int64](tx, meta, "bytes")
			return err
		}))
		if used == 0 {
			if _, err := os.Stat(f.app.filePath(avatar)); !os.IsNotExist(err) {
				t.Fatal("quota released before removal")
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("cleanup did not resume after the lock was released")
}

func TestProfilesUpgradeAndRestart(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	a, b, _ := f.friends(t)
	saved := as[message](t, f.request(t, b, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("old")}, 200))
	// Construct the pre-profile schema only in this fixture's temporary DB.
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		if err := tx.DeleteBucket([]byte(profiles)); err != nil {
			return err
		}
		if err := tx.DeleteBucket([]byte(profileKeys)); err != nil {
			return err
		}
		for _, who := range []actor{a, b} {
			raw, err := get[obj](tx, accounts, who.uid)
			if err != nil {
				return err
			}
			delete(raw["User"].(map[string]any), "profile")
			if err = put(tx, accounts, who.uid, raw); err != nil {
				return err
			}
		}
		return nil
	}))
	f.stop()
	f = startFixture(t, cfg)
	if p := f.me(t, a); p.Me.Profile != "" || p.Backup != testKey("backupAlice") || p.Users[0].Last.ID != saved.ID {
		t.Fatal("upgrade modified existing account or DM")
	}
	first := f.writeProfile(t, a, editProfile("", f.profileUpload(t, a, "avatar", make([]byte, 128)), "", a, b))
	f.stop()
	f = startFixture(t, cfg)
	if p := f.readProfile(t, b, a); p.Revision != first.Revision || p.Wrap != envelope(b.uid) {
		t.Fatal("profile did not survive restart")
	}
	f.request(t, b, "GET", "/api/files/"+first.Avatar, nil, 200)
	if f.me(t, a).Users[0].Last.ID != saved.ID {
		t.Fatal("profile write modified DM history")
	}
}
