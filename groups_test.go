package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	bolt "go.etcd.io/bbolt"
)

func (f *fixture) chatGroup(t *testing.T, by actor, others ...actor) groupView {
	t.Helper()
	ids := []string{}
	for _, a := range others {
		ids = append(ids, a.uid)
	}
	res := as[groupView](t, f.request(t, by, "POST", "/api/groups", obj{"members": ids}, 200))
	ids = append(ids, by.uid)
	slices.Sort(ids)
	if !validGroupID(res.ID) || !slices.Equal(res.Members, ids) || !slices.Equal(res.ActiveMembers, ids) || res.Archived {
		t.Fatal("invalid group record")
	}
	return res
}
func (f *fixture) chats(t *testing.T, who actor) []groupView {
	t.Helper()
	return as[struct{ Groups []groupView }](t, f.request(t, who, "GET", "/api/me", nil, 200)).Groups
}
func (f *fixture) chat(t *testing.T, who actor, gid string) groupView {
	t.Helper()
	for _, g := range f.chats(t, who) {
		if g.ID == gid {
			return g
		}
	}
	t.Fatalf("missing group %s", gid)
	return groupView{}
}
func packTestGroup(v any) string {
	b, _ := json.Marshal(v)
	return "g1." + base64.RawURLEncoding.EncodeToString(b)
}
func testGroupEnvelope(members []string, text string) string {
	boxes := map[string]string{}
	for _, uid := range members {
		boxes[uid] = envelope(uid + text)
	}
	return packTestGroup(boxes)
}
func (f *fixture) groupPost(t *testing.T, by actor, g groupView, text, file string) message {
	t.Helper()
	result := as[message](t, f.request(t, by, "POST", "/api/messages", obj{"peer": g.ID, "text": testGroupEnvelope(g.ActiveMembers, text), "file": file}, 200))
	if result.From != by.uid || result.To != g.ID || !validID(result.ID) {
		t.Fatal("incorrect group sender or destination")
	}
	return result
}
func (f *fixture) groupSockets(t *testing.T, users ...actor) []*websocket.Conn {
	t.Helper()
	var all []*websocket.Conn
	for _, a := range users {
		c := f.connect(t, a)
		c.SetReadLimit(256 << 10)
		for _, prev := range all {
			if ev := receive(t, prev, "presence"); ev.User.ID != a.uid {
				t.Fatal("presence order")
			}
		}
		all = append(all, c)
	}
	return all
}
func checkUploadEvent(t *testing.T, c *websocket.Conn, gid, by string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var m obj
	check(t, wsjson.Read(ctx, c, &m))
	if len(m) != 3 || m["type"] != "group-upload" || m["group"] != gid || m["by"] != by {
		t.Fatalf("unexpected upload event %v", m)
	}
}

func TestGroupCreationPrivacyMessagesAndReadState(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	f.request(t, actor{}, "POST", "/api/groups", obj{"members": []string{a.uid, b.uid}}, 401)
	for _, ids := range [][]string{{}, {b.uid}, {a.uid, b.uid}, {b.uid, b.uid}, {b.uid, e.uid, d.uid, id()}, {b.uid, "invalid"}} {
		f.request(t, a, "POST", "/api/groups", obj{"members": ids}, 400)
	}
	f.request(t, a, "POST", "/api/groups", obj{"members": []string{b.uid, id()}}, 404)
	sockets := f.groupSockets(t, a, b, e, d)
	g := f.chatGroup(t, a, e, b)
	for _, c := range sockets[:3] {
		receive(t, c, "groups")
	}
	if again := f.chatGroup(t, e, b, a); again.ID != g.ID {
		t.Fatal("duplicate group for same member set")
	}
	if got := f.chats(t, d); got == nil || len(got) != 0 {
		t.Fatal("outsider group discovery")
	}
	if roster, err := f.app.groupMembers(e.uid, g.ID); err != nil || !slices.Equal(roster, g.ActiveMembers) {
		t.Fatal("call roster mismatch")
	}
	if roster, err := f.app.groupMembers(d.uid, g.ID); err == nil || len(roster) != 0 {
		t.Fatal("outsider received call roster")
	}
	for _, u := range []actor{a, b, e} {
		if len(f.chats(t, u)) != 1 {
			t.Fatal("expected one group")
		}
	}
	path := "/api/messages?peer=" + g.ID
	f.request(t, d, "GET", path, nil, 404)
	f.request(t, d, "POST", "/api/messages", obj{"peer": g.ID, "text": testGroupEnvelope(g.Members, "forged")}, 404)
	f.request(t, d, "POST", "/api/uploads", obj{"peer": g.ID, "size": 50}, 404)
	first := f.groupPost(t, a, g, "first", "")
	second := f.groupPost(t, b, g, "reply", "")
	third := f.groupPost(t, a, g, "third", "")
	for _, c := range sockets[:3] {
		for _, m := range []message{first, second, third} {
			if receive(t, c, "message").Message != m {
				t.Fatal("incorrect group event")
			}
		}
	}
	history := as[struct{ Messages []message }](t, f.request(t, e, "GET", path+"&before="+third.ID, nil, 200))
	if !slices.Equal(history.Messages, []message{first, second}) {
		t.Fatal("group pagination failed")
	}
	if got := as[struct{ Messages []message }](t, f.request(t, b, "GET", "/api/messages?peer="+a.uid, nil, 200)); len(got.Messages) != 0 {
		t.Fatal("group message leaked into direct history")
	}
	checkUnread := func(who actor, want int, last string) {
		t.Helper()
		g := f.chat(t, who, g.ID)
		if g.Unread != want || g.Last == nil || g.Last.ID != last {
			t.Fatalf("bad group summary for %s: %d expected %d", who.uid, g.Unread, want)
		}
	}
	checkUnread(a, 1, third.ID)
	checkUnread(b, 2, third.ID)
	checkUnread(e, 3, third.ID)
	f.request(t, d, "POST", "/api/read", obj{"peer": g.ID, "id": first.ID}, 404)
	f.request(t, b, "POST", "/api/read", obj{"peer": g.ID, "id": second.ID}, 200)
	ev := receive(t, sockets[1], "read")
	if ev.Peer != g.ID || ev.ID != second.ID {
		t.Fatal("bad group read event")
	}
	checkUnread(b, 1, third.ID)
	f.request(t, e, "POST", "/api/read", obj{"peer": g.ID, "id": first.ID}, 200)
	receive(t, sockets[2], "read")
	checkUnread(e, 2, third.ID)
	remove := "/api/messages/" + second.ID + "?peer=" + g.ID
	f.request(t, d, "DELETE", remove, nil, 404)
	f.request(t, a, "DELETE", remove, nil, 403)
	f.request(t, b, "DELETE", remove, nil, 200)
	for _, c := range sockets[:3] {
		if ev := receive(t, c, "deleted"); ev.Peer != g.ID || ev.ID != second.ID {
			t.Fatal("incorrect group deletion event")
		}
	}
	checkUnread(a, 0, third.ID)
	checkUnread(b, 1, third.ID)
	checkUnread(e, 1, third.ID)
	f.request(t, a, "DELETE", "/api/messages/"+third.ID+"?peer="+g.ID, nil, 200)
	checkUnread(a, 0, first.ID)
	checkUnread(b, 0, first.ID)
	checkUnread(e, 0, first.ID)
	// A direct notification as a sentinel proves no group event reached Dana.
	f.request(t, a, "POST", "/api/messages", obj{"peer": d.uid, "text": envelope("test")}, 200)
	if ev := receive(t, sockets[3], "message"); ev.Message.To != d.uid {
		t.Fatal("outsider received a room event")
	}
}

func TestGroupRecipientValidationAndLimits(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	g := f.chatGroup(t, b, a, e, d)
	boxes := map[string]string{}
	for _, uid := range g.ActiveMembers {
		boxes[uid] = "h1." + strings.Repeat("X", maxMemberEnvelope-3)
	}
	send := func(text string, want int) result {
		return f.request(t, a, "POST", "/api/messages", obj{"peer": g.ID, "text": text}, want)
	}
	largest := packTestGroup(boxes)
	if len(largest) < 180000 || len(largest) > maxGroupEnvelope {
		t.Fatal("unexpected maximum envelope")
	}
	if got := as[message](t, send(largest, 200)); got.Text != largest {
		t.Fatal("encrypted payload changed")
	}
	boxes[a.uid] += "x"
	send(packTestGroup(boxes), 400)
	delete(boxes, a.uid)
	send(packTestGroup(boxes), 409)
	boxes[id()] = envelope("outsider")
	send(packTestGroup(boxes), 409)
	duplicate := fmt.Sprintf("{%q:%q,%q:%q}", a.uid, envelope("one"), a.uid, envelope("two"))
	for _, s := range []string{"clear", "g1.", "h1.abc", "g1.bad+base64", packTestGroup("not an object"), "g1." + strings.Repeat("z", maxGroupEnvelope), "g1." + base64.RawURLEncoding.EncodeToString([]byte(duplicate)), packTestGroup(obj{a.uid: "clear", b.uid: envelope("test")})} {
		send(s, 400)
	}
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": largest}, 400)
}

func TestGroupUploadLockACLAndPublication(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	d := f.join(t, "Dana", f.invite(t, a))
	g := f.chatGroup(t, a, b, e)
	another := f.chatGroup(t, d, a, b)
	sockets := f.groupSockets(t, a, b, e, d)
	info := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": g.ID, "size": 200}, 200))
	for _, c := range sockets[:3] {
		checkUploadEvent(t, c, g.ID, a.uid)
	}
	for _, who := range []actor{a, b, e} {
		if f.chat(t, who, g.ID).UploadBy != a.uid {
			t.Fatal("missing active owner")
		}
		f.request(t, who, "POST", "/api/uploads", obj{"peer": g.ID, "size": 24}, 409)
	}
	other := as[offsetResponse](t, f.request(t, b, "POST", "/api/uploads", obj{"peer": another.ID, "size": 60}, 200))
	for _, i := range []int{0, 1, 3} {
		checkUploadEvent(t, sockets[i], another.ID, b.uid)
	}
	f.request(t, b, "DELETE", "/api/uploads/"+other.ID, nil, 200)
	for _, i := range []int{0, 1, 3} {
		checkUploadEvent(t, sockets[i], another.ID, "")
	}
	// Two simultaneous private reservations have no group restriction.
	for range 2 {
		dm := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 30}, 200))
		f.request(t, a, "DELETE", "/api/uploads/"+dm.ID, nil, 200)
	}
	path := "/api/uploads/" + info.ID
	f.request(t, e, "GET", path, nil, 404)
	f.request(t, b, "DELETE", path, nil, 404)
	f.request(t, b, "PATCH", path, make([]byte, 10), 404, "Upload-Offset", "0")
	data := bytes.Repeat([]byte{23, 42}, 100)
	f.request(t, a, "PATCH", path, data[:70], 200, "Upload-Offset", "0")
	f.request(t, a, "POST", "/api/messages", obj{"peer": g.ID, "file": info.ID, "text": testGroupEnvelope(g.Members, "premature")}, 409)
	f.request(t, a, "PATCH", path, data[70:], 200, "Upload-Offset", "70")
	f.request(t, a, "POST", "/api/messages", obj{"peer": another.ID, "file": info.ID, "text": testGroupEnvelope(another.Members, "cross")}, 404)
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "file": info.ID, "text": envelope("cross")}, 404)
	f.request(t, a, "POST", "/api/messages", obj{"peer": g.ID, "file": info.ID, "text": testGroupEnvelope(g.Members[:2], "stale")}, 409)
	if f.chat(t, e, g.ID).UploadBy != a.uid {
		t.Fatal("failed send released reservation")
	}
	sent := f.groupPost(t, a, g, "file", info.ID)
	for _, c := range sockets[:3] {
		if ev := receive(t, c, "message"); ev.Message.ID != sent.ID || ev.Message.File.ID != info.ID {
			t.Fatal("incorrect shared attachment notification")
		}
		checkUploadEvent(t, c, g.ID, "")
	}
	if f.chat(t, b, g.ID).UploadBy != "" {
		t.Fatal("publication kept group lock")
	}
	download := "/api/files/" + info.ID
	f.request(t, d, "GET", download, nil, 404)
	for _, who := range []actor{a, b, e} {
		got := f.request(t, who, "GET", download, nil, 206, "Range", "bytes=47-71")
		if !bytes.Equal(got.body, data[47:72]) {
			t.Fatal("group file range mismatch")
		}
	}
	next := as[offsetResponse](t, f.request(t, e, "POST", "/api/uploads", obj{"peer": g.ID, "size": 90}, 200))
	f.request(t, a, "DELETE", "/api/messages/"+sent.ID+"?peer="+g.ID, nil, 200)
	f.request(t, e, "GET", download, nil, 404)
	f.expectUsed(t, a, 90)
	if f.chat(t, e, g.ID).UploadBy != e.uid {
		t.Fatal("old attachment deletion released newer reservation")
	}
	f.request(t, e, "DELETE", "/api/uploads/"+next.ID, nil, 200)
	for _, c := range sockets[:3] {
		checkUploadEvent(t, c, g.ID, e.uid)
		if ev := receive(t, c, "deleted"); ev.Peer != g.ID || ev.ID != sent.ID {
			t.Fatal("wrong file deletion event")
		}
		checkUploadEvent(t, c, g.ID, "")
	}
	f.expectUsed(t, a, 0)
}

func TestGroupLeaseRestartRenewalAndExpiry(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), storageLimit: 100}
	f := startFixture(t, cfg)
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	request := obj{"peer": g.ID, "size": 100}
	info := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", request, 200))
	path := "/api/uploads/" + info.ID
	f.request(t, a, "PATCH", path, make([]byte, 50), 200, "Upload-Offset", "0")
	f.stop()
	f = startFixture(t, cfg)
	if f.chat(t, b, g.ID).UploadBy != a.uid {
		t.Fatal("transfer did not survive restart")
	}
	f.request(t, b, "POST", "/api/uploads", request, 409)
	if as[offsetResponse](t, f.request(t, a, "GET", path, nil, 200)).Offset != 50 {
		t.Fatal("group upload cursor lost")
	}
	moveExpiry := func(at time.Time) {
		check(t, f.app.db.Update(func(tx *bolt.Tx) error {
			slot, err := get[groupTransfer](tx, groupTransfers, g.ID)
			if err != nil {
				return err
			}
			slot.Expires = at.Unix()
			return put(tx, groupTransfers, g.ID, slot)
		}))
	}
	moveExpiry(time.Now().Add(time.Minute))
	f.request(t, a, "PATCH", path, make([]byte, 25), 200, "Upload-Offset", "50")
	check(t, f.app.expireGroupTransfers(time.Now().Add(2*time.Minute), ""))
	f.request(t, b, "POST", "/api/uploads", request, 409)
	sockets := f.groupSockets(t, a, b, e)
	check(t, f.app.expireGroupTransfers(time.Now().Add(16*time.Minute), ""))
	for _, c := range sockets {
		checkUploadEvent(t, c, g.ID, "")
	}
	f.expectUsed(t, a, 0)
	f.request(t, a, "GET", path, nil, 404)
	older := as[offsetResponse](t, f.request(t, b, "POST", "/api/uploads", request, 200))
	moveExpiry(time.Now().Add(-time.Second))
	f.request(t, b, "PATCH", "/api/uploads/"+older.ID, make([]byte, 10), 404, "Upload-Offset", "0")
	fresh := as[offsetResponse](t, f.request(t, e, "POST", "/api/uploads", request, 200))
	for _, c := range sockets {
		checkUploadEvent(t, c, g.ID, b.uid)
		checkUploadEvent(t, c, g.ID, "")
		checkUploadEvent(t, c, g.ID, e.uid)
	}
	f.request(t, b, "DELETE", "/api/uploads/"+older.ID, nil, 404)
	f.request(t, a, "POST", "/api/uploads", request, 409)
	f.request(t, e, "DELETE", "/api/uploads/"+fresh.ID, nil, 200)
	f.expectUsed(t, a, 0)
}

func TestConcurrentGroupAndUploadCreation(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	another := actor{uid: a.uid, cookie: f.request(t, actor{}, "POST", "/api/login", signup("Alice", ""), 200).cookie}
	type attempt struct {
		who    actor
		status int
		reply  []byte
	}
	parallel := func(path string, body func(actor) obj) []attempt {
		users := []actor{a, b, e, another}
		ready := make(chan struct{})
		results := make(chan attempt, len(users))
		for _, u := range users {
			go func() {
				raw, _ := json.Marshal(body(u))
				r, _ := http.NewRequestWithContext(t.Context(), "POST", f.URL+path, bytes.NewReader(raw))
				r.AddCookie(u.cookie)
				r.Header.Set("Content-Type", "application/json")
				<-ready
				response, err := f.Client().Do(r)
				if err != nil {
					results <- attempt{}
					return
				}
				data, _ := io.ReadAll(response.Body)
				response.Body.Close()
				results <- attempt{u, response.StatusCode, data}
			}()
		}
		close(ready)
		var all []attempt
		for range users {
			all = append(all, <-results)
		}
		return all
	}
	groups := parallel("/api/groups", func(who actor) obj {
		var others []string
		for _, uid := range []string{a.uid, b.uid, e.uid} {
			if uid != who.uid {
				others = append(others, uid)
			}
		}
		return obj{"members": others}
	})
	var gid string
	for _, res := range groups {
		var got groupView
		check(t, json.Unmarshal(res.reply, &got))
		if res.status != 200 || !validGroupID(got.ID) || gid != "" && got.ID != gid {
			t.Fatal("concurrent creation duplicated the group")
		}
		gid = got.ID
	}
	var winner actor
	var file string
	for _, res := range parallel("/api/uploads", func(actor) obj { return obj{"peer": gid, "size": 256} }) {
		switch res.status {
		case 200:
			if file != "" {
				t.Fatal("multiple exclusive group uploads")
			}
			var info offsetResponse
			check(t, json.Unmarshal(res.reply, &info))
			file = info.ID
			winner = res.who
		case 409:
		default:
			t.Fatalf("unexpected reservation response %d", res.status)
		}
	}
	if !validID(file) || f.chat(t, e, gid).UploadBy != winner.uid {
		t.Fatal("group has no upload owner")
	}
	f.expectUsed(t, a, 256)
	f.request(t, winner, "DELETE", "/api/uploads/"+file, nil, 200)
	f.expectUsed(t, a, 0)
}

func TestGroupSlowChunkAndFailedReservation(t *testing.T) {
	f := startFixture(t, configuration{storageLimit: 64})
	a, b, e := f.friends(t)
	g := f.chatGroup(t, a, b, e)
	f.request(t, b, "POST", "/api/uploads", obj{"peer": g.ID, "size": 65}, 507)
	if f.chat(t, e, g.ID).UploadBy != "" {
		t.Fatal("quota failure leaked the group lease")
	}
	info := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": g.ID, "size": 64}, 200))
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		lease, err := get[groupTransfer](tx, groupTransfers, g.ID)
		if err != nil {
			return err
		}
		lease.Expires = time.Now().Add(time.Minute).Unix()
		return put(tx, groupTransfers, g.ID, lease)
	}))
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "PATCH", f.URL+"/api/uploads/"+info.ID, reader)
	check(t, err)
	req.ContentLength = 64
	req.AddCookie(a.cookie)
	req.Header.Set("Upload-Offset", "0")
	status := make(chan int, 1)
	go func() {
		res, err := f.Client().Do(req)
		if err != nil {
			status <- 0
			return
		}
		res.Body.Close()
		status <- res.StatusCode
	}()
	_, err = writer.Write([]byte{42})
	check(t, err)
	for {
		var renewed bool
		check(t, f.app.db.View(func(tx *bolt.Tx) error {
			lease, err := get[groupTransfer](tx, groupTransfers, g.ID)
			renewed = lease.Expires > time.Now().Add(10*time.Minute).Unix()
			return err
		}))
		if renewed {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("lease was not renewed while the valid body was in progress")
		}
		time.Sleep(5 * time.Millisecond)
	}
	check(t, f.app.expireGroupTransfers(time.Now().Add(2*time.Minute), g.ID))
	f.request(t, e, "POST", "/api/uploads", obj{"peer": g.ID, "size": 64}, 409)
	_, err = writer.Write(make([]byte, 63))
	check(t, err)
	check(t, writer.Close())
	if got := <-status; got != 200 {
		t.Fatalf("active group upload was evicted, status %d", got)
	}
	f.groupPost(t, a, g, "slow upload", info.ID)
}

func TestGroupRevocationRekeysAndArchive(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, e := f.friends(t)
	g := f.chatGroup(t, b, e, a)
	upload := func() string {
		result := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": g.ID, "size": 100}, 200))
		f.request(t, a, "PATCH", "/api/uploads/"+result.ID, make([]byte, 100), 200, "Upload-Offset", "0")
		return result.ID
	}
	shared := upload()
	first := f.groupPost(t, a, g, "old file", shared)
	old := f.groupPost(t, e, g, "old message", "")
	pending := upload()
	sockets := f.groupSockets(t, a, b, e)
	f.request(t, a, "DELETE", "/api/users/"+e.uid, nil, 200)
	for _, c := range sockets[:2] {
		if ev := receive(t, c, "presence"); !ev.User.Revoked {
			t.Fatal("revocation not announced")
		}
		checkUploadEvent(t, c, g.ID, "")
		receive(t, c, "groups")
	}
	f.request(t, e, "GET", "/api/files/"+shared, nil, 401)
	f.request(t, b, "GET", "/api/files/"+shared, nil, 200)
	f.request(t, a, "GET", "/api/uploads/"+pending, nil, 404)
	f.expectUsed(t, a, 100)
	kept := f.chat(t, b, g.ID)
	if len(kept.Members) != 3 || len(kept.ActiveMembers) != 2 || kept.Archived || kept.UploadBy != "" {
		t.Fatal("incorrect post-revocation active roster")
	}
	if _, err := f.app.groupMembers(e.uid, g.ID); err == nil {
		t.Fatal("revoked caller retained access")
	}
	f.request(t, a, "POST", "/api/groups", obj{"members": []string{e.uid, b.uid}}, 403)
	f.request(t, b, "POST", "/api/messages", obj{"peer": g.ID, "text": testGroupEnvelope(g.Members, "stale")}, 409)
	current := f.groupPost(t, b, kept, "new message", "")
	pending = upload()
	// Idempotent re-revocation cannot delete a later, valid transfer.
	f.request(t, a, "DELETE", "/api/users/"+e.uid, nil, 200)
	f.request(t, a, "GET", "/api/uploads/"+pending, nil, 200)
	f.request(t, a, "DELETE", "/api/users/"+b.uid, nil, 200)
	archived := f.chat(t, a, g.ID)
	if !archived.Archived || !slices.Equal(archived.ActiveMembers, []string{a.uid}) {
		t.Fatal("last member should see an archive")
	}
	if _, err := f.app.groupMembers(a.uid, g.ID); err == nil {
		t.Fatal("archived call permitted")
	}
	f.request(t, a, "POST", "/api/uploads", obj{"peer": g.ID, "size": 100}, 403)
	f.request(t, a, "POST", "/api/messages", obj{"peer": g.ID, "text": testGroupEnvelope(kept.ActiveMembers, "late")}, 403)
	history := as[struct{ Messages []message }](t, f.request(t, a, "GET", "/api/messages?peer="+g.ID, nil, 200))
	if len(history.Messages) != 3 || history.Messages[0].ID != first.ID || history.Messages[1].ID != old.ID || history.Messages[2].ID != current.ID {
		t.Fatal("archived history missing")
	}
	f.request(t, a, "GET", "/api/files/"+shared, nil, 200)
	f.request(t, a, "POST", "/api/read", obj{"peer": g.ID, "id": current.ID}, 200)
	f.request(t, a, "DELETE", "/api/messages/"+first.ID+"?peer="+g.ID, nil, 200)
	f.expectUsed(t, a, 0)
}
