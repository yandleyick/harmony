package driveapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const sessionURL = uploadURL + "?uploadType=resumable&upload_id=private-test-session"

func TestUploadResumeLostResponseAndIdempotency(t *testing.T) {
	data := bytes.Repeat([]byte("mock-ciphertext"), int((chunkSize+600000)/15))
	size := int64(len(data))
	path := filepath.Join(t.TempDir(), "cipher.bin")
	check(t, os.WriteFile(path, data, 0600))
	const id = "pre-generated"
	const name = "archive.age"
	want := digest(data)
	var mu sync.Mutex
	var started, chunks, probes int
	var offset int64
	var info metadata
	var uploaded object
	sum := sha256.New()
	c := drive(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /drive/v3/files/folder":
			reply(w, folder())
		case "GET /drive/v3/files/" + id:
			if uploaded == nil {
				w.WriteHeader(404)
				return
			}
			reply(w, uploaded)
		case "POST /upload/drive/v3/files":
			started++
			if r.URL.Query().Get("uploadType") != "resumable" ||
				r.Header.Get("X-Upload-Content-Type") != blobType ||
				r.Header.Get("X-Upload-Content-Length") != strconv.FormatInt(size, 10) ||
				json.NewDecoder(r.Body).Decode(&info) != nil || info.ID != id || info.Name != name ||
				info.MimeType != blobType || len(info.Parents) != 1 || info.Parents[0] != "folder" ||
				info.AppProperties["harmonySHA256"] != want {
				t.Error("incorrect resumable metadata")
			}
			w.Header().Set("Location", sessionURL)
			w.WriteHeader(200)
		case "PUT /upload/drive/v3/files":
			if r.URL.Query().Get("upload_id") != "private-test-session" {
				t.Error("lost session url")
			}
			if r.ContentLength == 0 {
				probes++
				if r.Header.Get("Content-Range") != fmt.Sprintf("bytes */%d", size) {
					t.Error("invalid status probe")
				}
				if uploaded != nil {
					reply(w, object{"id": id})
					return
				}
				w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", offset-1))
				w.WriteHeader(308)
				return
			}
			chunks++
			n := min(size-offset, chunkSize)
			if r.ContentLength != n || r.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, offset+n-1, size) ||
				(offset+n < size && n%(256<<10) != 0) {
				t.Error("range or chunk alignment was incorrect")
				w.WriteHeader(400)
				return
			}
			if chunks == 1 {
				// The first transfer persisted a non-aligned prefix before
				// the backend reported a transient error.
				n = 262144 + 17
			}
			if copied, err := io.CopyN(sum, r.Body, n); err != nil || copied != n {
				t.Error("incomplete body")
			}
			offset += n
			if chunks == 1 {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(503)
				return
			}
			if offset < size {
				w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", offset-1))
				w.WriteHeader(308)
				return
			}
			uploaded = record(info, size)
			uploaded["sha256Checksum"] = hex.EncodeToString(sum.Sum(nil))
			// Simulate a committed file with the final response lost on
			// the wire. The next request must be a probe, not a replay.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		default:
			t.Error("unexpected API operation")
			w.WriteHeader(400)
		}
	})
	if _, err := c.Verify(t.Context(), id, "folder", name, path, size); err != ErrNotFound {
		t.Fatal("read-only verification did not preserve the missing object")
	}
	for range 2 {
		got, err := c.Put(t.Context(), id, "folder", name, path, size)
		check(t, err)
		if got != want {
			t.Fatal("wrong checksum after recovery")
		}
	}
	mu.Lock()
	if started != 1 || chunks != 3 || probes != 2 || offset != size {
		t.Errorf("start %d chunks %d probes %d bytes %d", started, chunks, probes, offset)
	}
	mu.Unlock()
	if got, err := c.Verify(t.Context(), id, "folder", name, path, size); err != nil || got != want {
		t.Fatal("read-only verification of a committed upload failed")
	}
	if _, err := c.Put(t.Context(), id, "folder", "wrong-name", path, size); err != errIntegrity {
		t.Fatal("wrong name accepted")
	}
	if _, err := c.Put(t.Context(), id, "folder", name, path, size+1); err != errLocal {
		t.Fatal("wrong source size accepted")
	}
	data[0] ^= 1
	check(t, os.WriteFile(path, data, 0600))
	if _, err := c.Verify(t.Context(), id, "folder", name, path, size); err != errIntegrity {
		t.Fatal("verification ignored local checksum")
	}
	if _, err := c.Put(t.Context(), id, "folder", name, path, size); err != errIntegrity {
		t.Fatal("overwrote an existing object")
	}
}

func TestRestartExpiredSessionAndVerifyConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cipher.bin")
	check(t, os.WriteFile(path, []byte("abc"), 0600))
	var mu sync.Mutex
	starts := 0
	c := drive(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /drive/v3/files/folder":
			reply(w, folder())
		case "GET /drive/v3/files/file":
			if starts < 2 {
				w.WriteHeader(404)
				return
			}
			reply(w, blob("file"))
		case "POST /upload/drive/v3/files":
			starts++
			if starts == 2 {
				w.WriteHeader(409)
				return
			}
			w.Header().Set("Location", sessionURL)
		case "PUT /upload/drive/v3/files":
			w.WriteHeader(404)
		default:
			t.Error("unexpected API request")
			w.WriteHeader(400)
		}
	})
	out, err := c.Put(t.Context(), "file", "folder", "ciphertext.bin", path, 3)
	check(t, err)
	if out != digest([]byte("abc")) {
		t.Fatal("conflict was not reconciled")
	}
}

func TestRejectUntrustedSessionAndBadCursor(t *testing.T) {
	if !trustedSession(sessionURL) {
		t.Fatal("rejected API session")
	}
	for _, bad := range []string{
		strings.Replace(sessionURL, "https:", "http:", 1),
		strings.Replace(sessionURL, "www.googleapis.com", "other.invalid", 1),
		strings.Replace(sessionURL, "www.googleapis.com", "a@www.googleapis.com", 1),
		strings.Replace(sessionURL, "files", "files/../files", 1),
		uploadURL + "?uploadType=resumable", sessionURL + "#fragment",
	} {
		if trustedSession(bad) {
			t.Fatal("accepted unexpected upload target")
		}
	}
	path := filepath.Join(t.TempDir(), "data.bin")
	check(t, os.WriteFile(path, []byte("abc"), 0600))
	for _, tc := range []struct {
		location, cursor string
		want             error
	}{
		{"https://other.invalid/private-test-session", "", errUnsafe},
		{sessionURL, "bytes=5-7", errResponse},
		{sessionURL, "bytes=0-10", errResponse},
		{sessionURL, "bytes=0-9223372036854775807", errResponse},
	} {
		c := drive(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /drive/v3/files/folder":
				reply(w, folder())
			case "GET /drive/v3/files/file":
				w.WriteHeader(404)
			case "POST /upload/drive/v3/files":
				w.Header().Set("Location", tc.location)
			case "PUT /upload/drive/v3/files":
				w.Header().Set("Range", tc.cursor)
				w.WriteHeader(308)
			default:
				t.Error("unexpected request")
				w.WriteHeader(400)
			}
		})
		if _, err := c.Put(t.Context(), "file", "folder", "ciphertext.bin", path, 3); err != tc.want || strings.Contains(err.Error(), "private-test-session") {
			t.Fatalf("untrusted response: %v", err)
		}
	}
}
