package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/yandleyick/harmony/internal/privatefile"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

// relay is private server configuration. Never marshal it into a response.
type relay struct {
	Name         string   `json:"name"`
	URLs         []string `json:"urls"`
	Secret       string   `json:"secret"`
	HealthSocket string   `json:"healthSocket,omitempty"`
	online       *atomic.Bool
}
type relayOffer struct {
	Name       string      `json:"name"`
	ICEServers []iceServer `json:"iceServers"`
}

const defaultPrimaryName = "Primary"

func (c configuration) primaryName() string {
	if c.primaryRelayName == "" {
		return defaultPrimaryName
	}
	return c.primaryRelayName
}

// A name labels the existing primary TURN endpoints. It never adds a route.
func (c *configuration) readPrimaryRelayName() error {
	name := env("PRIMARY_RELAY_NAME", "")
	if name == "" {
		return nil
	}
	if !validRelayName(name) || strings.EqualFold(name, "Direct") || strings.EqualFold(name, "Local") ||
		strings.EqualFold(name, "Secondary") ||
		slices.ContainsFunc(c.extraRelays, func(r relay) bool { return strings.EqualFold(r.Name, name) }) {
		return errors.New("HARMONY_PRIMARY_RELAY_NAME must be a unique, non-reserved relay name")
	}
	if c.turnSecret == "" || !slices.ContainsFunc(c.turnURLs, validTURN) {
		return errors.New("HARMONY_PRIMARY_RELAY_NAME requires a configured primary TURN service")
	}
	c.primaryRelayName = name
	return nil
}

func validRelayName(name string) bool {
	if strings.TrimSpace(name) != name || name == "" || utf8.RuneCountInString(name) > 48 || strings.Contains(name, "  ") {
		return false
	}
	for i, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		if i == 0 || !(unicode.IsMark(r) || strings.ContainsRune(" .,'’()-", r)) {
			return false
		}
	}
	return true
}

// A relay must use a TURN URL with no embedded credentials, path, fragment
// or arbitrary query parameters. UDP and TCP may share a listener.
func validTURN(raw string) bool {
	scheme, address, ok := strings.Cut(raw, ":")
	if !ok || (scheme != "turn" && scheme != "turns") || len(raw) > 512 || strings.ContainsAny(address, "/\\@#% \r\n\t") {
		return false
	}
	endpoint, query, hasQuery := strings.Cut(address, "?")
	if hasQuery && query != "transport=udp" && query != "transport=tcp" {
		return false
	}
	u, err := url.Parse("https://" + endpoint)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(endpoint, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is6() == strings.HasPrefix(endpoint, "[")
	}
	if len(host) > 253 || strings.ContainsAny(endpoint, "[]") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func readExtraRelays() ([]relay, error) {
	filename := env("RELAYS_FILE", "")
	if filename == "" {
		return nil, nil
	}
	invalid := errors.New("HARMONY_RELAYS_FILE must contain an array of up to 10 private TURN relay configurations")
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() {
		return nil, invalid
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, invalid
	}
	if !privatefile.Allowed(f, opened) {
		return nil, errors.New("HARMONY_RELAYS_FILE must have mode 0600 or 0400")
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var result []relay
	if d.Decode(&result) != nil || d.Decode(&struct{}{}) != io.EOF || result == nil || len(result) > 10 {
		return nil, invalid
	}
	names := []string{defaultPrimaryName, "Secondary", "Direct", "Local"}
	seen := map[string]bool{}
	for _, group := range []string{env("TURN_URLS", ""), env("SECONDARY_TURN_URLS", "")} {
		for _, u := range strings.Split(group, ",") {
			seen[strings.ToLower(strings.TrimSpace(u))] = true
		}
	}
	for i := range result {
		r := &result[i]
		if !validRelayName(r.Name) || r.Secret == "" || len(r.Secret) > 1024 || strings.IndexFunc(r.Secret, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 || len(r.URLs) == 0 || len(r.URLs) > 8 {
			return nil, invalid
		}
		if socket := r.HealthSocket; socket != "" {
			if (!path.IsAbs(socket) && !filepath.IsAbs(socket)) || strings.IndexFunc(socket, unicode.IsControl) >= 0 {
				return nil, invalid
			}
			r.online = new(atomic.Bool)
		}
		for _, name := range names {
			if strings.EqualFold(name, r.Name) {
				return nil, invalid
			}
		}
		names = append(names, r.Name)
		for _, endpoint := range r.URLs {
			key := strings.ToLower(endpoint)
			if !validTURN(endpoint) || seen[key] {
				return nil, invalid
			}
			seen[key] = true
		}
	}
	return result, nil
}

func (c configuration) enabledRelays() []relay {
	list := make([]relay, 0, 2+len(c.extraRelays))
	for _, r := range []relay{
		{Name: c.primaryName(), URLs: c.turnURLs, Secret: c.turnSecret},
		{Name: "Secondary", URLs: c.secondaryURLs, Secret: c.secondarySecret},
	} {
		if r.Secret != "" && slices.ContainsFunc(r.URLs, validTURN) {
			list = append(list, r)
		}
	}
	for _, r := range c.extraRelays {
		if r.HealthSocket == "" || (r.online != nil && r.online.Load()) {
			list = append(list, r)
		}
	}
	return list
}

// Only the initiator selects a route. Existing calls retain their region.
// A known unavailable relay can fall back to the primary for a new room.
func (c configuration) callRegion(request string) (string, bool) {
	list := c.enabledRelays()
	if len(list) == 0 {
		// Allow a generic primary selection on a direct-only installation.
		if !c.relayOnly && c.primaryRelayName == "" && (request == "" || request == "Direct" || request == defaultPrimaryName) {
			return "Direct", true
		}
		return "", false
	}
	primary := c.primaryName()
	if request == "" || request == defaultPrimaryName {
		// Never resolve a generic primary request to an unrelated secondary.
		if list[0].Name == primary {
			return primary, true
		}
		return "", false
	}
	for _, r := range list {
		if request == r.Name {
			return r.Name, true
		}
	}
	if list[0].Name == primary {
		for _, r := range c.extraRelays {
			if r.Name == request && r.HealthSocket != "" {
				return primary, true
			}
		}
	}
	return "", false
}
