package main

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestUploadBoundsQuotaAndExpiry(t *testing.T) {
	f := startFixture(t, configuration{storageLimit: maxFile})
	f.mockFree(64 << 30)
	a, b, e := f.friends(t)
	create := func(size int64, want int) result {
		return f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": size}, want)
	}
	create(-1, 400)
	create(16, 400)
	create(maxFile+1, 413)
	entry := as[offsetResponse](t, create(maxFile, 200))
	path := "/api/uploads/" + entry.ID
	create(17, 507)
	if entry.Offset != 0 {
		t.Fatal("new upload has nonzero offset")
	}
	if size, err := os.Stat(f.app.filePath(entry.ID)); err != nil || size.Size() != 0 {
		t.Fatal("eager allocation")
	}
	f.request(t, a, "GET", "/api/files/"+entry.ID, nil, 404)
	for _, who := range []actor{b, e} {
		f.request(t, who, "GET", path, nil, 404)
		f.request(t, who, "PATCH", path, []byte("a"), 404, "Upload-Offset", "0")
		f.request(t, who, "DELETE", path, nil, 404)
		f.request(t, who, "POST", "/api/messages", obj{"peer": a.uid, "file": entry.ID, "text": envelope("fake")}, 404)
	}
	f.request(t, a, "POST", "/api/messages", obj{"peer": b.uid, "file": entry.ID, "text": envelope("premature")}, 409)
	f.request(t, a, "PATCH", path, []byte("a"), 400)
	f.request(t, a, "PATCH", path, []byte("a"), 400, "Upload-Offset", "-1")
	f.request(t, a, "PATCH", path, []byte("a"), 409, "Upload-Offset", "1")
	f.request(t, a, "PATCH", path, make([]byte, maxChunk+1), 413, "Upload-Offset", "0")
	f.request(t, a, "PATCH", path, make([]byte, maxChunk), 200, "Upload-Offset", "0")
	f.request(t, a, "PATCH", path, []byte("a"), 409, "Upload-Offset", "0")
	if as[offsetResponse](t, f.request(t, a, "GET", path, nil, 200)).Offset != maxChunk {
		t.Fatal("wrong resume cursor after rejected writes")
	}
	f.request(t, a, "DELETE", path, nil, 200)
	if _, err := os.Stat(f.app.filePath(entry.ID)); !os.IsNotExist(err) {
		t.Fatal("canceled attachment remained on disk")
	}
	old := as[offsetResponse](t, create(maxFile, 200))
	stale := time.Now().Add(-8 * 24 * time.Hour)
	check(t, os.Chtimes(f.app.filePath(old.ID), stale, stale))
	check(t, f.app.prune(time.Now()))
	f.request(t, a, "GET", "/api/uploads/"+old.ID, nil, 404)
	create(maxFile, 200)
}

func TestRestartRollbackConfidentialMetadataAndRange(t *testing.T) {
	cfg := configuration{dir: t.TempDir(), storageLimit: 128}
	f := startFixture(t, cfg)
	a, b, e := f.friends(t)
	salt := as[obj](t, f.request(t, actor{}, "GET", "/api/setup", nil, 200))["authSalt"]
	data := bytes.Repeat([]byte{0x10, 0xf1, 0xa5, 0x11}, 32)
	body := obj{"peer": b.uid, "size": len(data), "name": "private image.jpg", "type": "image/jpeg"}
	info := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", body, 200))
	path := "/api/uploads/" + info.ID
	f.request(t, a, "PATCH", path, data[:64], 200, "Upload-Offset", "0")
	f.stop()
	// Simulate the abrupt loss of the process midway through the next
	// encrypted block. The client must be given the last committed cursor.
	diskPath := f.app.filePath(info.ID)
	file, err := os.OpenFile(diskPath, os.O_WRONLY|os.O_APPEND, 0600)
	check(t, err)
	_, err = file.Write([]byte("incomplete ciphertext"))
	check(t, err)
	check(t, file.Close())
	f = startFixture(t, cfg)
	if status := as[obj](t, f.request(t, actor{}, "GET", "/api/setup", nil, 200)); status["authSalt"] != salt || status["needed"] != false {
		t.Fatal("sign-in salt or ownership changed across a restart at a different origin")
	}
	if got := as[offsetResponse](t, f.request(t, a, "GET", path, nil, 200)); got.Offset != 64 {
		t.Fatal("lost committed offset")
	}
	// Unknown-length chunked body must roll back atomically on overflow.
	f.request(t, a, "PATCH", path, io.LimitReader(bytes.NewReader(make([]byte, 65)), 65), 413, "Upload-Offset", "64")
	if stat, err := os.Stat(diskPath); err != nil || stat.Size() != 64 {
		t.Fatal("oversized chunk not rolled back")
	}
	f.request(t, a, "PATCH", path, data[64:], 200, "Upload-Offset", "64")
	msg := obj{"peer": e.uid, "file": info.ID, "text": envelope("attachment")}
	f.request(t, a, "POST", "/api/messages", msg, 404)
	msg["peer"] = b.uid
	res := f.request(t, a, "POST", "/api/messages", msg, 200)
	if bytes.Contains(res.body, []byte("private image")) || bytes.Contains(res.body, []byte("image/jpeg")) {
		t.Fatal("clear attachment metadata leaked")
	}
	f.request(t, a, "POST", "/api/messages", msg, 404)
	f.request(t, a, "GET", path, nil, 404)
	f.request(t, a, "DELETE", path, nil, 404)
	path = "/api/files/" + info.ID
	f.request(t, e, "GET", path, nil, 404)
	f.request(t, actor{}, "GET", path, nil, 401)
	f.request(t, b, "GET", path, nil, 416, "Range", "bytes=999-")
	f.request(t, b, "GET", path, nil, 416, "Range", "bytes=0-1,100-101")
	dataRes := f.request(t, b, "GET", path, nil, 200)
	if !bytes.Equal(dataRes.body, data) || dataRes.headers.Get("Content-Type") != binaryType || !strings.HasPrefix(dataRes.headers.Get("Content-Disposition"), "attachment;") || dataRes.headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("unsafe or damaged attachment")
	}
	if got := f.request(t, a, "GET", path, nil, 206, "Range", "bytes=62-75"); !bytes.Equal(got.body, data[62:76]) || got.headers.Get("Content-Range") != "bytes 62-75/128" {
		t.Fatal("incorrect cross-chunk range")
	}
	if got := f.request(t, b, "HEAD", path, nil, 200); got.headers.Get("Content-Length") != "128" || len(got.body) != 0 {
		t.Fatal("incorrect HEAD response")
	}
}

func TestConcurrentUploadCursor(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, _ := f.friends(t)
	entry := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 512}, 200))
	path := "/api/uploads/" + entry.ID
	start := make(chan struct{})
	status := make(chan int, 2)
	for n := range 2 {
		go func() {
			req, _ := http.NewRequest("PATCH", f.URL+path, bytes.NewReader(bytes.Repeat([]byte{byte(n)}, 256)))
			req.AddCookie(a.cookie)
			req.Header.Set("Upload-Offset", "0")
			<-start
			res, err := f.Client().Do(req)
			if err != nil {
				status <- 0
				return
			}
			res.Body.Close()
			status <- res.StatusCode
		}()
	}
	close(start)
	one, two := <-status, <-status
	if min(one, two) != 200 || max(one, two) != 409 {
		t.Fatalf("parallel write status %d %d", one, two)
	}
	if as[offsetResponse](t, f.request(t, a, "GET", path, nil, 200)).Offset != 256 {
		t.Fatal("overlapping writes acknowledged")
	}
}
