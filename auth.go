package main

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

type user struct {
	Admin          bool   `json:"admin,omitempty"`
	ServerMuted    bool   `json:"serverMuted,omitempty"`
	ServerDeafened bool   `json:"serverDeafened,omitempty"`
	Banned         bool   `json:"banned,omitempty"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	Owner          bool   `json:"owner"`
	Online         bool   `json:"online"`
	PublicKey      string `json:"publicKey"`
	Revoked        bool   `json:"revoked"`
	Profile        string `json:"profile"`
	DirectOnly     bool   `json:"directOnly,omitempty"` // View only, projected before delivery to an authorized peer.
}
type account struct {
	Admin      bool `json:"admin,omitempty"`
	Banned     bool `json:"banned,omitempty"`
	Muted      bool `json:"muted,omitempty"`
	Deafened   bool `json:"deafened,omitempty"`
	User       user
	Hash       []byte
	Backup     string
	InvitedBy  string `json:"invitedBy,omitempty"` // Server-only provenance, including after revocation.
	PublicJoin bool   `json:"publicJoin,omitempty"`
	OwnerOnly  bool   `json:"ownerOnly,omitempty"`
}
type session struct {
	UID     string
	Expires int64
}
type identity struct {
	session
	Key string
}
type window struct {
	until time.Time
	n     int
}

func (s *server) cookieName() string {
	if s.secure {
		return "__Host-harmony"
	}
	return "harmony"
}

func (s *server) setCookie(w http.ResponseWriter, value string) {
	age := int(sessionLifetime / time.Second)
	if value == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: value, Path: "/", HttpOnly: true, Secure: s.secure,
		SameSite: http.SameSiteStrictMode, MaxAge: age,
	})
}
func (s *server) authenticate(r *http.Request) (identity, error) {
	c, err := r.Cookie(s.cookieName())
	if err != nil || len(c.Value) != 64 {
		return identity{}, unauthenticated
	}
	who := identity{Key: digest(c.Value)}
	err = s.db.View(func(tx *bolt.Tx) error {
		v, err := get[session](tx, sessions, who.Key)
		if err == missing || v.Expires <= time.Now().Unix() {
			return unauthenticated
		}
		if err != nil {
			return err
		}
		who.session = v
		return nil
	})
	return who, err
}

// A session is immutable until logout, revocation or expiry. The router's
// snapshot may be stale after reading a body or waiting for a lock. Check
// that exact session again in the transaction that commits the change.
func requireSession(tx *bolt.Tx, who identity) error {
	if who.Expires <= time.Now().Unix() || tx.Bucket([]byte(sessions)).Get([]byte(who.Key)) == nil {
		return unauthenticated
	}
	return nil
}

func (s *server) updateAs(who identity, fn func(*bolt.Tx) error) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := requireSession(tx, who); err != nil {
			return err
		}
		return fn(tx)
	})
}

func activeAccount(tx *bolt.Tx, uid string) error {
	a, err := get[account](tx, accounts, uid)
	if err != nil {
		return err
	}
	if a.User.Revoked || a.Banned {
		return unauthenticated
	}
	return nil
}
func newSession(tx *bolt.Tx, uid, value string) error {
	if err := activeAccount(tx, uid); err != nil {
		return err
	}
	return put(tx, sessions, digest(value), session{UID: uid, Expires: time.Now().Add(sessionLifetime).Unix()})
}

func nameKey(name string) string { return strings.ToUpper(strings.ToLower(name)) }

func (s *server) allowAttempt(r *http.Request) bool {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	// The last entry must be supplied by the trusted local TLS proxy.
	if s.secure && loopback(ip) {
		xff := r.Header.Get("X-Forwarded-For")
		candidate := strings.TrimSpace(xff[strings.LastIndex(xff, ",")+1:])
		if parsed := net.ParseIP(candidate); parsed != nil {
			ip = parsed.String()
		}
	}
	now := time.Now()
	s.limitsMu.Lock()
	defer s.limitsMu.Unlock()
	if len(s.attempts) > 1024 {
		for key, v := range s.attempts {
			if !now.Before(v.until) {
				delete(s.attempts, key)
			}
		}
	}
	w := s.attempts[ip]
	if !now.Before(w.until) {
		if len(s.attempts) > 4096 {
			return false
		}
		w = window{until: now.Add(time.Minute)}
	}
	w.n++
	s.attempts[ip] = w
	return w.n <= 30
}

type credentials struct {
	Name      string `json:"name"`
	Password  string `json:"password"`
	Invite    string `json:"invite"`
	Public    bool   `json:"public,omitempty"`
	PublicKey string `json:"publicKey"`
	Backup    string `json:"backup"`
}

func encoded(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func key32(s string) bool {
	if len(s) != 43 || !encoded(s) {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 32
}
func encrypted(s string, limit int) bool {
	return len(s) <= limit && strings.HasPrefix(s, "h1.") && encoded(s[3:])
}
func (s *server) credentials(w http.ResponseWriter, r *http.Request) (credentials, error) {
	var c credentials
	if !s.allowAttempt(r) {
		return c, rateLimited
	}
	if err := decode(w, r, &c); err != nil {
		return c, err
	}
	c.Name = strings.TrimSpace(c.Name)
	if n := utf8.RuneCountInString(c.Name); n < 2 || n > 32 || strings.IndexFunc(c.Name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return c, problem(400, "Choose a name with 2–32 printable characters.")
	}
	if !key32(c.Password) {
		return c, problem(400, "A derived sign-in key is required.")
	}
	return c, s.reservePasswordJob(r)
}

// A whole batch of invited friends can register together. Bound both the
// wait and the queue. A queued request holds no Bolt transaction or CPU slot.
// The caller releases one passwordJobs token after a successful reservation.
func (s *server) reservePasswordJob(r *http.Request) error {
	if r.Context().Err() != nil {
		return r.Context().Err()
	}
	select {
	case s.passwordJobs <- struct{}{}:
		return nil
	default:
	}
	select {
	case s.passwordWait <- struct{}{}:
		defer func() { <-s.passwordWait }()
	default:
		return authBusy
	}
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case s.passwordJobs <- struct{}{}:
		if err := r.Context().Err(); err != nil {
			<-s.passwordJobs
			return err
		}
		return nil
	case <-r.Context().Done():
		return r.Context().Err()
	case <-s.ctx.Done():
		return authBusy
	case <-timer.C:
		return authBusy
	}
}

var authBusy = problem(429, "Several people are signing in. Try again in a few seconds.")

var invalidInvite = problem(403, "This invite is invalid, expired or already used.")

func (s *server) setupStatus(w http.ResponseWriter, r *http.Request, _ identity) error {
	var needed bool
	var salt string
	var enrollment *enrollmentStatus
	if err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(meta))
		needed = b.Get([]byte("owner")) != nil
		salt = string(b.Get([]byte("authSalt")))
		var err error
		enrollment, err = s.readEnrollment(tx, "")
		return err
	}); err != nil {
		return err
	}
	result := map[string]any{"needed": needed, "authSalt": salt}
	if enrollment != nil {
		result["enrollment"] = enrollment
	}
	return respond(w, result)
}

// Check both before computing the hash and within the committing transaction.
// At most one registration can redeem either kind of invitation.
// An empty issuer on success is the original owner setup only.
func checkInvite(tx *bolt.Tx, key string) (string, error) {
	if owner := tx.Bucket([]byte(meta)).Get([]byte("owner")); owner != nil {
		if !hmac.Equal(owner, []byte(key)) {
			return "", invalidInvite
		}
		book, err := readInviteBook(tx)
		if err != nil || book.owner != "" || (len(book.members) != 0 && book.enrollment == "") {
			return "", invalidInvite
		}
		return "", nil
	}
	v, err := get[session](tx, invites, key)
	if err != nil || v.Expires <= time.Now().Unix() || !validID(v.UID) {
		return "", invalidInvite
	}
	book, err := readInviteBook(tx)
	if err != nil {
		return "", err
	}
	// Old pending invitations can outnumber the new cap. Recheck the
	// accepted total before committing every signup, including those links.
	if limit := book.limit(v.UID); limit == 0 || book.members[v.UID].accepted >= limit {
		return "", invalidInvite
	}
	return v.UID, nil
}
func (s *server) register(w http.ResponseWriter, r *http.Request, _ identity) error {
	c, err := s.credentials(w, r)
	if err != nil {
		return err
	}
	defer func() { <-s.passwordJobs }()
	if !key32(c.PublicKey) || len(c.Backup) > 512 || !encoded(c.Backup) {
		return problem(400, "A public key and encrypted key backup are required.")
	}
	if c.Public && c.Invite != "" {
		return problem(400, "Choose either public registration or an invitation.")
	}
	if !c.Public && !backupHash(c.Invite) {
		return invalidInvite
	}
	key := digest(c.Invite)
	if err = s.db.View(func(tx *bolt.Tx) error {
		_, err := s.registrationGrant(tx, c.Public, key)
		return err
	}); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), s.passwordCost)
	if err != nil {
		return err
	}
	u := user{ID: id(), Name: c.Name, PublicKey: c.PublicKey}
	value := token()
	var grant registrationGrant
	err = s.db.Update(func(tx *bolt.Tx) error {
		var err error
		grant, err = s.registrationGrant(tx, c.Public, key)
		if err != nil {
			return err
		}
		u.Owner = grant.owner
		namesB := tx.Bucket([]byte(names))
		nk := []byte(nameKey(c.Name))
		if namesB.Get(nk) != nil {
			return problem(409, "That name is unavailable. Choose another name.")
		}
		if u.Owner {
			err = remove(tx, meta, "owner")
		} else if grant.invitedBy != "" {
			err = remove(tx, invites, key)
		}
		if err != nil {
			return err
		}
		if err = namesB.Put(nk, []byte(u.ID)); err != nil {
			return err
		}
		if err = put(tx, accounts, u.ID, account{User: u, Hash: hash, Backup: c.Backup, InvitedBy: grant.invitedBy, PublicJoin: c.Public}); err != nil {
			return err
		}
		return newSession(tx, u.ID, value)
	})
	if err != nil {
		return err
	}
	if u.Owner {
		s.removeOwnerLink()
		if s.workers.backups != nil {
			s.wakeStorage()
		}
	} else if grant.notify != "" {
		s.notifyInvites(grant.notify)
	}
	s.setCookie(w, value)
	s.hub.presence(u)
	return respond(w, nil)
}

func (s *server) login(w http.ResponseWriter, r *http.Request, _ identity) error {
	c, err := s.credentials(w, r)
	if err != nil {
		return err
	}
	defer func() { <-s.passwordJobs }()
	var a account
	err = s.db.View(func(tx *bolt.Tx) error {
		uid := tx.Bucket([]byte(names)).Get([]byte(nameKey(c.Name)))
		if uid == nil {
			a.Hash = s.dummyHash
			return nil
		}
		var err error
		a, err = get[account](tx, accounts, string(uid))
		if a.User.Revoked || a.Banned {
			a.Hash = s.dummyHash
		}
		return err
	})
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword(a.Hash, []byte(c.Password)) != nil || a.User.ID == "" || a.User.Revoked || a.Banned {
		return problem(401, "Incorrect name or password.")
	}
	value := token()
	if err = s.db.Update(func(tx *bolt.Tx) error { return newSession(tx, a.User.ID, value) }); err != nil {
		return err
	}
	s.setCookie(w, value)
	return respond(w, nil)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request, who identity) error {
	if err := s.db.Update(func(tx *bolt.Tx) error { return remove(tx, sessions, who.Key) }); err != nil {
		return err
	}
	s.hub.logout(who)
	s.setCookie(w, "")
	return respond(w, nil)
}

type iceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

func iceServers(uid string, urls []string, secret string) []iceServer {
	if len(urls) == 0 {
		return []iceServer{}
	}
	ice := iceServer{URLs: urls}
	if secret != "" {
		// coturn REST authentication uses HMAC-SHA1 over the full username.
		// The shared secret stays on the server.
		ice.Username = fmt.Sprintf("%d:%s", time.Now().Add(12*time.Hour).Unix(), uid)
		mac := hmac.New(sha1.New, []byte(secret))
		mac.Write([]byte(ice.Username))
		ice.Credential = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	return []iceServer{ice}
}

type member struct {
	Blocked     bool `json:"blocked"`
	Unavailable bool `json:"unavailable"`
	user
	Last   *message `json:"last,omitempty"`
	Unread int      `json:"unread"`
}

func (s *server) me(w http.ResponseWriter, r *http.Request, who identity) error {
	if s.hub.legacyDirectory(r) {
		// Older windows merge directories instead of forgetting removed rows.
		// Their reconnect handler locks and loads the new interface on 401.
		// Do not destroy the session or the member's saved encryption keys.
		return unauthenticated
	}
	var me user
	var backup string
	users := []member{}
	var groupList []groupView
	var invitations inviteStatus
	var enrollment *enrollmentStatus
	online := s.hub.online()
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		groupList, err = groupsFor(tx, who.UID)
		if err != nil {
			return err
		}
		invitations, err = memberInvites(tx, who.UID, time.Now().Unix())
		if err != nil {
			return err
		}
		viewer, err := get[account](tx, accounts, who.UID)
		if err != nil || viewer.User.Revoked || viewer.Banned {
			return unauthenticated
		}
		if viewer.User.Owner {
			enrollment, err = s.readEnrollment(tx, who.UID)
			if err != nil {
				return err
			}
		}
		return tx.Bucket([]byte(accounts)).ForEach(func(k, v []byte) error {
			var a account
			if err := json.Unmarshal(v, &a); err != nil {
				return err
			}
			u := a.project(viewer.isAdmin())
			if !pairAllowed(viewer.User.ID, viewer.User.Owner, viewer.OwnerOnly, u.ID, u.Owner, a.OwnerOnly) {
				return nil
			}
			u.DirectOnly = a.OwnerOnly
			u.Online = online[u.ID] && !u.Revoked
			if u.ID == who.UID {
				me = u
				backup = a.Backup
				return nil
			}
			state, err := loadSummary(tx, who.UID, u.ID)
			if err != nil {
				return err
			}
			blocked := hasBlock(tx, who.UID, u.ID)
			unavailable := blocked || hasBlock(tx, u.ID, who.UID)
			if unavailable {
				state.Unread = 0
			}
			users = append(users, member{user: u, Last: state.Last, Unread: state.Unread, Blocked: blocked, Unavailable: unavailable})
			return nil
		})
	})
	if err != nil {
		return err
	}
	sort.Slice(users, func(i, j int) bool {
		a, b := users[i], users[j]
		if (a.Last == nil) != (b.Last == nil) {
			return b.Last == nil
		}
		if a.Last != nil && a.Last.At != b.Last.At {
			return a.Last.At > b.Last.At
		}
		return nameKey(a.Name) < nameKey(b.Name)
	})
	primary, secondary := []iceServer{}, []iceServer{}
	offers := []relayOffer{}
	pause := s.shared().reason()
	if pause == "" {
		primary = iceServers(who.UID, s.turnURLs, s.turnSecret)
		secondary = iceServers(who.UID, s.secondaryURLs, s.secondarySecret)
		for _, r := range s.enabledRelays() {
			var ice []iceServer
			switch r.Name {
			case s.primaryName():
				ice = primary
			case "Secondary":
				ice = secondary
			default:
				ice = iceServers(who.UID, r.URLs, r.Secret)
			}
			offers = append(offers, relayOffer{Name: r.Name, ICEServers: ice})
		}
	}
	result := map[string]any{
		"me": me, "users": users, "groups": groupList, "backup": backup,
		"invites":    invitations,
		"iceServers": primary, "secondaryIceServers": secondary, "relays": offers,
		"relayOnly": s.relayOnly, "region": s.region,
	}
	if pause != "" {
		result["transferPause"] = pause
	}
	if enrollment != nil {
		result["enrollment"] = enrollment
	}
	return respond(w, result)
}
