package main

import (
	"path/filepath"
	"sync"
)

var insufficientSpace = problem(507, "The server has insufficient free disk space. Free space and try again.")

type diskGuard struct {
	available func(string) (uint64, error)
	mu        sync.Mutex
	writing   uint64
}

// The configured attachment quota and this physical floor are independent.
// Probe the attachment directory itself, which may be a separate mount. Use
// caller-available bytes so an unprivileged service cannot spend root's reserve.
func (s *server) checkSpace(reserved, additional uint64) error {
	free, err := s.disk.available(filepath.Join(s.dir, "files"))
	if err != nil {
		return problem(503, "Cannot verify server storage. Try again later.")
	}
	if free < s.minFree || free-s.minFree < reserved || free-s.minFree-reserved < additional {
		return insufficientSpace
	}
	return nil
}

// Serialize only the check and in-flight byte accounting. Upload bodies and
// disk syncs proceed concurrently, with at most one bounded chunk per file.
func (s *server) beginChunk(amount uint64) (func(), error) {
	d := &s.disk
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := s.checkSpace(d.writing, amount); err != nil {
		return nil, err
	}
	d.writing += amount
	return func() {
		d.mu.Lock()
		d.writing -= amount
		d.mu.Unlock()
	}, nil
}
