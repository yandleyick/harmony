package driveapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Only synthetic values are used. Even malformed requests cannot reach the
// network: the transport below accepts the two API hosts and dials loopback.
var testCreds = Credentials{"mock-id", "mock-secret", "mock-refresh"}

type fnTransport func(*http.Request) (*http.Response, error)

func (f fnTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type object = map[string]any

func mock(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	local, err := url.Parse(ts.URL)
	check(t, err)
	c, err := New(testCreds)
	check(t, err)
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	c.http.Transport = fnTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.User != nil ||
			(req.URL.Host != "www.googleapis.com" && req.URL.Host != "oauth2.googleapis.com") {
			t.Errorf("unexpected outbound target")
			return nil, errUnsafe
		}
		q := req.Clone(req.Context())
		q.Host = req.URL.Host
		q.URL.Scheme, q.URL.Host = local.Scheme, local.Host
		return transport.RoundTrip(q)
	})
	return c
}

func oauth(w http.ResponseWriter, scope, access string) {
	reply(w, object{"token_type": "Bearer", "access_token": access, "scope": scope, "expires_in": 3600})
}
func drive(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	return mock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "oauth2.googleapis.com" {
			oauth(w, Scope, "mock-access")
			return
		}
		if r.Header.Get("Authorization") != "Bearer mock-access" {
			t.Error("missing bearer token")
			w.WriteHeader(403)
			return
		}
		handler(w, r)
	})
}

func TestCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.json")
	data, err := json.Marshal(testCreds)
	check(t, err)
	check(t, os.WriteFile(path, data, 0600))
	got, err := Load(path)
	check(t, err)
	if got.credentials != testCreds {
		t.Fatal("incorrect credential mapping")
	}
	if runtime.GOOS != "windows" {
		check(t, os.Chmod(path, 0644))
		if _, err = Load(path); err == nil {
			t.Fatal("permissive credentials mode accepted")
		}
		check(t, os.Chmod(path, 0400))
		_, err = Load(path)
		check(t, err)
		check(t, os.Chmod(path, 0600))
		check(t, os.Symlink(path, path+".link"))
		if _, err = Load(path + ".link"); err == nil {
			t.Fatal("credential symlink accepted")
		}
	}
	for _, bad := range []string{"{}", string(data) + "{}", `{"mock-secret":"mock-refresh"}`, string(data) + strings.Repeat(" ", 16384)} {
		check(t, os.WriteFile(path, []byte(bad), 0600))
		if _, err = Load(path); err == nil || strings.Contains(err.Error(), "mock-") {
			t.Fatal("malformed credentials accepted or echoed")
		}
	}
}

func TestQuotaRefreshAndConcurrentAccess(t *testing.T) {
	var exchange atomic.Int32
	var expire atomic.Bool
	c := mock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "oauth2.googleapis.com" {
			if r.Method != "POST" || r.URL.Path != "/token" || r.Header.Get("Authorization") != "" ||
				r.URL.RawQuery != "" || r.FormValue("grant_type") != "refresh_token" || r.FormValue("client_id") != testCreds.ClientID ||
				r.FormValue("client_secret") != testCreds.ClientSecret || r.FormValue("refresh_token") != testCreds.RefreshToken || len(r.Form) != 4 {
				t.Error("incorrect token request")
			}
			oauth(w, Scope, fmt.Sprint(exchange.Add(1)))
			return
		}
		if r.URL.Path != "/drive/v3/about" || r.URL.Query().Get("fields") != "storageQuota(limit,usage)" {
			t.Error("incorrect quota request")
		}
		if expire.Load() && r.Header.Get("Authorization") == "Bearer 1" {
			w.WriteHeader(401)
			return
		}
		q := object{"usage": "21474836500", "usageInDrive": "8"}
		if !expire.Load() {
			q["limit"] = "214748364800"
		}
		reply(w, object{"storageQuota": q})
	})
	for _, expired := range []bool{false, true} {
		expire.Store(expired)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				limit, used, err := c.Quota(t.Context())
				if err != nil || used != 21474836500 || (!expired && limit != 214748364800) || (expired && limit != 0) {
					t.Errorf("quota: limit %d usage %d error %v", limit, used, err)
				}
			})
		}
		wg.Wait()
	}
	if exchange.Load() != 2 {
		t.Fatal("refresh stampede")
	}
}

func TestStrictGrantAndRedirects(t *testing.T) {
	for _, scope := range []string{"", Scope + " other", "other"} {
		c := mock(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "oauth2.googleapis.com" {
				t.Error("unapproved token reached Drive")
			}
			oauth(w, scope, "sensitive-value")
		})
		if _, _, err := c.Quota(t.Context()); err != errAuth {
			t.Fatal("accepted unexpected OAuth grant")
		}
	}
	for _, code := range []int{307, 403, 400} {
		c := drive(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/drive/v3/about" {
				t.Error("followed redirect")
			}
			w.Header().Set("Location", apiURL+"/sensitive-value")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, "sensitive-value")
		})
		if _, _, err := c.Quota(t.Context()); err == nil || strings.Contains(err.Error(), "sensitive-value") {
			t.Fatal("redirect or API error accepted or leaked")
		}
	}
}

func TestUnixSockets(t *testing.T) {
	c, err := New(testCreds)
	check(t, err)
	if c.UnixSockets("relative") == nil {
		t.Fatal("relative socket dir accepted")
	}
	dir := t.TempDir()
	check(t, c.UnixSockets(dir))
	tr := c.http.Transport.(*http.Transport)
	if tr.Proxy != nil || tr.DialTLSContext != nil || tr.TLSClientConfig != nil && (tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.ServerName != "") {
		t.Fatal("socket routing changed TLS or enabled a proxy")
	}
	for _, target := range []string{"other.invalid:443", "www.googleapis.com:80", "oauth2.googleapis.com.evil.invalid:443"} {
		if _, err = tr.DialContext(t.Context(), "tcp", target); err != errUnsafe {
			t.Fatal("unapproved socket host")
		}
	}
	for _, host := range []string{"www.googleapis.com", "oauth2.googleapis.com"} {
		_, err = tr.DialContext(t.Context(), "tcp", host+":443")
		var op *net.OpError
		if !errors.As(err, &op) || op.Net != "unix" || op.Addr == nil || op.Addr.String() != filepath.Join(dir, host+".sock") {
			t.Fatalf("wrong socket or fallback: %v", err)
		}
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	c := drive(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})
	result := make(chan error, 1)
	go func() { _, _, err := c.Quota(ctx); result <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("request did not start")
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("in-flight cancellation: %v", err)
	}
	err := retry(t.Context(), func() error { return retryable{503, time.Hour} })
	if err == nil {
		t.Fatal("unexpected success")
	}
}
