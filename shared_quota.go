package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// The optional host meter atomically publishes a small, read-only snapshot.
// Only the owner receives these system-wide byte counts. The relay and file
// paths use the same decision, including on first boot and after a reset.
type sharedReport struct {
	Used      int64 `json:"used"`
	Limit     int64 `json:"limit"`
	Reserve   int64 `json:"reserve"`
	ResetAt   int64 `json:"resetAt"`
	CheckedAt int64 `json:"checkedAt"`
	Blocked   bool  `json:"blocked"`
	Available bool  `json:"available"`
}

type sharedBudget struct {
	sharedReport
	flow context.Context
	stop context.CancelCauseFunc
}

type quotaState struct {
	mu      sync.Mutex
	current atomic.Pointer[sharedBudget]
}

const (
	monthlyPause = "Calls and file transfers are paused to keep messages available. Try again after the monthly reset."
	meterPause   = "Calls and file transfers are paused while the server checks its transfer budget. Try again shortly."
)

var errSharedPause = errors.New("shared transfer budget paused")

func (c *configuration) readQuotaConfig() error {
	c.sharedQuotaFile = env("SHARED_QUOTA_FILE", "")
	if c.sharedQuotaFile == "" {
		return nil
	}
	if !filepath.IsAbs(c.sharedQuotaFile) || !c.relayOnly {
		return errors.New("HARMONY_SHARED_QUOTA_FILE requires an absolute path and HARMONY_RELAY_ONLY=1")
	}
	return nil
}

func (r sharedReport) fresh(now int64) bool {
	return r.CheckedAt > 0 && now >= r.CheckedAt && now-r.CheckedAt <= 45 && now < r.ResetAt
}

func (r sharedReport) reason() string {
	if !r.Blocked {
		return ""
	}
	if !r.Available {
		return meterPause
	}
	return monthlyPause
}

func readSharedReport(filename string) sharedReport {
	return loadSharedReport(filename, true)
}

func loadSharedReport(filename string, retry bool) sharedReport {
	closed := sharedReport{Blocked: true}
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2048 {
		return closed
	}
	f, err := os.Open(filename)
	if err != nil {
		return closed
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || actual.Size() > 2048 || (runtime.GOOS != "windows" && actual.Mode().Perm()&0022 != 0) {
		return closed
	}
	if !os.SameFile(info, actual) {
		// The meter uses atomic replacement. Re-open once if a refresh
		// landed between Lstat and Open, then fail closed on any mismatch.
		if retry {
			return loadSharedReport(filename, false)
		}
		return closed
	}
	var data struct {
		Used                               *int64
		Limit, Reserve, ResetAt, CheckedAt int64
		Blocked                            *bool
	}
	decoder := json.NewDecoder(io.LimitReader(f, 2049))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&data) != nil || decoder.Decode(&struct{}{}) != io.EOF || data.Used == nil || data.Blocked == nil ||
		*data.Used < 0 || data.Reserve < 4<<30 || data.Limit <= data.Reserve {
		return closed
	}
	report := sharedReport{Used: *data.Used, Limit: data.Limit, Reserve: data.Reserve, ResetAt: data.ResetAt, CheckedAt: data.CheckedAt, Available: true}
	if !report.fresh(time.Now().Unix()) {
		return closed
	}
	// The shared plan pauses bulk traffic at 90%. The final reserve is
	// protected independently even if the host agent reports a lower cap.
	report.Blocked = *data.Blocked || report.Used >= report.Limit-report.Limit/10 || report.Used >= report.Limit-report.Reserve
	return report
}

func (s *server) shared() sharedBudget {
	if s.sharedQuotaFile == "" {
		return sharedBudget{}
	}
	b := s.quota.current.Load()
	if b == nil || !b.fresh(time.Now().Unix()) {
		return sharedBudget{sharedReport: sharedReport{Blocked: true}}
	}
	return *b
}

// Keep a cancellation context for the entire open interval. Refreshing the
// counter does not interrupt a transfer. Closing the interval stops its
// existing uploads, downloads and background object transfers together.
func (s *server) refreshShared() {
	s.quota.mu.Lock()
	defer s.quota.mu.Unlock()
	prev := s.quota.current.Load()
	next := &sharedBudget{sharedReport: readSharedReport(s.sharedQuotaFile)}
	if prev != nil && prev.sharedReport == next.sharedReport {
		return
	}
	if !next.Blocked {
		if prev != nil && !prev.Blocked {
			next.flow, next.stop = prev.flow, prev.stop
		} else {
			next.flow, next.stop = context.WithCancelCause(s.ctx)
		}
	}
	s.quota.current.Store(next)
	if prev == nil || prev.reason() == next.reason() {
		return
	}
	if prev.stop != nil {
		prev.stop(problem(http.StatusLocked, next.reason()))
	}
	if !next.Blocked {
		s.wakeStorage()
	}
	s.broadcastRelays()
}

type quotaWriter struct {
	http.ResponseWriter
	flow context.Context
}

func (w quotaWriter) Write(p []byte) (int, error) {
	if w.flow.Err() != nil {
		panic(http.ErrAbortHandler)
	}
	return w.ResponseWriter.Write(p)
}

type quotaBody struct {
	io.ReadCloser
	flow context.Context
}

func (b quotaBody) Read(p []byte) (int, error) {
	if b.flow.Err() != nil {
		return 0, context.Cause(b.flow)
	}
	n, err := b.ReadCloser.Read(p)
	if b.flow.Err() != nil {
		return 0, context.Cause(b.flow)
	}
	return n, err
}

// Only bulk endpoints use this wrapper. Keep profile metadata, including
// encrypted thumbnails, and cancellation or cleanup endpoints available.
func (s *server) bulk(handle endpoint) endpoint {
	if s.sharedQuotaFile == "" {
		return handle
	}
	return func(w http.ResponseWriter, r *http.Request, who identity) error {
		q := s.shared()
		if r.Method != "HEAD" {
			if q.Blocked {
				return problem(http.StatusLocked, q.reason())
			}
			if r.Method == "GET" {
				w = quotaWriter{w, q.flow}
			}
			if r.Method == "PATCH" {
				r.Body = quotaBody{r.Body, q.flow}
			}
		}
		return handle(w, r, who)
	}
}
