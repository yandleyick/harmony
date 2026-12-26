package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Each browser authenticates a small block at a time. Reuse an upstream
// range stream for consecutive blocks without materializing it in memory.
// Every HTTP request still goes through the normal membership and ACL checks.
type driveStream struct {
	uid, fid  string
	next, end int64
	body      io.ReadCloser
	ctx       context.Context
	cancel    context.CancelFunc
	timer     *time.Timer
}
type driveStreams struct {
	mu     sync.Mutex
	idle   map[*driveStream]bool
	closed bool
	active int
}

func (d *driveStream) finish() { d.cancel(); _ = d.body.Close() }
func (pool *driveStreams) invalidate(fid string) {
	pool.mu.Lock()
	if fid == "" {
		pool.closed = true
	}
	var retired []*driveStream
	for d := range pool.idle {
		if fid == "" || d.fid == fid {
			delete(pool.idle, d)
			d.timer.Stop()
			retired = append(retired, d)
		}
	}
	pool.mu.Unlock()
	for _, d := range retired {
		d.finish()
	}
}
func (pool *driveStreams) close() { pool.invalidate("") }

func (pool *driveStreams) take(uid, fid string, off, count int64) (*driveStream, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.closed || pool.active >= 16 {
		return nil, problem(503, "Storage is busy. Please try again.")
	}
	pool.active++
	for d := range pool.idle {
		if d.uid == uid && d.fid == fid && d.next == off && d.end-off >= count {
			delete(pool.idle, d)
			if d.timer.Stop() && (d.ctx == nil || d.ctx.Err() == nil) {
				return d, nil
			}
			d.finish()
		}
	}
	return nil, nil
}
func (pool *driveStreams) release(d *driveStream, keep bool) {
	pool.mu.Lock()
	pool.active--
	if keep && !pool.closed && len(pool.idle) < 8 {
		if pool.idle == nil {
			pool.idle = make(map[*driveStream]bool)
		}
		pool.idle[d] = true
		d.timer = time.AfterFunc(4*time.Second, func() {
			pool.mu.Lock()
			discard := pool.idle[d]
			delete(pool.idle, d)
			pool.mu.Unlock()
			if discard {
				d.finish()
			}
		})
		pool.mu.Unlock()
		return
	}
	pool.mu.Unlock()
	if d != nil {
		d.finish()
	}
}
func cloudRange(header string, size int64) (start, length int64, ok bool) {
	if size <= 0 {
		return
	}
	if header == "" {
		return 0, size, true
	}
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	lo, hi, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, false
	}
	number := func(s string) (int64, bool) {
		n, err := strconv.ParseUint(s, 10, 63)
		return int64(n), err == nil
	}
	if lo == "" {
		n, valid := number(hi)
		if !valid || n == 0 {
			return 0, 0, false
		}
		return size - min(n, size), min(n, size), true
	}
	a, valid := number(lo)
	if !valid || a >= size {
		return 0, 0, false
	}
	if hi == "" {
		return a, size - a, true
	}
	b, valid := number(hi)
	if !valid || b < a {
		return 0, 0, false
	}
	return a, min(size-1, b) - a + 1, true
}
func (s *server) downloadCloud(w http.ResponseWriter, r *http.Request, uid string, f fileEntry) error {
	fid, n := f.File.ID, f.File.Size
	var ref driveRef
	err := s.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(files)).Get([]byte(fid)) == nil {
			return missing
		}
		var err error
		ref, err = get[driveRef](tx, driveLocations, fid)
		return err
	})
	if err != nil {
		return err
	}
	if !validBackupRef(ref) {
		return missing
	}
	h := w.Header()
	tag := strconv.Quote(fid)
	h.Set("ETag", tag)
	h.Set("Accept-Ranges", "bytes")
	if val := r.Header.Get("If-None-Match"); val == tag || val == "*" {
		w.WriteHeader(304)
		return nil
	}
	bounds := r.Header.Get("Range")
	if cond := r.Header.Get("If-Range"); cond != "" && cond != tag {
		bounds = ""
	}
	start, length, ok := cloudRange(bounds, n)
	if !ok || len(r.Header.Values("Range")) > 1 {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", n))
		return problem(416, "Request one valid file range.")
	}
	var d *driveStream
	var detach func() bool
	keep := false
	if r.Method != "HEAD" {
		root := s.ctx
		if s.sharedQuotaFile != "" {
			q := s.shared()
			if q.Blocked {
				return problem(http.StatusLocked, q.reason())
			}
			root = q.flow
		}
		pool := &s.workers.streams
		d, err = pool.take(uid, fid, start, length)
		if err != nil {
			return err
		}
		defer func() { pool.release(d, keep) }()
		if d == nil {
			count := length
			if length == plainChunk+16 && start%length == 0 {
				count = min(n-start, length*16)
			}
			ctx, cancel := context.WithTimeout(root, 15*time.Minute)
			if count > 256<<20 {
				cancel()
				ctx, cancel = context.WithTimeout(root, 6*time.Hour)
			}
			detach = context.AfterFunc(r.Context(), cancel)
			body, err := s.cloud.store.Get(ctx, ref.ID, start, count)
			if err != nil {
				detach()
				cancel()
				return problem(503, "Encrypted file storage is temporarily unavailable.")
			}
			d = &driveStream{uid: uid, fid: fid, next: start, end: start + count, body: body, ctx: ctx, cancel: cancel}
		} else {
			detach = context.AfterFunc(r.Context(), d.cancel)
		}
	}
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	h.Set("Content-Disposition", "attachment; filename=encrypted.bin")
	h.Set("Content-Type", binaryType)
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	if bounds != "" {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, n))
		w.WriteHeader(206)
	} else {
		w.WriteHeader(200)
	}
	if d != nil {
		sent, err := io.CopyN(w, d.body, length)
		d.next += sent
		keep = detach() && err == nil && sent == length && d.next < d.end
		if err != nil && r.Context().Err() == nil {
			panic(http.ErrAbortHandler)
		}
	}
	return nil
}
