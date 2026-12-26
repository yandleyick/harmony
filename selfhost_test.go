package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestContainerLoopbackRequiresExplicitOptIn(t *testing.T) {
	relayEnvironment(t)
	t.Setenv("HARMONY_ADDR", "0.0.0.0:9394")
	t.Setenv("HARMONY_ORIGIN", "http://127.0.0.1:9394")
	for _, opt := range []string{"", "0", "mistyped"} {
		t.Setenv("HARMONY_ALLOW_LOOPBACK_ORIGIN", opt)
		if _, err := readConfig(); err == nil {
			t.Fatal("container listener accepted without opt-in")
		}
	}
	t.Setenv("HARMONY_ALLOW_LOOPBACK_ORIGIN", "1")
	for _, origin := range []string{"", "http://192.0.2.1", "http://localhost.invalid", "https://chat.example.org", "http://localhost/x", "http://localhost#"} {
		t.Setenv("HARMONY_ORIGIN", origin)
		if _, err := readConfig(); err == nil {
			t.Errorf("accepted unexpected origin %q", origin)
		}
	}
	t.Setenv("HARMONY_ORIGIN", "http://127.0.0.1:9394")
	cfg, err := readConfig()
	check(t, err)
	if cfg.secure || cfg.origin != "http://127.0.0.1:9394" {
		t.Fatal("incorrect local setup address")
	}
	app := &server{configuration: cfg}
	h := app.handler()
	for host, want := range map[string]int{"127.0.0.1:9394": 200, "localhost:9394": 200, "192.0.2.1:9394": 403, "127.0.0.1:1234": 403} {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
		if res.Code != want {
			t.Errorf("host %q returned %d, want %d", host, res.Code, want)
		}
	}
}

func TestIndependentDriveBudgets(t *testing.T) {
	for _, k := range []string{"CHAT", "PROFILES", "RESERVE"} {
		t.Setenv("HARMONY_DRIVE_"+k+"_GIB", "")
	}
	cfg, err := readDriveLimits()
	check(t, err)
	if cfg.chatLimit != 64<<30 || cfg.profileLimit != 2<<30 || cfg.headroom != 2<<30 {
		t.Fatal("unexpected limits")
	}
	t.Setenv("HARMONY_DRIVE_CHAT_GIB", "10")
	t.Setenv("HARMONY_DRIVE_PROFILES_GIB", "1")
	t.Setenv("HARMONY_DRIVE_RESERVE_GIB", "0")
	cfg, err = readDriveLimits()
	check(t, err)
	if cfg.chatLimit != 10<<30 || cfg.profileLimit != 1<<30 || cfg.headroom != 0 {
		t.Fatal("custom limits were ignored")
	}
	for _, val := range []string{"-1", "0", "1.5", "4294967296"} {
		t.Setenv("HARMONY_DRIVE_CHAT_GIB", val)
		if _, err := readDriveLimits(); err == nil {
			t.Fatalf("invalid limit %q accepted", val)
		}
	}
}
