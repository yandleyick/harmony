package main

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Most boundary tests only reserve bytes. Keep them runnable on small CI
// volumes without weakening the real filesystem checks in the full transfer.
func (f *fixture) mockFree(bytes uint64) *atomic.Uint64 {
	amount := new(atomic.Uint64)
	amount.Store(bytes)
	f.app.disk.available = func(dir string) (uint64, error) {
		if dir != filepath.Join(f.app.dir, "files") {
			return 0, errors.New("wrong volume")
		}
		return amount.Load(), nil
	}
	return amount
}

func Test16GiBLimitAndFilesystemQuota(t *testing.T) {
	const gib = uint64(1 << 30)
	if plainLimit != 16<<30 || maxFile != (16<<30)+65536 {
		t.Fatal("16 GiB must leave room for all 4,096 authentication tags")
	}
	if n, err := freeDiskBytes(t.TempDir()); err != nil || n == 0 {
		t.Fatalf("physical space probe failed %d, %v", n, err)
	}
	f := startFixture(t, configuration{storageLimit: 18 << 30, minFree: 5 * gib})
	a, b, _ := f.friends(t)
	free := f.mockFree(23 * gib)
	reserve := func(amount int64, want int) result {
		return f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": amount}, want)
	}
	reserve(maxFile+1, 413)
	free.Store(5*gib + uint64(maxFile) - 1)
	reserve(maxFile, 507)
	f.expectUsed(t, a, 0)
	free.Store(23 * gib)
	first := as[offsetResponse](t, reserve(maxFile, 200))
	reserve((18<<30)-maxFile+1, 507)
	reserve((18<<30)-maxFile, 200)
	f.expectUsed(t, a, 18<<30)
	f.request(t, a, "DELETE", "/api/uploads/"+first.ID, nil, 200)
	f.expectUsed(t, a, (18<<30)-maxFile)
}

func TestFreeSpaceTracksOutstandingBytesAndConcurrentWrites(t *testing.T) {
	f := startFixture(t, configuration{minFree: 1000})
	a, b, e := f.friends(t)
	free := f.mockFree(1300)
	first := as[offsetResponse](t, f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 200}, 200))
	path := "/api/uploads/" + first.ID
	f.request(t, e, "POST", "/api/uploads", obj{"profile": "avatar", "size": 101}, 507)
	f.request(t, a, "PATCH", path, make([]byte, 80), 200, "Upload-Offset", "0")
	free.Store(1220)
	// 80 committed bytes are already reflected in physical usage. Reserve
	// the exact remainder across a DM and a different member's profile.
	f.request(t, e, "POST", "/api/uploads", obj{"profile": "avatar", "size": 101}, 507)
	f.request(t, e, "POST", "/api/uploads", obj{"profile": "avatar", "size": 100}, 200)
	f.expectUsed(t, a, 300)
	free.Store(1019)
	f.request(t, a, "PATCH", path, make([]byte, 20), 507, "Upload-Offset", "80")
	if got := as[offsetResponse](t, f.request(t, a, "GET", path, nil, 200)).Offset; got != 80 {
		t.Fatal("failed disk check advanced cursor")
	}
	free.Store(1020)
	release, err := f.app.beginChunk(1)
	check(t, err)
	f.request(t, a, "PATCH", path, make([]byte, 20), 507, "Upload-Offset", "80")
	release()
	f.request(t, a, "PATCH", path, make([]byte, 20), 200, "Upload-Offset", "80")
	free.Store(1000)
	f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 17}, 507)
	free.Store(math.MaxUint64)
	if f.app.checkSpace(math.MaxUint64, 1) == nil {
		t.Fatal("overflow bypassed reserve")
	}
	f.app.disk.available = func(string) (uint64, error) { return 0, errors.New("volume unavailable") }
	f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": 17}, 503)
	f.request(t, a, "PATCH", path, make([]byte, 20), 503, "Upload-Offset", "100")
	f.request(t, a, "DELETE", path, nil, 200)
	f.expectUsed(t, a, 100)
}

func TestInstallAssetsAndCSP(t *testing.T) {
	f := startFixture(t, configuration{})
	if !strings.Contains(f.request(t, actor{}, "GET", "/", nil, 200).headers.Get("Content-Security-Policy"), "manifest-src 'self'") {
		t.Fatal("same-origin installation metadata blocked")
	}
	for path, want := range map[string]string{"/manifest.webmanifest": "application/manifest+json", "/icon-192.png": "image/png", "/icon-512.png": "image/png"} {
		got := f.request(t, actor{}, "GET", path, nil, 200)
		if got.headers.Get("Content-Type") != want || len(got.body) == 0 {
			t.Fatalf("bad response for %s", path)
		}
	}
}
