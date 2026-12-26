package driveapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func digest(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
func record(m metadata, size int64) object {
	return object{"id": m.ID, "name": m.Name, "parents": m.Parents, "mimeType": m.MimeType,
		"appProperties": m.AppProperties, "ownedByMe": true, "isAppAuthorized": true, "shared": false, "trashed": false,
		"sha256Checksum": m.AppProperties["harmonySHA256"], "size": strconv.FormatInt(size, 10), "createdTime": "2026-12-01T01:02:03.123Z"}
}
func blob(id string) object {
	return record(createInfo(id, "folder", "ciphertext.bin", digest([]byte("abc"))), 3)
}
func folder() object { return record(createInfo("folder", "root", "Harmony", ""), 0) }

func TestFolderCreationAndLookup(t *testing.T) {
	const name = "Test's \\ Folder"
	var mu sync.Mutex
	var stored object
	var created int
	c := drive(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /drive/v3/files":
			q := r.URL.Query().Get("q")
			if !strings.Contains(q, `name='Test\'s \\ Folder'`) || !strings.Contains(q, "'root' in parents") {
				t.Error("unsafe folder query")
			}
			files := []object{}
			if stored != nil {
				files = append(files, stored)
			}
			reply(w, object{"files": files})
		case "GET /drive/v3/files/generateIds":
			reply(w, object{"ids": []string{"new-folder"}})
		case "POST /drive/v3/files":
			var m metadata
			if json.NewDecoder(r.Body).Decode(&m) != nil || m.ID != "new-folder" || m.Name != name || m.MimeType != folderType || m.Parents[0] != "root" {
				t.Error("wrong folder metadata")
			}
			created++
			stored = record(m, 0)
			stored["parents"] = []string{"concrete-root-id"}
			reply(w, object{"id": m.ID})
		case "GET /drive/v3/files/new-folder":
			reply(w, stored)
		default:
			t.Error("unexpected folder request")
			w.WriteHeader(400)
		}
	})
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if id, err := c.Folder(t.Context(), "", name); id != "new-folder" || err != nil {
				t.Errorf("folder creation: %v", err)
			}
		})
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if created != 1 {
		t.Fatal("duplicate private folder")
	}
}

func TestPrivatePaginatedListingAndDeletion(t *testing.T) {
	var deletes atomic.Int32
	c := drive(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v3/files/folder":
			reply(w, folder())
		case "/drive/v3/files/user":
			m := folder()
			delete(m, "appProperties")
			reply(w, m)
		case "/drive/v3/files":
			if !strings.Contains(r.URL.Query().Get("q"), "'folder' in parents") {
				t.Error("unscoped list")
			}
			switch r.URL.Query().Get("pageToken") {
			case "":
				rows := []object{blob("first"), folder()}
				for key, v := range (object{"shared": true, "ownedByMe": false, "trashed": true, "isAppAuthorized": false,
					"parents": []string{"other"}, "mimeType": "text/plain", "appProperties": map[string]string{}, "driveId": "other"}) {
					m := blob(key)
					m[key] = v
					rows = append(rows, m)
				}
				reply(w, object{"files": rows, "nextPageToken": "2+/?"})
			case "2+/?":
				reply(w, object{"files": []object{blob("first"), blob("second")}})
			default:
				t.Error("wrong page token")
				w.WriteHeader(400)
			}
		default:
			id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
			if r.Method == "DELETE" {
				if id != "first" {
					t.Error("deleted an untrusted object")
				}
				deletes.Add(1)
				w.WriteHeader(204)
				return
			}
			m := blob(id)
			switch id {
			case "first":
				if deletes.Load() > 0 {
					w.WriteHeader(404)
					return
				}
			case "shared":
				m["shared"] = true
			case "replaced":
				m["sha256Checksum"] = digest([]byte("xyz"))
			case "unowned":
				m["ownedByMe"] = false
			case "foreign":
				delete(m, "appProperties")
			case "copied":
				m["appProperties"].(map[string]string)["harmonyId"] = "original"
			default:
				t.Error("unexpected file")
				w.WriteHeader(400)
				return
			}
			reply(w, m)
		}
	})
	ctx := t.Context()
	list, err := c.List(ctx, "folder")
	check(t, err)
	if len(list) != 2 || list[0].ID != "first" || list[1].ID != "second" || list[1].Size != 3 ||
		list[0].SHA256 != digest([]byte("abc")) || list[0].Created.Year() != 2026 {
		t.Fatal("incorrect private listing")
	}
	for _, parent := range []string{"root", "", "../folder", "shared", "foreign", "first", "user"} {
		if _, err := c.List(ctx, parent); err == nil {
			t.Fatal("invalid parent accepted")
		}
	}
	for _, id := range []string{"folder", "shared", "replaced", "unowned", "foreign", "copied", "", "root", "../first"} {
		if c.Delete(ctx, id) == nil {
			t.Fatal("deleted invalid id")
		}
		if _, err := c.Get(ctx, id, 0, 1); err == nil {
			t.Fatal("read invalid id")
		}
	}
	check(t, c.Delete(ctx, "first"))
	check(t, c.Delete(ctx, "first"))
	if deletes.Load() != 1 {
		t.Fatal("delete was not idempotent")
	}
	if _, _, err := c.Stat(ctx, "first"); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing object not reported")
	}
}

func TestListNeverReturnsPartialResults(t *testing.T) {
	for _, incomplete := range []bool{true, false} {
		c := drive(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/folder") {
				reply(w, folder())
				return
			}
			reply(w, object{"files": []object{blob("first")}, "nextPageToken": "stuck", "incompleteSearch": incomplete})
		})
		if list, err := c.List(t.Context(), "folder"); err == nil || list != nil {
			t.Fatal("partial or looping result accepted")
		}
	}
}

func TestExactRanges(t *testing.T) {
	const size int64 = 16<<30 + 65536
	want := fmt.Sprintf("bytes %d-%d/%d", size-3, size-1, size)
	for _, tc := range []struct {
		name                         string
		status                       int
		contentRange, encoding, body string
		chunked, ok                  bool
	}{
		{"correct", 206, want, "", "abc", false, true},
		{"chunked", 206, want, "", "abc", true, true},
		{"ignored", 200, want, "", "abc", false, false},
		{"offset", 206, "bytes 0-2/3", "", "abc", false, false},
		{"unknown size", 206, strings.Split(want, "/")[0] + "/*", "", "abc", false, false},
		{"encoded", 206, want, "gzip", "abc", false, false},
		{"length", 206, want, "", "a", false, false},
		{"short", 206, want, "", "ab", true, false},
		{"overrun", 206, want, "", "abcd", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := drive(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("alt") != "media" {
					m := blob("file")
					m["size"] = strconv.FormatInt(size, 10)
					reply(w, m)
					return
				}
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-%d", size-3, size-1) || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("wrong range request")
				}
				w.Header().Set("Content-Range", tc.contentRange)
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				w.WriteHeader(tc.status)
				if tc.chunked {
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, tc.body)
			})
			stream, err := c.Get(t.Context(), "file", size-3, 3)
			var data []byte
			if err == nil {
				defer stream.Close()
				data, err = io.ReadAll(stream)
			}
			if (err == nil) != tc.ok || len(data) > 3 || (tc.ok && string(data) != "abc") {
				t.Fatalf("range check: %q, %v", data, err)
			}
			if tc.name == "short" && err != io.ErrUnexpectedEOF {
				t.Fatal("missing short read error")
			}
			if tc.ok {
				for _, bounds := range [][2]int64{{size, 1}, {-1, 1}, {3, 0}, {3, math.MaxInt64}} {
					if _, err = c.Get(t.Context(), "file", bounds[0], bounds[1]); err != errInvalid {
						t.Fatal("range overflow")
					}
				}
			}
		})
	}
}
