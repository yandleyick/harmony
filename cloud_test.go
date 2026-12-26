package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/yandleyick/harmony/driveapi"
	"golang.org/x/crypto/nacl/secretbox"
)

// Exercise the real HTTP API, Bolt, local files and background worker. Only
// the storage provider is in memory. A gate can hold a transfer before its
// commit so staged files and the old local download path are observable.
type cloudBlob struct {
	folder, name string
	data         []byte
}
type memoryDrive struct {
	mu                         sync.Mutex
	limit, usage               int64
	next, puts, reads, deletes int
	objects                    map[string]cloudBlob
	started, release           chan struct{}
}

func mockCloud(dir string, available int64) (configuration, *memoryDrive) {
	const external, reserve = 111, 200
	d := &memoryDrive{
		limit: external + available + reserve, usage: external,
		objects: make(map[string]cloudBlob), started: make(chan struct{}, 1), release: make(chan struct{}),
	}
	return configuration{dir: dir, storageLimit: 440, cloud: cloudConfig{
		store: d, folder: "Test storage", chatLimit: 720, profileLimit: 320, headroom: reserve,
	}}, d
}
func (d *memoryDrive) Quota(ctx context.Context) (int64, int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.limit, d.usage, ctx.Err()
}
func (d *memoryDrive) Folder(ctx context.Context, parent, name string) (string, error) {
	switch parent + "/" + name {
	case "root/Test storage":
		return "private_root", ctx.Err()
	case "private_root/Attachments":
		return "chat_bucket", ctx.Err()
	case "private_root/Profiles":
		return "profile_bucket", ctx.Err()
	}
	return "", errors.New("unexpected folder")
}
func (d *memoryDrive) GenerateID(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	return fmt.Sprintf("object_%d", d.next), ctx.Err()
}
func (d *memoryDrive) Put(ctx context.Context, id, parent, name, path string, size int64) (string, error) {
	if (parent != "chat_bucket" && parent != "profile_bucket") || name != filepath.Base(path) ||
		!strings.HasSuffix(name, ".bin") || !validID(strings.TrimSuffix(name, ".bin")) {
		return "", errors.New("non-opaque object path")
	}
	data, err := os.ReadFile(path)
	if err != nil || int64(len(data)) != size || size <= 16 {
		return "", errors.New("unexpected staged ciphertext")
	}
	select {
	case d.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-d.release:
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.puts++
	if old, ok := d.objects[id]; ok {
		if old.folder != parent || old.name != name || !bytes.Equal(old.data, data) {
			return "", errors.New("object replacement")
		}
	} else {
		if size > d.limit-d.usage {
			return "", errors.New("quota exhausted")
		}
		d.objects[id] = cloudBlob{parent, name, data}
		d.usage += size
	}
	return digest(string(data)), nil
}
func (d *memoryDrive) Stat(ctx context.Context, id string) (int64, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	o, ok := d.objects[id]
	if !ok {
		return 0, "", driveapi.ErrNotFound
	}
	return int64(len(o.data)), digest(string(o.data)), ctx.Err()
}
func (d *memoryDrive) Get(ctx context.Context, id string, off, count int64) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads++
	o, ok := d.objects[id]
	if !ok {
		return nil, driveapi.ErrNotFound
	}
	if off < 0 || count <= 0 || off > int64(len(o.data))-count {
		return nil, errors.New("invalid provider range")
	}
	return io.NopCloser(bytes.NewReader(o.data[off : off+count])), ctx.Err()
}
func (d *memoryDrive) Delete(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deletes++
	d.usage -= int64(len(d.objects[id].data))
	delete(d.objects, id)
	return ctx.Err()
}
func (d *memoryDrive) check(t *testing.T, chat, media map[string][]byte, puts, deletes int) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.objects) != len(chat)+len(media) || d.next != puts || d.puts != puts || d.deletes != deletes {
		t.Fatalf("objects %d, IDs %d, puts %d, deletes %d", len(d.objects), d.next, d.puts, d.deletes)
	}
	seen := map[string]bool{}
	for _, o := range d.objects {
		fid := strings.TrimSuffix(o.name, ".bin")
		want := chat[fid]
		if o.folder == "profile_bucket" {
			want = media[fid]
		}
		if seen[fid] || !bytes.Equal(o.data, want) {
			t.Fatal("duplicate, misfiled or damaged object")
		}
		seen[fid] = true
	}
}

func sealedCloudBytes(size int) []byte {
	var key [32]byte
	var nonce [24]byte
	rand.Read(key[:])
	rand.Read(nonce[:])
	return secretbox.Seal(nil, bytes.Repeat([]byte{0x39}, size-secretbox.Overhead), &nonce, &key)
}
func (f *fixture) stageChat(t *testing.T, from actor, peer string, data []byte, send int) string {
	t.Helper()
	u := as[offsetResponse](t, f.request(t, from, "POST", "/api/uploads", obj{"peer": peer, "size": len(data), "name": "private.mp4", "type": "video/mp4"}, 200))
	f.request(t, from, "PATCH", "/api/uploads/"+u.ID, data[:send], 200, "Upload-Offset", "0", "Content-Type", binaryType)
	return u.ID
}
func (f *fixture) publishDM(t *testing.T, a, b actor, fid string) message {
	t.Helper()
	return as[message](t, f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "text": envelope("attachment"), "file": fid}, 200))
}

type cloudStorageView struct {
	Used, Limit, Reserved, MaxPlaintext, MaxProfilePlaintext int64
	Pending                                                  []offsetResponse
	Drive                                                    struct {
		Ready                                                                                    bool
		Problem                                                                                  string
		Verified, Pending, Chat, ChatLimit, Profiles, ProfileLimit, Staged, StageLimit, Headroom int64
	}
}

func (f *fixture) cloudStorage(t *testing.T, owner actor) cloudStorageView {
	t.Helper()
	return as[cloudStorageView](t, f.request(t, owner, "GET", "/api/storage", nil, 200))
}
func (f *fixture) settledCloud(t *testing.T, owner actor, chat, profiles, reserved int64) cloudStorageView {
	t.Helper()
	var report cloudStorageView
	reviewWait(t, "settled owner storage counters", func() bool {
		report = f.cloudStorage(t, owner)
		return report.Drive.Ready && report.Drive.Pending == 0 && report.Used == chat+profiles && report.Drive.Verified == chat+profiles-reserved
	})
	d := report.Drive
	if d.Problem != "" || d.Staged != reserved || report.Reserved != reserved || d.Chat != chat || d.Profiles != profiles ||
		d.ChatLimit != f.app.cloud.chatLimit || d.ProfileLimit != f.app.cloud.profileLimit || d.StageLimit != f.app.storageLimit ||
		d.Headroom != f.app.cloud.headroom || report.Limit != d.ChatLimit+d.ProfileLimit {
		t.Fatalf("incorrect owner report %+v", report)
	}
	return report
}
func (f *fixture) cloudDownload(t *testing.T, uid actor, fid string, data []byte) {
	t.Helper()
	path := "/api/files/" + fid
	tag := strconv.Quote(fid)
	full := f.request(t, uid, "GET", path, nil, 200)
	if !bytes.Equal(data, full.body) || full.headers.Get("ETag") != tag || full.headers.Get("Content-Type") != binaryType ||
		full.headers.Get("Content-Disposition") != "attachment; filename=encrypted.bin" || full.headers.Get("Cache-Control") != "no-store" ||
		full.headers.Get("Content-Length") != strconv.Itoa(len(data)) || full.headers.Get("Accept-Ranges") != "bytes" {
		t.Fatal("incorrect remote file content or headers")
	}
	part := f.request(t, uid, "GET", path, nil, 206, "Range", "bytes=7-30", "If-Range", tag)
	if !bytes.Equal(part.body, data[7:31]) || part.headers.Get("Content-Range") != fmt.Sprintf("bytes 7-30/%d", len(data)) {
		t.Fatal("incorrect remote partial response")
	}
	if got := f.request(t, uid, "GET", path, nil, 206, "Range", "bytes=-19"); !bytes.Equal(got.body, data[len(data)-19:]) {
		t.Fatal("incorrect suffix range")
	}
	if got := f.request(t, uid, "GET", path, nil, 200, "Range", "bytes=17-", "If-Range", strconv.Quote("stale")); !bytes.Equal(got.body, data) {
		t.Fatal("stale If-Range did not return the full object")
	}
	if got := f.request(t, uid, "GET", path, nil, 416, "Range", "bytes=99999-"); got.headers.Get("Content-Range") != "bytes */"+strconv.Itoa(len(data)) {
		t.Fatal("missing size on unsatisfiable range")
	}
}

func (d *memoryDrive) readCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reads
}

func TestCloudMigrationPublicationAndAccess(t *testing.T) {
	dir := t.TempDir()
	f := startFixture(t, configuration{dir: dir})
	a, b, outside := f.friends(t)
	c := f.join(t, "Charlie", f.invite(t, a))
	group := f.chatGroup(t, b, a, c)
	dmData, groupData, avatarData := sealedCloudBytes(99), sealedCloudBytes(120), sealedCloudBytes(64)
	dm := f.publishDM(t, a, b, f.stageChat(t, a, b.uid, dmData, len(dmData)))
	shared := f.groupPost(t, b, group, "sent locally", f.stageChat(t, b, group.ID, groupData, len(groupData)))
	avatar := f.profileUpload(t, b, "avatar", avatarData)
	profile := f.writeProfile(t, b, editProfile("", avatar, "", b, c))
	resumeData := sealedCloudBytes(83)
	resume := f.stageChat(t, a, b.uid, resumeData, 31)
	f.stop()

	cfg, provider := mockCloud(dir, 1200)
	f = startFixture(t, cfg)
	reviewWait(t, "migration start", func() bool { return len(provider.started) > 0 })
	// A pending transfer is still local, and an unpublished one stays out
	// of the migration queue altogether.
	report := f.cloudStorage(t, a)
	if report.Used != 366 || report.Reserved != 83 || report.Drive.Pending != 3 || report.Drive.Staged != 366 ||
		report.Drive.Verified != 0 || report.Drive.Chat != 302 || report.Drive.Profiles != 64 || report.MaxPlaintext != 58 {
		t.Fatalf("migration counters %+v", report)
	}
	if got := f.request(t, b, "GET", "/api/files/"+dm.File.ID, nil, 200); !bytes.Equal(got.body, dmData) {
		t.Fatal("local file unavailable while staging")
	}
	f.request(t, c, "GET", "/api/files/"+shared.File.ID, nil, 200)
	f.request(t, c, "GET", "/api/files/"+avatar, nil, 200)
	f.request(t, b, "GET", "/api/files/"+resume, nil, 404)
	if provider.readCount() != 0 {
		t.Fatal("uncommitted migration was read remotely")
	}
	close(provider.release)
	f.settledCloud(t, a, 302, 64, 83)
	chat := map[string][]byte{dm.File.ID: dmData, shared.File.ID: groupData}
	media := map[string][]byte{avatar: avatarData}
	provider.check(t, chat, media, 3, 0)
	if got := as[offsetResponse](t, f.request(t, a, "GET", "/api/uploads/"+resume, nil, 200)); got.Offset != 31 {
		t.Fatal("migration lost the local upload cursor")
	}
	f.request(t, a, "PATCH", "/api/uploads/"+resume, resumeData[31:], 200, "Upload-Offset", "31", "Content-Type", binaryType)
	resumed := f.publishDM(t, a, b, resume)
	chat[resumed.File.ID] = resumeData
	groupData = sealedCloudBytes(111)
	second := f.groupPost(t, a, group, "sent after migration", f.stageChat(t, a, group.ID, groupData, len(groupData)))
	chat[second.File.ID] = groupData
	bannerData := sealedCloudBytes(81)
	banner := f.profileUpload(t, b, "banner", bannerData)
	profile = f.writeProfile(t, b, editProfile(profile.Revision, avatar, banner, b, c))
	media[banner] = bannerData
	f.settledCloud(t, a, 413, 145, 0)
	provider.check(t, chat, media, 6, 0)
	for _, files := range []map[string][]byte{chat, media} {
		for fid := range files {
			if _, err := os.Stat(f.app.filePath(fid)); !os.IsNotExist(err) {
				t.Fatal("verified bytes still staged locally")
			}
		}
	}
	if f.chat(t, b, group.ID).UploadBy != "" {
		t.Fatal("remote sync retained a group upload lease")
	}
	f.stop()
	f = startFixture(t, cfg)
	f.settledCloud(t, a, 413, 145, 0)
	provider.check(t, chat, media, 6, 0)

	for _, fid := range []string{dm.File.ID, shared.File.ID, avatar, banner} {
		f.request(t, outside, "GET", "/api/files/"+fid, nil, 404, "Range", "bytes=0-31")
		f.request(t, actor{}, "HEAD", "/api/files/"+fid, nil, 401)
	}
	f.request(t, c, "GET", "/api/files/"+dm.File.ID, nil, 404)
	f.request(t, a, "GET", "/api/files/"+avatar, nil, 404) // Even the owner needs a wrap.
	if provider.readCount() != 0 {
		t.Fatal("unauthorized request reached the provider")
	}
	f.cloudDownload(t, b, dm.File.ID, dmData)
	f.cloudDownload(t, a, resume, resumeData)
	f.cloudDownload(t, c, shared.File.ID, chat[shared.File.ID])
	f.cloudDownload(t, b, second.File.ID, groupData)
	f.cloudDownload(t, c, avatar, avatarData)
	f.cloudDownload(t, b, banner, bannerData)
	f.request(t, a, "DELETE", "/api/users/"+c.uid, nil, 200)
	reads := provider.readCount()
	f.request(t, c, "GET", "/api/files/"+shared.File.ID, nil, 401)
	f.request(t, c, "GET", "/api/files/"+banner, nil, 401)
	if provider.readCount() != reads {
		t.Fatal("revoked reader reached the provider")
	}
	f.cloudDownload(t, a, shared.File.ID, chat[shared.File.ID])

	f.request(t, b, "DELETE", "/api/messages/"+dm.ID+"?peer="+a.uid, nil, 403)
	f.request(t, a, "DELETE", "/api/messages/"+shared.ID+"?peer="+group.ID, nil, 403)
	f.writeProfile(t, b, editProfile(profile.Revision, "", ""))
	f.settledCloud(t, a, 413, 0, 0)
	provider.check(t, chat, nil, 6, 2)
	for _, fid := range []string{avatar, banner} {
		f.request(t, b, "GET", "/api/files/"+fid, nil, 404)
	}
	for _, m := range []message{dm, resumed, shared, second} {
		sender := a
		if m.From == b.uid {
			sender = b
		}
		f.request(t, sender, "DELETE", "/api/messages/"+m.ID+"?peer="+m.To, nil, 200)
		f.request(t, b, "GET", "/api/files/"+m.File.ID, nil, 404)
	}
	f.settledCloud(t, a, 0, 0, 0)
	provider.check(t, nil, nil, 6, 6)
	if _, used, err := provider.Quota(t.Context()); err != nil || used != 111 {
		t.Fatal("deletion touched unrelated provider usage")
	}
}

func TestCloudStagingAndReservationPrivacy(t *testing.T) {
	cfg, d := mockCloud(t.TempDir(), 420)
	cfg.minFree = 1000
	cfg.storageLimit = 300
	cfg.cloud.chatLimit = 360
	cfg.cloud.profileLimit = 160
	f := startFixture(t, cfg)
	free := f.mockFree(10000)
	a, b, c := f.friends(t)
	report := f.settledCloud(t, a, 0, 0, 0)
	if report.MaxPlaintext != 284 || report.MaxProfilePlaintext != 144 {
		t.Fatal("initial stage and profile ceilings")
	}
	data := sealedCloudBytes(200)
	fid := f.stageChat(t, b, a.uid, data, 75)
	f.request(t, actor{}, "GET", "/api/storage", nil, 401)
	report = f.settledCloud(t, a, 200, 0, 200)
	if len(report.Pending) != 0 || report.MaxPlaintext != 84 || report.MaxProfilePlaintext != 84 {
		t.Fatal("reservation exposed to owner or counted twice")
	}
	for _, who := range []actor{b, c} {
		view := as[obj](t, f.request(t, who, "GET", "/api/storage", nil, 200))
		pending, ok := view["pending"].([]any)
		if len(view) != 1 || !ok {
			t.Fatal("member received owner-only storage information")
		}
		if who.uid == b.uid {
			if len(pending) != 1 {
				t.Fatal("sender missing reservation")
			}
			p := pending[0].(obj)
			if len(p) != 3 || p["id"] != fid || p["offset"] != float64(75) || p["size"] != float64(200) {
				t.Fatal("incorrect private reservation")
			}
		} else if len(pending) != 0 {
			t.Fatal("unrelated member saw reservation")
		}
	}
	f.request(t, b, "PATCH", "/api/uploads/"+fid, data[75:], 200, "Upload-Offset", "75", "Content-Type", binaryType)
	m := f.publishDM(t, b, a, fid)
	reviewWait(t, "paused upload", func() bool { return len(d.started) > 0 })
	report = f.cloudStorage(t, a)
	if report.Reserved != 0 || report.Drive.Staged != 200 || report.Drive.Pending != 1 || report.MaxPlaintext != 84 {
		t.Fatal("unsynced bytes lost staging reservation")
	}
	reserve := func(profile bool, n, want int) string {
		t.Helper()
		body := obj{"size": n}
		if profile {
			body["profile"] = "avatar"
		} else {
			body["peer"] = b.uid
		}
		result := f.request(t, a, "POST", "/api/uploads", body, want)
		if want == 200 {
			return as[offsetResponse](t, result).ID
		}
		return ""
	}
	cancel := func(fid string) { t.Helper(); f.request(t, a, "DELETE", "/api/uploads/"+fid, nil, 200) }
	reserve(false, 101, 507)
	cancel(reserve(false, 100, 200))
	close(d.release)
	report = f.settledCloud(t, a, 200, 0, 0)
	if report.MaxPlaintext != 144 || report.MaxProfilePlaintext != 144 {
		t.Fatal("verified bytes should leave the staging area reusable")
	}
	reserve(false, 161, 507) // independent chat cap
	reserve(true, 161, 507)  // independent profile cap
	chat := reserve(false, 160, 200)
	report = f.settledCloud(t, a, 360, 0, 160)
	if report.MaxPlaintext != 0 || report.MaxProfilePlaintext != 44 {
		t.Fatal("provider headroom ignored outstanding bytes")
	}
	reserve(true, 61, 507)
	media := reserve(true, 60, 200)
	report = f.settledCloud(t, a, 360, 60, 220)
	if report.MaxPlaintext != 0 || report.MaxProfilePlaintext != 0 || len(report.Pending) != 2 {
		t.Fatal("owner overstated exhausted capacity")
	}
	cancel(chat)
	cancel(media)
	// Physical free space can bind even with unused local and provider quotas.
	free.Store(1122)
	report = f.settledCloud(t, a, 200, 0, 0)
	if report.MaxPlaintext != 106 || report.MaxProfilePlaintext != 106 {
		t.Fatal("physical reserve did not limit cloud staging")
	}
	reserve(true, 123, 507)
	cancel(reserve(true, 122, 200))
	free.Store(10000)
	f.request(t, b, "DELETE", "/api/messages/"+m.ID+"?peer="+a.uid, nil, 200)
	report = f.settledCloud(t, a, 0, 0, 0)
	if report.MaxPlaintext != 284 || report.MaxProfilePlaintext != 144 {
		t.Fatal("remote deletion did not restore capacity")
	}
	d.check(t, nil, nil, 1, 1)
}

func TestCloudRechecksProviderQuotaBeforeTransfer(t *testing.T) {
	cfg, d := mockCloud(t.TempDir(), 200)
	close(d.release)
	f := startFixture(t, cfg)
	a, b, c := f.friends(t)
	f.settledCloud(t, a, 0, 0, 0)
	data := sealedCloudBytes(200)
	fid := f.stageChat(t, a, b.uid, data, len(data))
	// Unrelated storage grew between the browser reservation and publication.
	// There is room to write the object, but only by spending the reserve.
	d.mu.Lock()
	d.usage++
	d.mu.Unlock()
	m := f.publishDM(t, a, b, fid)
	var report cloudStorageView
	reviewWait(t, "quota pause", func() bool {
		report = f.cloudStorage(t, a)
		return !report.Drive.Ready && report.Drive.Problem != ""
	})
	if report.Drive.Pending != 1 || report.Drive.Staged != 200 || report.Drive.Verified != 0 ||
		report.Reserved != 0 || report.MaxPlaintext != 0 || report.MaxProfilePlaintext != 0 {
		t.Fatalf("incorrect paused queue counters %+v", report)
	}
	d.check(t, nil, nil, 0, 0)
	f.request(t, b, "POST", "/api/uploads", obj{"peer": a.uid, "size": 17}, 507)
	f.request(t, c, "GET", "/api/files/"+fid, nil, 404)
	if got := f.request(t, b, "GET", "/api/files/"+fid, nil, 200); !bytes.Equal(got.body, data) || d.readCount() != 0 {
		t.Fatal("quota pause made staged bytes unreadable")
	}
	f.stop()
	d.mu.Lock()
	d.usage--
	d.mu.Unlock()
	f = startFixture(t, cfg)
	report = f.settledCloud(t, a, 200, 0, 0)
	if report.MaxPlaintext != 0 || report.MaxProfilePlaintext != 0 {
		t.Fatal("restart ignored exact provider headroom")
	}
	d.check(t, map[string][]byte{fid: data}, nil, 1, 0)
	f.cloudDownload(t, b, fid, data)
	f.request(t, a, "DELETE", "/api/messages/"+m.ID+"?peer="+b.uid, nil, 200)
	f.settledCloud(t, a, 0, 0, 0)
	d.check(t, nil, nil, 1, 1)
}
