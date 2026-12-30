package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	bolt "go.etcd.io/bbolt"
)

const (
	maxProfileBox     = 256 << 10
	maxProfileRequest = 2 << 20 // Separate headroom for recipient envelopes.
)

// Only the random revision lives on the user record. The encrypted metadata
// and per-recipient key envelopes never enter the directory or WebSocket.
type mediaProfile struct {
	Revision string `json:"revision"`
	Avatar   string `json:"avatar"`
	Banner   string `json:"banner"`
	Box      string `json:"box"`
}
type profileReply struct {
	mediaProfile
	Wrap    string    `json:"wrap"`
	Missing *[]string `json:"missing,omitempty"`
}
type profileEdit struct {
	Base   string            `json:"base"`
	Avatar *string           `json:"avatar"`
	Banner *string           `json:"banner"`
	Box    string            `json:"box"`
	Keys   map[string]string `json:"keys"`
}

var staleProfile = problem(409, "This profile changed. Reload it before saving.")

func loadProfile(tx *bolt.Tx, uid string) (mediaProfile, error) {
	p, err := get[mediaProfile](tx, profiles, uid)
	if err == missing {
		return mediaProfile{}, nil
	}
	return p, err
}

// Separate owner buckets allow a range request to check its single grant
// without parsing a potentially large thumbnail or somebody else's key.
func profileWrap(tx *bolt.Tx, owner, reader string) string {
	b := tx.Bucket([]byte(profileKeys)).Bucket([]byte(owner))
	if b == nil {
		return ""
	}
	return string(b.Get([]byte(reader)))
}
func profileResponse(tx *bolt.Tx, p mediaProfile, owner, reader string) (profileReply, error) {
	result := profileReply{mediaProfile: p}
	if owner == reader {
		absent := []string{}
		result.Missing = &absent
		if p.Box != "" {
			if err := tx.Bucket([]byte(accounts)).ForEach(func(k, v []byte) error {
				if !visiblePair(tx, owner, string(k)) || profileWrap(tx, owner, string(k)) != "" {
					return nil
				}
				var a account
				if err := json.Unmarshal(v, &a); err != nil {
					return err
				}
				if !a.User.Revoked && !a.Banned {
					absent = append(absent, string(k))
				}
				return nil
			}); err != nil {
				return profileReply{}, err
			}
		}
	}
	result.Wrap = profileWrap(tx, owner, reader)
	if result.Wrap == "" {
		// A newly joined reader can observe the revision in the directory,
		// but gets no encrypted profile or media until the author adds a key.
		result.mediaProfile = mediaProfile{Revision: p.Revision}
	}
	return result, nil
}
func (s *server) getProfile(w http.ResponseWriter, r *http.Request, who identity) error {
	owner := r.PathValue("id")
	if !validID(owner) {
		return missing
	}
	var result profileReply
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := activeAccount(tx, who.UID); err != nil {
			return err
		}
		if !visiblePair(tx, who.UID, owner) {
			return missing
		}
		a, err := get[account](tx, accounts, owner)
		if err != nil {
			return err
		}
		if a.User.Revoked || a.Banned {
			return missing
		}
		p, err := loadProfile(tx, owner)
		if err != nil {
			return err
		}
		result, err = profileResponse(tx, p, owner, who.UID)
		return err
	})
	if err != nil {
		return err
	}
	return respond(w, result)
}

func validateProfileKeys(tx *bolt.Tx, owner string, keys map[string]string) error {
	for uid, wrap := range keys {
		if !validID(uid) || !encrypted(wrap, 1024) {
			return problem(400, "Invalid encrypted profile key.")
		}
		if !visiblePair(tx, owner, uid) {
			return missing
		}
		if err := activeAccount(tx, uid); err != nil {
			if err == missing || err == unauthenticated {
				return problem(409, "The member list changed. Refresh and try again.")
			}
			return err
		}
	}
	return nil
}
func clearProfileKeys(tx *bolt.Tx, owner string) error {
	b := tx.Bucket([]byte(profileKeys))
	if b.Bucket([]byte(owner)) != nil {
		return b.DeleteBucket([]byte(owner))
	}
	return nil
}

// Lock stripes in a single order, including when two different IDs hash to
// the same stripe. All writers take file locks before the event-order lock.
func (s *server) lockProfileFiles(avatar, banner string) func() {
	if avatar == "" && banner == "" {
		return func() {}
	}
	if avatar == "" {
		return s.lockFile(banner)
	}
	if banner == "" {
		return s.lockFile(avatar)
	}
	a, b := fileStripe(avatar), fileStripe(banner)
	if a == b {
		return s.lockFile(avatar)
	}
	if a > b {
		a, b = b, a
	}
	s.locks[a].Lock()
	s.locks[b].Lock()
	return func() { s.locks[b].Unlock(); s.locks[a].Unlock() }
}

func profileFile(tx *bolt.Tx, bucket, uid, slot, fid string) (fileEntry, error) {
	entry, err := get[fileEntry](tx, bucket, fid)
	if err != nil {
		return fileEntry{}, err
	}
	if entry.From != uid || entry.To != "" || entry.Profile != slot || entry.File.ID != fid {
		return fileEntry{}, missing
	}
	return entry, nil
}

func (s *server) replaceProfileFile(tx *bolt.Tx, uid, slot, oldID, newID string) error {
	if oldID == newID {
		return nil
	}
	if newID != "" {
		entry, err := profileFile(tx, uploads, uid, slot, newID)
		if err != nil {
			return err
		}
		info, err := os.Stat(s.filePath(newID))
		if os.IsNotExist(err) {
			return problem(409, "The profile upload is missing. Reattach the file.")
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || entry.Offset != entry.File.Size || info.Size() != entry.File.Size {
			return problem(409, "Finish uploading the profile media before saving.")
		}
		if err := remove(tx, uploads, newID); err != nil {
			return err
		}
		if err := s.publishFile(tx, entry); err != nil {
			return err
		}
	}
	if oldID != "" {
		old, err := profileFile(tx, files, uid, slot, oldID)
		if err != nil {
			return err
		}
		if err := retireFile(tx, files, old.File); err != nil {
			return err
		}
	}
	return nil
}

func profileAccount(tx *bolt.Tx, who identity) (account, error) {
	if err := requireSession(tx, who); err != nil {
		return account{}, err
	}
	a, err := get[account](tx, accounts, who.UID)
	if err != nil {
		return account{}, err
	}
	if a.User.Revoked || a.Banned {
		return account{}, unauthenticated
	}
	return a, nil
}

func (s *server) setProfile(w http.ResponseWriter, r *http.Request, who identity) error {
	var in profileEdit
	if err := decodeBounded(w, r, &in, maxProfileRequest); err != nil {
		return err
	}
	if in.Avatar == nil || in.Banner == nil || in.Keys == nil {
		return problem(400, "Specify the avatar, banner and encrypted keys.")
	}
	avatar, banner := *in.Avatar, *in.Banner
	if (avatar != "" && !validID(avatar)) || (banner != "" && !validID(banner)) || (avatar != "" && avatar == banner) {
		return problem(400, "Invalid profile attachment IDs.")
	}
	if avatar == "" && banner == "" {
		if in.Box != "" || len(in.Keys) > 0 {
			return problem(400, "A cleared profile must have no metadata or keys.")
		}
	} else {
		if len(in.Box) > maxProfileBox {
			return problem(413, "Encrypted profile metadata exceeds 256 KiB.")
		}
		if !strings.HasPrefix(in.Box, "p1.") || !encoded(in.Box[3:]) || in.Keys[who.UID] == "" {
			return problem(400, "Encrypted profile metadata and your own key are required.")
		}
	}
	next := mediaProfile{Revision: id(), Avatar: avatar, Banner: banner, Box: in.Box}
	result, err := s.commitProfile(who, in, next)
	if err != nil {
		return err
	}
	s.cleanupRemoved()
	return respond(w, result)
}

func (s *server) commitProfile(who identity, in profileEdit, next mediaProfile) (profileReply, error) {
	unlock := s.lockProfileFiles(next.Avatar, next.Banner)
	defer unlock()
	s.events.Lock()
	defer s.events.Unlock()
	uid := who.UID
	var result profileReply
	err := s.db.Update(func(tx *bolt.Tx) error {
		a, err := profileAccount(tx, who)
		if err != nil {
			return err
		}
		old, err := loadProfile(tx, uid)
		if err != nil {
			return err
		}
		if in.Base != old.Revision {
			return staleProfile
		}
		if err = validateProfileKeys(tx, uid, in.Keys); err != nil {
			return err
		}
		// Neither old file is unlinked until both slots, all wraps, the
		// encrypted box and the directory revision have committed together.
		if err = s.replaceProfileFile(tx, uid, "avatar", old.Avatar, next.Avatar); err != nil {
			return err
		}
		if err = s.replaceProfileFile(tx, uid, "banner", old.Banner, next.Banner); err != nil {
			return err
		}
		if err = clearProfileKeys(tx, uid); err != nil {
			return err
		}
		if len(in.Keys) > 0 {
			b, err := tx.Bucket([]byte(profileKeys)).CreateBucket([]byte(uid))
			if err != nil {
				return err
			}
			for member, wrap := range in.Keys {
				if err = b.Put([]byte(member), []byte(wrap)); err != nil {
					return err
				}
			}
		}
		// A clear retains a fresh tombstone revision. A tab opened before
		// the first save cannot silently resurrect a subsequently cleared edit.
		if err = put(tx, profiles, uid, next); err != nil {
			return err
		}
		a.User.Profile = next.Revision
		if err = put(tx, accounts, uid, a); err != nil {
			return err
		}
		result, err = profileResponse(tx, next, uid, uid)
		return err
	})
	if err == nil {
		s.hub.profile(uid, next.Revision, nil)
	}
	return result, err
}

func (s *server) extendProfile(w http.ResponseWriter, r *http.Request, who identity) error {
	var in struct {
		Revision string            `json:"revision"`
		Keys     map[string]string `json:"keys"`
	}
	if err := decodeBounded(w, r, &in, maxProfileRequest); err != nil {
		return err
	}
	if !validID(in.Revision) || in.Keys == nil {
		return problem(400, "Specify the profile revision and encrypted keys.")
	}
	uid := who.UID
	added := []string{}
	var result profileReply
	s.events.Lock()
	err := s.db.Update(func(tx *bolt.Tx) error {
		if _, err := profileAccount(tx, who); err != nil {
			return err
		}
		p, err := loadProfile(tx, uid)
		if err != nil {
			return err
		}
		if p.Revision != in.Revision || p.Box == "" {
			return staleProfile
		}
		if err = validateProfileKeys(tx, uid, in.Keys); err != nil {
			return err
		}
		b := tx.Bucket([]byte(profileKeys)).Bucket([]byte(uid))
		if b == nil {
			return staleProfile
		}
		for member, wrap := range in.Keys {
			if existing := b.Get([]byte(member)); existing != nil {
				if string(existing) != wrap {
					return problem(409, "A profile key already exists for that member.")
				}
				continue
			}
			if err = b.Put([]byte(member), []byte(wrap)); err != nil {
				return err
			}
			added = append(added, member)
		}
		result, err = profileResponse(tx, p, uid, uid)
		return err
	})
	if err == nil && len(added) > 0 {
		s.hub.profile(uid, in.Revision, added)
	}
	s.events.Unlock()
	if err != nil {
		return err
	}
	return respond(w, result)
}

// Revoke both directions. Retire the removed member's profile files and
// delete their reader wrap from every other profile, preserving DM history.
func removeMemberProfiles(tx *bolt.Tx, uid string) error {
	p, err := loadProfile(tx, uid)
	if err != nil {
		return err
	}
	for slot, fid := range map[string]string{"avatar": p.Avatar, "banner": p.Banner} {
		if fid == "" {
			continue
		}
		entry, err := profileFile(tx, files, uid, slot, fid)
		if err != nil {
			return err
		}
		if err = retireFile(tx, files, entry.File); err != nil {
			return err
		}
	}
	if err = remove(tx, profiles, uid); err != nil {
		return err
	}
	if err = clearProfileKeys(tx, uid); err != nil {
		return err
	}
	b := tx.Bucket([]byte(profileKeys))
	var owners []string
	if err = b.ForEach(func(k, v []byte) error { owners = append(owners, string(k)); return nil }); err != nil {
		return err
	}
	for _, owner := range owners {
		if err = b.Bucket([]byte(owner)).Delete([]byte(uid)); err != nil {
			return err
		}
	}
	return nil
}
