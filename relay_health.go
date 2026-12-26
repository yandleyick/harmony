package main

import (
	"context"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// The system service owns the fixed remote destination. This probe reaches
// only the configured local socket, without TURN credentials or redirects.
func relayHealthy(ctx context.Context, socket string) bool {
	if socket == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	transport := http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 8192,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		},
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/healthz", nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (s *server) checkRelays() {
	var changed atomic.Bool
	var wg sync.WaitGroup
	for _, r := range s.extraRelays {
		if r.HealthSocket == "" {
			continue
		}
		wg.Go(func() {
			up := relayHealthy(s.ctx, r.HealthSocket)
			if s.ctx.Err() == nil && r.online.Swap(up) != up {
				changed.Store(true)
			}
		})
	}
	wg.Wait()
	if !changed.Load() || s.ctx.Err() != nil {
		return
	}
	s.broadcastRelays()
}

func (s *server) broadcastRelays() {
	// Tell signed-in tabs to refresh their own credentials through /me.
	// No local paths, keys or availability details go on the socket.
	event := []byte(`{"type":"relays"}`)
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for _, tabs := range s.hub.clients {
		for c := range tabs {
			c.enqueue(event)
		}
	}
}

// Call once before accepting requests. Without probes there is no timer.
func (s *server) startRelayChecks() {
	watched := false
	for i := range s.extraRelays {
		r := &s.extraRelays[i]
		if r.HealthSocket == "" {
			continue
		}
		if r.online == nil {
			r.online = new(atomic.Bool)
		}
		watched = true
	}
	if !watched {
		return
	}
	s.checkRelays()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.checkRelays()
			}
		}
	}()
}
