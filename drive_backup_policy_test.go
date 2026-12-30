package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func policySnapshot(t *testing.T, f *fixture) string {
	t.Helper()
	var out bytes.Buffer
	check(t, f.app.db.View(func(tx *bolt.Tx) error {
		return f.app.writeBackup(t.Context(), tx, &out)
	}))
	if !strings.Contains(strings.SplitN(out.String(), "\n", 2)[0], policyBackupVersion) {
		t.Fatal("older readers could silently discard moderation policies")
	}
	return out.String()
}

func restorePolicySnapshot(t *testing.T, source, data string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	local, err := os.OpenRoot(filepath.Join(source, "files"))
	check(t, err)
	defer local.Close()
	check(t, os.Mkdir(filepath.Join(dir, "files"), 0700))
	output, err := os.OpenRoot(filepath.Join(dir, "files"))
	check(t, err)
	defer output.Close()
	db, err := bolt.Open(filepath.Join(dir, "harmony.db"), 0600, nil)
	check(t, err)
	defer db.Close()
	restore := backupRestore{ctx: t.Context(), local: local, output: output}
	return dir, restore.readSnapshot(db, bufio.NewScanner(strings.NewReader(data)))
}

func TestBackupMemberPolicies(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, c := f.friends(t)
	g := f.chatGroup(t, a, b, c)
	first := f.groupPost(t, b, g, "first", "")
	f.request(t, b, "POST", "/api/read", obj{"peer": g.ID, "id": first.ID}, 200)
	second := f.groupPost(t, c, g, "second", "")
	avatar := f.profileUpload(t, a, "avatar", make([]byte, 64))
	f.writeProfile(t, a, editProfile("", avatar, "", a, b, c))
	f.request(t, a, "POST", "/api/block", obj{"id": c.uid, "blocked": true}, 200)
	for _, action := range []string{"mute", "deafen", "ban"} {
		f.request(t, a, "POST", "/api/moderate", obj{"id": b.uid, "action": action}, 200)
	}
	fid := f.stageChat(t, c, g.ID, make([]byte, 45), 45)
	gap := f.groupPost(t, c, f.chat(t, c, g.ID), "during ban", fid)
	check(t, f.app.db.Update(func(tx *bolt.Tx) error {
		admin, err := get[account](tx, accounts, c.uid)
		if err != nil {
			return err
		}
		admin.Admin = true
		return put(tx, accounts, c.uid, admin)
	}))

	data := policySnapshot(t, f)
	bad := strings.Replace(data, string(gap.Audience), "", 1)
	if _, err := restorePolicySnapshot(t, f.app.dir, bad); !errors.Is(err, backupInvalid) {
		t.Fatal("accepted group attachment with inconsistent audience")
	}
	dir, err := restorePolicySnapshot(t, f.app.dir, data)
	check(t, err)
	r := startFixture(t, configuration{dir: dir})
	check(t, r.app.db.View(func(tx *bolt.Tx) error {
		banned, err := get[account](tx, accounts, b.uid)
		check(t, err)
		admin, err := get[account](tx, accounts, c.uid)
		check(t, err)
		if !banned.Banned || !banned.Muted || !banned.Deafened || !admin.isAdmin() {
			t.Fatal("lost moderation state")
		}
		if !hasBlock(tx, a.uid, c.uid) || hasBlock(tx, c.uid, a.uid) {
			t.Fatal("block direction changed")
		}
		state, err := loadSummary(tx, b.uid, g.ID)
		check(t, err)
		if state.Read != first.ID || state.Last == nil || state.Last.ID != second.ID || state.Unread != 1 {
			t.Fatal("lost banned reader's cursor or restored a post without a matching envelope")
		}
		return nil
	}))
	a.cookie = r.request(t, actor{}, "POST", "/api/login", signup("Alice", ""), 200).cookie
	c.cookie = r.request(t, actor{}, "POST", "/api/login", signup("Eve", ""), 200).cookie
	r.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 401)
	r.request(t, c, "POST", "/api/messages", obj{"peer": a.uid, "text": envelope("unwanted")}, 403)
	if state := r.chat(t, a, g.ID); state.Last == nil || state.Last.ID != first.ID || state.Unread != 1 {
		t.Fatal("restored group preview includes a blocked author")
	}
	r.request(t, c, "POST", "/api/moderate", obj{"id": b.uid, "action": "unban"}, 200)
	b.cookie = r.request(t, actor{}, "POST", "/api/login", signup("Bob", ""), 200).cookie
	if p := r.readProfile(t, b, a); p.Wrap != envelope(b.uid) || p.Avatar != avatar {
		t.Fatal("temporarily banned reader lost a profile key")
	}
	r.request(t, b, "GET", "/api/files/"+fid, nil, 404)
	r.request(t, a, "GET", "/api/files/"+fid, nil, 404)
	r.request(t, c, "GET", "/api/files/"+fid, nil, 200)
	r.request(t, a, "POST", "/api/block", obj{"id": c.uid, "blocked": false}, 200)
	r.request(t, a, "GET", "/api/files/"+fid, nil, 200)
}

func TestBackupBlockValidationAndLegacyImport(t *testing.T) {
	f := startFixture(t, configuration{})
	a, b, _ := f.friends(t)
	legacy := strings.Replace(policySnapshot(t, f), policyBackupVersion, backupVersion, 1)
	dir, err := restoreInviteSnapshot(t, []byte(legacy))
	check(t, err)
	r := startFixture(t, configuration{dir: dir})
	a.cookie = r.request(t, actor{}, "POST", "/api/login", signup("Alice", ""), 200).cookie
	r.request(t, a, "POST", "/api/block", obj{"id": b.uid, "blocked": true}, 200)
	data := policySnapshot(t, r)
	key := a.uid + b.uid
	block := `{"kind":"block","key":"` + key + `"}`
	for _, change := range [][2]string{
		{policyBackupVersion, backupVersion},
		{key, a.uid + a.uid},
		{key, a.uid + id()},
		{key, "bad"},
		{block, block + "\n" + block},
	} {
		bad := strings.Replace(data, change[0], change[1], 1)
		if bad == data {
			t.Fatal("expected a block record in the snapshot")
		}
		if _, err := restoreInviteSnapshot(t, []byte(bad)); !errors.Is(err, backupInvalid) {
			t.Fatal("accepted invalid block record or incompatible backup header")
		}
	}
}
