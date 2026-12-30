package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed web
var assets embed.FS

const version = "1.3.0"

type configuration struct {
	addr, dir, origin, region   string
	turnURLs, secondaryURLs     []string
	turnSecret, secondarySecret string
	primaryRelayName            string
	sharedQuotaFile             string
	extraRelays                 []relay
	cloud                       cloudConfig
	snapshots                   backupOptions
	relayOnly                   bool
	publicLimit                 int
	storageLimit                int64
	minFree                     uint64
	// Local HTTP requires a loopback origin. A public origin means
	// TLS terminates at the trusted reverse proxy in front of this process.
	secure bool
}

func env(key, fallback string) string {
	if s := strings.TrimSpace(os.Getenv("HARMONY_" + key)); s != "" {
		return s
	}
	return fallback
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func readConfig() (configuration, error) {
	c := configuration{
		addr: env("ADDR", "127.0.0.1:9394"), dir: env("DATA", "data"),
		origin: strings.TrimRight(env("ORIGIN", ""), "/"), region: env("REGION", "Local"),
		turnSecret: env("TURN_SECRET", ""),
	}
	host, port, err := net.SplitHostPort(c.addr)
	if err != nil {
		return c, errors.New("HARMONY_ADDR must include a host and port")
	}
	// A container can have an internal wildcard listener while only its
	// host's loopback port is published. Require an explicit local origin
	// and opt-in for this case. The Host and Origin checks still apply.
	insideContainer, err := strconv.ParseBool(env("ALLOW_LOOPBACK_ORIGIN", "0"))
	if err != nil || (insideContainer && c.origin == "") {
		return c, errors.New("HARMONY_ALLOW_LOOPBACK_ORIGIN=1 requires an explicit HTTP loopback HARMONY_ORIGIN")
	}
	if c.origin == "" {
		if !loopback(host) {
			return c, errors.New("set HARMONY_ORIGIN to the HTTPS origin before listening outside loopback")
		}
		c.origin = "http://" + net.JoinHostPort(host, port)
	}
	u, err := url.Parse(c.origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		u.ForceQuery || strings.Contains(c.origin, "#") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (loopback(host) || insideContainer) && loopback(u.Hostname()))) {
		return c, errors.New("HARMONY_ORIGIN must be an HTTPS origin without a path, query or credentials")
	}
	if insideContainer && u.Scheme != "http" {
		return c, errors.New("remove HARMONY_ALLOW_LOOPBACK_ORIGIN when using HTTPS")
	}
	c.secure = u.Scheme == "https"
	// Match the browser's serialization of default ports.
	if (c.secure && u.Port() == "443") || (!c.secure && u.Port() == "80") {
		u.Host = u.Hostname()
		if strings.Contains(u.Host, ":") {
			u.Host = "[" + u.Host + "]"
		}
	}
	c.origin = u.Scheme + "://" + strings.ToLower(u.Host)
	rawLimit := env("PUBLIC_LIMIT", "0")
	c.publicLimit, err = strconv.Atoi(rawLimit)
	if err != nil || c.publicLimit < 0 || c.publicLimit > maxPublicMembers || strconv.Itoa(c.publicLimit) != rawLimit {
		return c, errors.New("HARMONY_PUBLIC_LIMIT must be 0 (disabled) or an integer from 1 to 40")
	}
	c.relayOnly, err = strconv.ParseBool(env("RELAY_ONLY", "false"))
	if err != nil {
		return c, errors.New("HARMONY_RELAY_ONLY must be 1 or 0")
	}
	gib, err := strconv.ParseUint(env("STORAGE_GIB", "0"), 10, 33)
	if err != nil {
		return c, errors.New("HARMONY_STORAGE_GIB must be a nonnegative integer")
	}
	c.storageLimit = int64(gib) << 30
	floor, err := strconv.ParseUint(env("MIN_FREE_GIB", "2"), 10, 33)
	if err != nil {
		return c, errors.New("HARMONY_MIN_FREE_GIB must be a nonnegative integer")
	}
	c.minFree = floor << 30
	c.turnURLs, c.turnSecret, err = relayConfig("", c.relayOnly)
	if err != nil {
		return c, err
	}
	c.secondaryURLs, c.secondarySecret, err = relayConfig("SECONDARY_", false)
	if err != nil {
		return c, err
	}
	c.extraRelays, err = readExtraRelays()
	if err != nil {
		return c, err
	}
	if err = c.readPrimaryRelayName(); err != nil {
		return c, err
	}
	if err = c.readQuotaConfig(); err != nil {
		return c, err
	}
	if err = c.readStorageConfig(); err != nil {
		return c, err
	}
	return c, nil
}

func relayConfig(prefix string, required bool) ([]string, string, error) {
	name := prefix + "TURN_"
	secret := env(name+"SECRET", "")
	if f := env(name+"SECRET_FILE", ""); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, "", fmt.Errorf("read HARMONY_%sSECRET_FILE: %w", name, err)
		}
		secret = strings.TrimSpace(string(b))
		if secret == "" {
			return nil, "", fmt.Errorf("HARMONY_%sSECRET_FILE is empty", name)
		}
	}
	var urls []string
	hasTurn := false
	for _, raw := range strings.Split(env(name+"URLS", ""), ",") {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		scheme, host, ok := strings.Cut(v, ":")
		if !ok || host == "" || strings.ContainsAny(host, "/@# \t\r\n") || (scheme != "turn" && scheme != "turns" && scheme != "stun" && scheme != "stuns") {
			return nil, "", fmt.Errorf("HARMONY_%sURLS contains an invalid ICE URL", name)
		}
		if scheme == "turn" || scheme == "turns" {
			hasTurn = true
		}
		urls = append(urls, v)
	}
	if hasTurn && secret == "" {
		return nil, "", fmt.Errorf("TURN requires HARMONY_%sSECRET or HARMONY_%sSECRET_FILE", name, name)
	}
	if required && !hasTurn {
		return nil, "", fmt.Errorf("relay-only mode requires a TURN URL in HARMONY_%sURLS", name)
	}
	return urls, secret, nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--version", "-version", "version":
			fmt.Println("Harmony server", version)
			return nil
		case "--help", "-h", "help":
			fmt.Print(serverHelp)
			return nil
		}
	}
	if len(os.Args) > 1 {
		return storageCommand(os.Args[1:])
	}
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	s, err := openServer(cfg)
	if err != nil {
		return err
	}
	defer s.close()
	s.startRelayChecks()

	h := &http.Server{
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 << 10,
		// No global write timeout. Downloads can be 16 GiB, and upgrades
		// have their own heartbeats and per-message write deadlines.
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- h.Serve(listener) }()
	log.Printf("Harmony listening at %s", cfg.origin)
	if _, err := os.Stat(s.ownerLink()); err == nil {
		log.Printf("Create the owner account using the private link in %s. Keep that file secret.", s.ownerLink())
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := h.Shutdown(shutdown); err != nil {
			_ = h.Close()
			return err
		}
		return nil
	}
}

type apiError struct {
	status      int
	description string
}

func (e *apiError) Error() string                  { return e.description }
func problem(status int, description string) error { return &apiError{status, description} }

var (
	unauthenticated = problem(401, "Sign in to continue.")
	missing         = problem(404, "Not found.")
	rateLimited     = problem(429, "Too many attempts. Try again in a minute.")
)

func respond(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if v == nil {
		v = struct{}{}
	}
	_ = json.NewEncoder(w).Encode(v)
	return nil
}
func writeFailure(w http.ResponseWriter, err error) {
	if diskFull(err) {
		err = insufficientSpace
	}
	var e *apiError
	if !errors.As(err, &e) {
		log.Printf("request failed: %v", err)
		e = &apiError{500, "Could not complete the request."}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if e.status == 429 {
		w.Header().Set("Retry-After", "60")
	}
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": e.description})
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeBounded(w, r, v, 64<<10)
}
func decodeBounded(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(media), "application/json") {
		return problem(415, "Send application/json.")
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil || d.Decode(&struct{}{}) != io.EOF {
		return problem(400, "Invalid JSON request.")
	}
	return nil
}

type endpoint func(http.ResponseWriter, *http.Request, identity) error

func (s *server) handler() http.Handler {
	m := http.NewServeMux()
	route := func(pattern string, protected bool, handle endpoint) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var who identity
			var err error
			if protected {
				who, err = s.authenticate(r)
			}
			if err == nil {
				err = handle(w, r, who)
			}
			if err != nil {
				writeFailure(w, err)
			}
		})
	}
	route("GET /api/setup", false, s.setupStatus)
	route("POST /api/register", false, s.register)
	route("POST /api/login", false, s.login)
	route("POST /api/logout", true, s.logout)
	route("GET /api/invites", true, s.getInvites)
	route("PUT /api/enrollment", true, s.setEnrollment)
	route("POST /api/invites", true, s.invite)
	route("DELETE /api/invites/{id}", true, s.cancelInvite)
	route("DELETE /api/users/{id}", true, s.revoke)
	route("POST /api/moderate", true, s.moderate)
	route("POST /api/block", true, s.block)
	route("GET /api/me", true, s.me)
	route("POST /api/groups", true, s.createGroup)
	route("GET /api/profile/{id}", true, s.getProfile)
	route("PUT /api/profile", true, s.setProfile)
	route("PATCH /api/profile", true, s.extendProfile)
	route("GET /api/lobby", true, s.lobbyHistory)
	route("POST /api/lobby", true, s.postLobby)
	route("DELETE /api/lobby/{id}", true, s.deleteLobby)
	route("GET /api/messages", true, s.history)
	route("POST /api/messages", true, s.send)
	route("DELETE /api/messages/{id}", true, s.deleteMessage)
	route("POST /api/read", true, s.markRead)
	route("POST /api/uploads", true, s.bulk(s.createUpload))
	route("GET /api/storage", true, s.storage)
	route("GET /api/uploads/{id}", true, s.uploadStatus)
	route("PATCH /api/uploads/{id}", true, s.bulk(s.appendChunk))
	route("DELETE /api/uploads/{id}", true, s.abortUpload)
	route("GET /api/files/{id}", true, s.bulk(s.download))
	route("GET /ws", true, s.socket)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeFailure(w, missing) })
	m.Handle("/", publicSite())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(self), display-capture=(self), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; connect-src 'self' "+strings.Replace(s.origin, "http", "ws", 1)+"; img-src 'self' data: blob:; media-src 'self' blob:; font-src 'self' data:; worker-src 'self' blob:; manifest-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("Cache-Control", "no-store")
		if (r.Method == "GET" || r.Method == "HEAD") && r.URL.Path == "/healthz" {
			_ = respond(w, map[string]bool{"ok": true})
			return
		}
		scheme := "http://"
		if s.secure {
			scheme = "https://"
		}
		origin := scheme + strings.ToLower(r.Host)
		allowed := origin == s.origin
		if !allowed && !s.secure {
			u, _ := url.Parse(s.origin)
			host, port, err := net.SplitHostPort(r.Host)
			allowed = err == nil && port == u.Port() && loopback(host)
		}
		if !allowed {
			writeFailure(w, problem(403, "Invalid host."))
			return
		}
		if r.URL.Path == "/ws" || strings.HasPrefix(r.URL.Path, "/api/") {
			// Missing Origin is legitimate for native clients and same-origin
			// GETs. Reject cross-origin browser requests, including subdomains.
			o, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
			if (o != "" && !strings.EqualFold(o, origin)) || (site != "" && site != "same-origin" && site != "none") {
				writeFailure(w, problem(403, "Invalid origin."))
				return
			}
		}
		m.ServeHTTP(w, r)
	})
}
