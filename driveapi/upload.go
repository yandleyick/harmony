package driveapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// All non-final PUT bodies are a multiple of Drive's 256 KiB unit. A
// SectionReader streams each body without allocating a chunk-sized buffer.
const chunkSize int64 = 8 << 20

var errLocal = errors.New("drive: could not read the expected local ciphertext")

func localHash(ctx context.Context, f *os.File, source os.FileInfo, size int64) (string, error) {
	info, err := f.Stat()
	if err != nil || !os.SameFile(source, info) || !info.Mode().IsRegular() || info.Size() != size {
		return "", errLocal
	}
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for left := size; left > 0; {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := io.ReadFull(f, buf[:min(left, int64(len(buf)))])
		if err != nil {
			return "", errLocal
		}
		h.Write(buf[:n])
		left -= int64(n)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// A resumable URI is a secret. Never forward authentication or bytes to a
// redirect, alternate origin, userinfo URL or a different API resource.
func trustedSession(location string) bool {
	u, err := url.Parse(location)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawPath != "" || u.Opaque != "" ||
		u.Scheme+"://"+u.Host+u.Path != uploadURL {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	return err == nil && query.Get("uploadType") == "resumable" && query.Get("upload_id") != ""
}

func (c *Client) initiate(ctx context.Context, info metadata, size int64) (string, error) {
	body, err := json.Marshal(info)
	if err != nil {
		return "", errInvalid
	}
	headers := map[string]string{
		"Content-Type":            "application/json; charset=UTF-8",
		"X-Upload-Content-Type":   blobType,
		"X-Upload-Content-Length": strconv.FormatInt(size, 10),
	}
	var session string
	err = retry(ctx, func() error {
		attempt, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		resp, err := c.send(attempt, "POST", uploadURL+"?uploadType=resumable&fields=id", bytes.NewReader(body), int64(len(body)), headers)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || len(resp.Header.Values("Location")) != 1 {
			return errResponse
		}
		session = resp.Header.Get("Location")
		if !trustedSession(session) {
			return errUnsafe
		}
		return nil
	})
	return session, err
}

func acknowledged(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	tail, ok := strings.CutPrefix(value, "bytes=0-")
	end, err := strconv.ParseUint(tail, 10, 63)
	if !ok || err != nil || int64(end)+1 <= 0 {
		return 0, errResponse
	}
	return int64(end) + 1, nil
}

func (c *Client) transfer(ctx context.Context, session string, f *os.File, size int64) error {
	for off := int64(0); off < size; {
		end := off + min(chunkSize, size-off)
		probe := false
		err := retry(ctx, func() error {
			attempt, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			var body io.Reader
			var n int64
			headers := map[string]string{"Content-Type": blobType, "Content-Range": fmt.Sprintf("bytes */%d", size)}
			if !probe {
				n = end - off
				body = io.NewSectionReader(f, off, n)
				headers["Content-Range"] = fmt.Sprintf("bytes %d-%d/%d", off, end-1, size)
			}
			resp, err := c.send(attempt, "PUT", session, body, n, headers)
			if err != nil {
				// The server may have received an arbitrary prefix, even
				// the whole file. Query its cursor before retrying bytes.
				probe = true
				return err
			}
			defer resp.Body.Close()
			switch resp.StatusCode {
			case 200, 201:
				if end != size {
					return errResponse
				}
				off = size
			case 308:
				if len(resp.Header.Values("Range")) > 1 {
					return errResponse
				}
				next, err := acknowledged(resp.Header.Get("Range"))
				if err != nil || next < off || next > end || next >= size {
					return errResponse
				}
				if next == off {
					probe = false
					return errNetwork
				}
				off = next
			default:
				return errResponse
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) verify(ctx context.Context, info metadata, size int64) error {
	f, err := c.lookup(ctx, info.ID)
	if err != nil {
		return err
	}
	o, err := f.blob()
	if err != nil {
		return err
	}
	if !f.in(info.Parents[0]) || o.Name != info.Name || o.Size != size || o.SHA256 != info.AppProperties["harmonySHA256"] {
		return errIntegrity
	}
	return nil
}

// Put uploads a nonempty, already encrypted file to a private Harmony folder.
// Persist the generated ID before calling. Retrying that ID verifies existing
// content instead of replacing it. The source must remain immutable.
func (c *Client) Put(ctx context.Context, id, parent, name, path string, size int64) (string, error) {
	return c.put(ctx, id, parent, name, path, size, true)
}

// Verify performs Put's local checksum and remote metadata checks without
// ever starting an upload. It is safe to use without reserving more quota.
func (c *Client) Verify(ctx context.Context, id, parent, name, path string, size int64) (string, error) {
	return c.put(ctx, id, parent, name, path, size, false)
}

func (c *Client) put(ctx context.Context, id, parent, name, path string, size int64, create bool) (string, error) {
	if !validID(id) || !validID(parent) || id == parent || !validName(name) || size <= 0 {
		return "", errInvalid
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	source, err := os.Lstat(path)
	if err != nil || !source.Mode().IsRegular() || source.Size() != size {
		return "", errLocal
	}
	if err := c.checkFolder(ctx, parent); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errLocal
	}
	defer f.Close()
	sha, err := localHash(ctx, f, source, size)
	if err != nil {
		return "", err
	}
	info := createInfo(id, parent, name, sha)
	for session := 0; session < 2; session++ {
		if err = c.verify(ctx, info, size); err == nil {
			return sha, nil
		}
		if !create || err != ErrNotFound {
			return "", err
		}
		uri, err := c.initiate(ctx, info, size)
		if err == nil {
			err = c.transfer(ctx, uri, f, size)
			if err == ErrNotFound && session == 0 {
				// Expired resumable session. Recheck the ID before restart.
				continue
			}
		}
		if err != nil && err != errConflict {
			return "", err
		}
		// Never trust a successful PUT or a conflict alone. Check the
		// independently authenticated files.get metadata and Drive hash.
		if err = c.verify(ctx, info, size); err != nil {
			return "", err
		}
		return sha, nil
	}
	return "", errResponse
}
