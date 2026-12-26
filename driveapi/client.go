// Package driveapi stores opaque ciphertext in private My Drive folders.
// All remote endpoints are fixed. A Client is safe to use concurrently.
package driveapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yandleyick/harmony/internal/privatefile"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// Scope is the only grant accepted from Google's OAuth token endpoint.
	Scope     = "https://www.googleapis.com/auth/drive.file"
	tokenURL  = "https://oauth2.googleapis.com/token"
	apiURL    = "https://www.googleapis.com/drive/v3"
	uploadURL = "https://www.googleapis.com/upload/drive/v3/files"
)

var (
	// ErrNotFound reports an unavailable Drive ID, including lost access.
	ErrNotFound    = errors.New("drive: object not found")
	errCredentials = errors.New("drive: invalid or unreadable credentials")
	errAuth        = errors.New("drive: OAuth failed or grant is not limited to drive.file")
	errInvalid     = errors.New("drive: invalid argument")
	errResponse    = errors.New("drive: invalid response")
	errConflict    = errors.New("drive: object already exists")
	errUnsafe      = errors.New("drive: expected a private Harmony object")
	errIntegrity   = errors.New("drive: object verification failed")
	errNetwork     = errors.New("drive: request interrupted")
)

// Credentials contains a dedicated OAuth client's offline grant. It belongs
// outside the data directory and must never be sent to a Harmony browser.
type Credentials struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

// Client caches an access token in memory. Construct it with New or Load.
type Client struct {
	credentials   Credentials
	http          http.Client
	auth, folders chan struct{}
	token         string
	expires       time.Time
}

// Load accepts a regular owner-only file or a protected systemd credential.
// Windows file modes cannot represent ACLs. Restrict the file's ACL there.
func Load(filename string) (*Client, error) {
	before, err := os.Lstat(filename)
	if err != nil || !before.Mode().IsRegular() {
		return nil, errCredentials
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil, errCredentials
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || !info.Mode().IsRegular() {
		return nil, errCredentials
	}
	if !privatefile.Allowed(f, info) {
		return nil, errors.New("drive: restrict credentials to mode 0600 or 0400")
	}
	b, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(b) > 16384 {
		return nil, errCredentials
	}
	var creds Credentials
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&creds) != nil || d.Decode(&struct{}{}) != io.EOF {
		return nil, errCredentials
	}
	return New(creds)
}

func validToken(s string) bool {
	if len(s) == 0 || len(s) > 8192 {
		return false
	}
	for i := range len(s) {
		if s[i] < 33 || s[i] > 126 {
			return false
		}
	}
	return true
}

// New validates the local fields. The first call exchanges the refresh token.
func New(creds Credentials) (*Client, error) {
	if !validToken(creds.ClientID) || !validToken(creds.ClientSecret) || !validToken(creds.RefreshToken) {
		return nil, errCredentials
	}
	return &Client{
		credentials: creds,
		auth:        make(chan struct{}, 1),
		folders:     make(chan struct{}, 1),
		http: http.Client{
			Transport: &http.Transport{
				DialContext:            (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				ForceAttemptHTTP2:      true,
				DisableCompression:     true,
				MaxIdleConns:           6,
				IdleConnTimeout:        90 * time.Second,
				TLSHandshakeTimeout:    15 * time.Second,
				ResponseHeaderTimeout:  45 * time.Second,
				MaxResponseHeaderBytes: 64 << 10,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// UnixSockets must be called immediately after New or Load, before use.
// Only www.googleapis.com.sock and oauth2.googleapis.com.sock may be used.
// Each socket carries raw TCP to that host on port 443. The HTTP transport
// still negotiates TLS and verifies the original URL's hostname. There is
// no proxy, DNS lookup or direct network fallback when a socket is down.
func (c *Client) UnixSockets(dir string) error {
	if !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) {
		return errInvalid
	}
	t, ok := c.http.Transport.(*http.Transport)
	if !ok {
		return errInvalid
	}
	transport := t.Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" || (host != "www.googleapis.com" && host != "oauth2.googleapis.com") {
			return nil, errUnsafe
		}
		d := net.Dialer{Timeout: 15 * time.Second}
		return d.DialContext(ctx, "unix", filepath.Join(dir, host+".sock"))
	}
	c.http.Transport = transport
	return nil
}

func interrupted(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errNetwork
}

// Never pass through transport or service errors. They can contain a
// resumable session URL, secrets, or a storage object's name.
type retryable struct {
	code  int
	after time.Duration
}

func (e retryable) Error() string {
	return fmt.Sprintf("drive: temporarily unavailable (HTTP %d)", e.code)
}

func retry(ctx context.Context, fn func() error) error {
	refreshed := false
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := fn()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var transient retryable
		if attempt >= 4 || (!errors.As(err, &transient) && !errors.Is(err, errNetwork) && !errors.Is(err, context.DeadlineExceeded)) {
			return err
		}
		if transient.after > 30*time.Second {
			return err
		}
		if transient.code == 401 {
			if refreshed {
				return errAuth
			}
			refreshed = true
			continue
		}
		delay := max(transient.after, (time.Second<<attempt)+rand.N(250*time.Millisecond))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func responseError(resp *http.Response) error {
	defer resp.Body.Close()
	code := resp.StatusCode
	switch code {
	case 404:
		return ErrNotFound
	case 409:
		return errConflict
	case 403:
		var b struct {
			Error struct{ Errors []struct{ Reason string } }
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&b)
		limited := false
		for _, e := range b.Error.Errors {
			if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
				limited = true
			}
		}
		if !limited {
			return errors.New("drive: operation denied or storage exhausted")
		}
	case 401, 408, 429, 500, 502, 503, 504:
	default:
		return fmt.Errorf("drive: unexpected HTTP status %d", code)
	}
	var wait time.Duration
	if value := resp.Header.Get("Retry-After"); value != "" {
		if sec, err := strconv.ParseUint(value, 10, 32); err == nil {
			wait = time.Duration(sec) * time.Second
		} else if when, err := http.ParseTime(value); err == nil {
			wait = time.Until(when)
		}
	}
	return retryable{code, wait}
}

func decode(ctx context.Context, r io.Reader, out any) error {
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return interrupted(ctx)
	}
	if len(body) > limit || json.Unmarshal(body, out) != nil {
		return errResponse
	}
	return nil
}

// The lock is cancellable. Concurrent users share one access token, including
// when multiple in-flight requests discover it has just expired.
func (c *Client) access(ctx context.Context) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case c.auth <- struct{}{}:
	}
	defer func() { <-c.auth }()
	now := time.Now()
	if now.Before(c.expires) {
		return c.token, nil
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.credentials.ClientID},
		"client_secret": {c.credentials.ClientSecret},
		"refresh_token": {c.credentials.RefreshToken},
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(tctx, "POST", tokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", interrupted(ctx)
	}
	if resp.StatusCode != 200 {
		err = responseError(resp)
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return "", err
		}
		return "", errAuth
	}
	defer resp.Body.Close()
	var token struct {
		Access string `json:"access_token"`
		Type   string `json:"token_type"`
		TTL    int64  `json:"expires_in"`
		Scope  string `json:"scope"`
	}
	if err := decode(ctx, resp.Body, &token); err != nil {
		return "", err
	}
	if !validToken(token.Access) || !strings.EqualFold(token.Type, "Bearer") || strings.TrimSpace(token.Scope) != Scope || token.TTL <= 0 || token.TTL > 86400 {
		return "", errAuth
	}
	c.token = token.Access
	c.expires = now.Add(time.Duration(token.TTL-min(60, token.TTL/4)) * time.Second)
	return c.token, nil
}

func (c *Client) send(ctx context.Context, method, target string, body io.Reader, length int64, h map[string]string) (*http.Response, error) {
	token, err := c.access(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, errInvalid
	}
	req.ContentLength = length
	for k, v := range h {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, interrupted(ctx)
	}
	if resp.StatusCode == 401 {
		select {
		case <-ctx.Done():
			resp.Body.Close()
			return nil, ctx.Err()
		case c.auth <- struct{}{}:
			if c.token == token {
				c.expires = time.Time{}
			}
			<-c.auth
		}
	}
	if resp.StatusCode >= 400 {
		return nil, responseError(resp)
	}
	return resp, nil
}

// The only metadata writes are creates with a pre-generated ID and deletes
// by an already verified ID. Both can be retried after an ambiguous failure.
func (c *Client) json(ctx context.Context, method, target string, in, out any) error {
	var data []byte
	var headers map[string]string
	if in != nil {
		var err error
		data, err = json.Marshal(in)
		if err != nil {
			return errInvalid
		}
		headers = map[string]string{"Content-Type": "application/json; charset=UTF-8"}
	}
	return retry(ctx, func() error {
		attempt, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		resp, err := c.send(attempt, method, target, bytes.NewReader(data), int64(len(data)), headers)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if method == "DELETE" && resp.StatusCode == 204 {
			return nil
		}
		if resp.StatusCode != 200 && !(method == "POST" && resp.StatusCode == 201) {
			return errResponse
		}
		if out == nil {
			return nil
		}
		return decode(ctx, resp.Body, out)
	})
}
