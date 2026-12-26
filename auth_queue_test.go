package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTwentyInvitesCanRegisterTogether(t *testing.T) {
	f := startFixture(t, configuration{})
	owner := f.join(t, "Owner", f.setup(t))
	batch := f.issue(t, owner, 20)
	done := make(chan int, 20)
	start := make(chan struct{})
	for i, code := range batch.Invites {
		go func() {
			<-start
			// A request assertion can call Goexit on failure, so always notify.
			status := 0
			defer func() { done <- status }()
			status = f.request(t, actor{}, "POST", "/api/register", signup(fmt.Sprintf("Batch %02d", i+1), code), 0).status
		}()
	}
	close(start)
	for i := 0; i < 20; i++ {
		if n := <-done; n != http.StatusOK {
			t.Errorf("registration returned %d", n)
		}
	}
	f.inviteCounts(t, owner, 20, 20, 0)
	if len(f.app.passwordJobs) != 0 || len(f.app.passwordWait) != 0 {
		t.Fatal("A sign-in slot leaked")
	}
}

func TestPasswordJobBackpressure(t *testing.T) {
	s := startFixture(t, configuration{}).app
	r := httptest.NewRequest("POST", "http://localhost/api/register", nil)
	if cap(s.passwordJobs) != 2 || cap(s.passwordWait) != 20 {
		t.Fatal("wrong password job bounds")
	}
	for i := 0; i < 2; i++ {
		check(t, s.reservePasswordJob(r))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 20)
	for i := 0; i < 20; i++ {
		go func() { stopped <- s.reservePasswordJob(r.WithContext(ctx)) }()
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(s.passwordWait) != 20 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(s.passwordWait) != 20 || s.reservePasswordJob(r) != authBusy {
		t.Fatal("queue did not hold at 20 requests")
	}
	<-s.passwordJobs
	check(t, <-stopped)
	cancel()
	for i := 0; i < 19; i++ {
		if !errors.Is(<-stopped, context.Canceled) {
			t.Fatal("stale queued request not canceled")
		}
	}
	if len(s.passwordJobs) != 2 || len(s.passwordWait) != 0 {
		t.Fatal("leaked or lost a slot")
	}
	<-s.passwordJobs
	<-s.passwordJobs
}
