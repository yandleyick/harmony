package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"testing"

	"golang.org/x/crypto/nacl/secretbox"
)

// Opt in with HARMONY_TEST_16G=1 or HARMONY_TEST_10G=1. The larger run uses
// 16 GiB + 65,536 bytes under the Go temporary test directory. Both run on
// loopback with one encrypted on-disk copy and bounded-memory clients.
// A smaller run checks the same protocol, including a partial final chunk.
func TestEncryptedFileRoundTrip(t *testing.T) {
	size := 2*plainChunk + 173
	if os.Getenv("HARMONY_TEST_16G") == "1" {
		size = 16 << 30
	} else if os.Getenv("HARMONY_TEST_10G") == "1" {
		size = 10 << 30
	}
	encryptedFileTrial(t, size, false)
}

// HARMONY_TEST_GROUP_16G=1 runs the group transfer separately. Both the
// attachment lease and the per-recipient access checks run on the real API.
func TestEncryptedGroupFileRoundTrip(t *testing.T) {
	size := 2*plainChunk + 173
	if os.Getenv("HARMONY_TEST_GROUP_16G") == "1" {
		size = 16 << 30
	}
	encryptedFileTrial(t, size, true)
}

func encryptedFileTrial(t *testing.T, size int64, group bool) {
	t.Helper()
	cipherSize := size + ((size+plainChunk-1)/plainChunk)*secretbox.Overhead
	cfg := configuration{storageLimit: cipherSize}
	if size >= 10<<30 {
		cfg.minFree = 5 << 30
	}
	f := startFixture(t, cfg)
	t.Logf("loopback transfer: %d plaintext bytes, %d ciphertext bytes, %d chunks", size, cipherSize, (size+plainChunk-1)/plainChunk)
	a, b, e := f.friends(t)
	peer, text := b.uid, envelope("test")
	var additionalReaders []actor
	if group {
		d := f.join(t, "Dana", f.invite(t, a))
		j := f.join(t, "Jordan", f.invite(t, a))
		additionalReaders = []actor{d, j}
		room := f.chatGroup(t, a, b, d, j)
		peer = room.ID
		text = testGroupEnvelope(room.ActiveMembers, "file")
	}
	path := "/api/uploads"
	info := as[offsetResponse](t, f.request(t, a, "POST", path, obj{"peer": peer, "size": cipherSize}, 200))
	if group {
		f.request(t, b, "POST", path, obj{"peer": peer, "size": 100}, 409)
	}
	path += "/" + info.ID
	var key [32]byte
	var nonce [24]byte
	rand.Read(key[:])
	rand.Read(nonce[:16])
	before := sha256.New()
	plain := make([]byte, plainChunk)
	rand.Read(plain)
	buf := make([]byte, 0, plainChunk+secretbox.Overhead)
	var offset int64
	for pos := int64(0); pos < size; pos += plainChunk {
		i := uint64(pos / plainChunk)
		binary.LittleEndian.PutUint64(nonce[16:], i)
		binary.LittleEndian.PutUint64(plain, i)
		block := plain[:min(plainChunk, size-pos)]
		before.Write(block)
		ciphertext := secretbox.Seal(buf[:0], block, &nonce, &key)
		result := f.request(t, a, "PATCH", path, ciphertext, 200, "Upload-Offset", strconv.FormatInt(offset, 10), "Content-Type", binaryType)
		offset += int64(len(ciphertext))
		if got := as[offsetResponse](t, result); got.Offset != offset {
			t.Fatalf("incorrect resume offset %d, expected %d", got.Offset, offset)
		}
		if (pos+plainChunk)%(1<<30) == 0 {
			t.Logf("uploaded %d GiB", (pos+plainChunk)>>30)
		}
		if pos == plainChunk || pos == 5<<30 || pos == 10<<30 || pos == 15<<30 {
			if as[offsetResponse](t, f.request(t, a, "GET", path, nil, 200)).Offset != offset {
				t.Fatal("incorrect offset on resume")
			}
		}
	}
	if offset != cipherSize {
		t.Fatal("incorrect encrypted size")
	}
	sent := as[message](t, f.request(t, a, "POST", "/api/messages", obj{"peer": peer, "text": text, "file": info.ID}, 200))
	if sent.File == nil || sent.File.Size != cipherSize || sent.File.Name != "encrypted.bin" || sent.File.Type != binaryType {
		t.Fatal("unexpected file metadata")
	}
	download := "/api/files/" + info.ID
	for _, reader := range additionalReaders {
		if f.chat(t, reader, peer).UploadBy != "" {
			t.Fatal("published group file retained lease")
		}
		f.request(t, reader, "GET", download, nil, 206, "Range", "bytes=0-31")
	}
	f.request(t, e, "GET", download, nil, 404, "Range", "bytes=0-0")
	f.request(t, actor{}, "GET", download, nil, 401, "Range", "bytes=0-0")
	rangeResp := f.request(t, b, "GET", download, nil, 206, "Range", fmt.Sprintf("bytes=%d-", cipherSize-32))
	if len(rangeResp.body) != 32 || rangeResp.headers.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", cipherSize-32, cipherSize-1, cipherSize) {
		t.Fatal("incorrect range at end of file")
	}
	req, err := http.NewRequest("GET", f.URL+download, nil)
	check(t, err)
	req.AddCookie(b.cookie)
	resp, err := f.Client().Do(req)
	check(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != cipherSize {
		t.Fatalf("download status %d length %d", resp.StatusCode, resp.ContentLength)
	}
	after := sha256.New()
	for pos := int64(0); pos < size; pos += plainChunk {
		binary.LittleEndian.PutUint64(nonce[16:], uint64(pos/plainChunk))
		ciphertext := buf[:min(plainChunk, size-pos)+secretbox.Overhead]
		_, err := io.ReadFull(resp.Body, ciphertext)
		check(t, err)
		block, ok := secretbox.Open(plain[:0], ciphertext, &nonce, &key)
		if !ok {
			t.Fatalf("failed authentication at %d", pos)
		}
		after.Write(block)
	}
	var extra [1]byte
	if n, err := resp.Body.Read(extra[:]); n != 0 || err != io.EOF {
		t.Fatal("trailing data")
	}
	check(t, resp.Body.Close())
	if !bytes.Equal(before.Sum(nil), after.Sum(nil)) {
		t.Fatal("full plaintext SHA-256 mismatch")
	}
	t.Logf("verified %d original bytes, %d encrypted bytes, SHA-256 %x", size, cipherSize, after.Sum(nil))
	f.request(t, a, "DELETE", "/api/messages/"+sent.ID+"?peer="+peer, nil, 200)
	f.request(t, b, "GET", download, nil, 404, "Range", "bytes=0-0")
	if _, err := os.Stat(f.app.filePath(info.ID)); !os.IsNotExist(err) {
		t.Fatal("ciphertext still on disk")
	}
	// A full reservation must succeed again after the author deletes the file.
	f.request(t, a, "POST", "/api/uploads", obj{"peer": peer, "size": cipherSize}, 200)
}
