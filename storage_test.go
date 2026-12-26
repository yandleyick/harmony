package main

import "testing"

func TestStorageVisibility(t *testing.T) {
	f := startFixture(t, configuration{storageLimit: 18 << 30})
	f.mockFree(64 << 30)
	a, b, e := f.friends(t)
	const path = "/api/storage"
	f.request(t, actor{}, "GET", path, nil, 401)
	res := as[offsetResponse](t, f.request(t, b, "POST", "/api/uploads", obj{"peer": a.uid, "size": maxFile}, 200))
	f.request(t, a, "POST", "/api/uploads", obj{"peer": b.uid, "size": maxFile}, 507)
	alice := as[obj](t, f.request(t, a, "GET", path, nil, 200))
	bob := as[obj](t, f.request(t, b, "GET", path, nil, 200))
	eve := as[obj](t, f.request(t, e, "GET", path, nil, 200))
	if alice["used"] != float64(maxFile) || alice["limit"] != float64(18<<30) || len(alice["pending"].([]any)) != 0 {
		t.Fatal("owner capacity or reservation privacy")
	}
	if len(bob["pending"].([]any)) != 1 || bob["used"] != nil || bob["limit"] != nil {
		t.Fatal("member storage view")
	}
	if len(eve["pending"].([]any)) != 0 || eve["used"] != nil {
		t.Fatal("third member storage privacy")
	}
	for _, data := range []obj{bob, eve} {
		if data["reserved"] != nil || data["maxPlaintext"] != nil {
			t.Fatal("shared capacity must stay private to the owner")
		}
	}
	if alice["reserved"] != float64(maxFile) || alice["maxPlaintext"] != float64(plaintextCapacity((18<<30)-uint64(maxFile))) {
		t.Fatal("expected largest upload to reflect remaining shared quota")
	}
	f.request(t, b, "DELETE", "/api/uploads/"+res.ID, nil, 200)
	if as[obj](t, f.request(t, a, "GET", path, nil, 200))["used"] != float64(0) {
		t.Fatal("aborted upload not reclaimed")
	}
}

func TestStorageCapacityEstimate(t *testing.T) {
	for size, want := range map[uint64]int64{
		0: 0, 16: 0, 17: 1, uint64(plainChunk) + 15: plainChunk - 1,
		uint64(plainChunk) + 32: plainChunk, uint64(plainChunk) + 33: plainChunk + 1,
		uint64(maxFile) - 1: plainLimit - 1, uint64(maxFile): plainLimit, ^uint64(0): plainLimit,
	} {
		if got := plaintextCapacity(size); got != want {
			t.Fatalf("ciphertext %d, got %d want %d", size, got, want)
		}
	}
	f := startFixture(t, configuration{minFree: 1000})
	free := f.mockFree(1300)
	a, b, _ := f.friends(t)
	checkSize := func(want int) {
		t.Helper()
		info := as[obj](t, f.request(t, a, "GET", "/api/storage", nil, 200))
		if info["maxPlaintext"] != float64(want) {
			t.Fatalf("reported %v bytes, expected %d", info["maxPlaintext"], want)
		}
	}
	checkSize(284)
	up := as[offsetResponse](t, f.request(t, b, "POST", "/api/uploads", obj{"peer": a.uid, "size": 200}, 200))
	checkSize(84)
	f.request(t, b, "PATCH", "/api/uploads/"+up.ID, make([]byte, 80), 200, "Upload-Offset", "0")
	free.Store(1220)
	checkSize(84)
	free.Store(990)
	checkSize(0)
}
