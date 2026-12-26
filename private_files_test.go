package main

import (
	"bytes"
	"slices"
	"testing"
)

func TestOwnerOnlyFileAccess(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	owner, limited, other := f.friends(t)
	data := sealedCloudBytes(80)
	legacy := f.stageChat(t, limited, other.uid, data, len(data))
	old := f.publishDM(t, limited, other, legacy)
	group := f.chatGroup(t, owner, limited, other)
	groupFile := f.stageChat(t, other, group.ID, data, len(data))
	f.groupPost(t, other, group, "file", groupFile)
	pending := map[actor]string{
		limited: f.stageChat(t, limited, other.uid, data, 20),
		other:   f.stageChat(t, other, limited.uid, data, 20),
		owner:   f.stageChat(t, owner, group.ID, data, 20),
	}
	f.stop()
	check(t, setMemberVisibility(cfg.dir, "Bob", true))
	f = startFixture(t, cfg)

	// Cached IDs must not reopen old chats, media or pending uploads.
	for who, peer := range map[actor]actor{limited: other, other: limited} {
		f.request(t, who, "GET", "/api/messages?peer="+peer.uid, nil, 404)
		f.request(t, who, "POST", "/api/messages", obj{"peer": peer.uid, "text": envelope("blocked")}, 404)
		f.request(t, who, "POST", "/api/read", obj{"peer": peer.uid, "id": old.ID}, 404)
		f.request(t, who, "DELETE", "/api/messages/"+old.ID+"?peer="+peer.uid, nil, 404)
		f.request(t, who, "POST", "/api/uploads", obj{"peer": peer.uid, "size": 100}, 404)
		f.request(t, who, "DELETE", "/api/users/"+peer.uid, nil, 404)
	}
	for who, fid := range pending {
		for _, id := range []string{legacy, groupFile} {
			f.request(t, who, "GET", "/api/files/"+id, nil, 404, "Range", "bytes=1-2")
			f.request(t, who, "HEAD", "/api/files/"+id, nil, 404)
		}
		if len(f.cloudStorage(t, who).Pending) != 0 {
			t.Fatal("inaccessible reservation visible in storage")
		}
		path := "/api/uploads/" + fid
		f.request(t, who, "GET", path, nil, 404)
		f.request(t, who, "PATCH", path, data[20:], 404, "Upload-Offset", "20")
		f.request(t, who, "DELETE", path, nil, 404)
	}
	for from, to := range map[actor]actor{limited: owner, owner: limited} {
		fid := f.stageChat(t, from, to.uid, data, len(data))
		if p := f.cloudStorage(t, from).Pending; len(p) != 1 || p[0].ID != fid {
			t.Fatal("expected only the accessible direct upload")
		}
		f.publishDM(t, from, to, fid)
		if got := f.request(t, to, "GET", "/api/files/"+fid, nil, 206, "Range", "bytes=1-2"); !bytes.Equal(got.body, data[1:3]) {
			t.Fatal("private media range did not survive publication")
		}
		f.request(t, other, "GET", "/api/files/"+fid, nil, 404)
	}

	f.stop()
	check(t, setMemberVisibility(cfg.dir, "Bob", false))
	f = startFixture(t, cfg)
	for _, id := range []string{legacy, groupFile} {
		if got := f.request(t, other, "GET", "/api/files/"+id, nil, 200); !bytes.Equal(got.body, data) {
			t.Fatal("visibility change altered prior file")
		}
	}
	for who, fid := range pending {
		if p := as[offsetResponse](t, f.request(t, who, "GET", "/api/uploads/"+fid, nil, 200)); p.Offset != 20 {
			t.Fatal("visibility change altered prior upload")
		}
	}
}

func TestOwnerOnlyProfileGrants(t *testing.T) {
	cfg := configuration{dir: t.TempDir()}
	f := startFixture(t, cfg)
	owner, limited, other := f.friends(t)
	profiles := map[actor]profileReply{}
	for _, who := range []actor{limited, other} {
		avatar := f.profileUpload(t, who, "avatar", sealedCloudBytes(80))
		profiles[who] = f.writeProfile(t, who, editProfile("", avatar, "", owner, other, limited))
	}
	f.stop()
	check(t, setMemberVisibility(cfg.dir, "Bob", true))
	f = startFixture(t, cfg)
	for author, reader := range map[actor]actor{limited: other, other: limited} {
		saved := profiles[author]
		unknown := id()
		hidden := f.request(t, reader, "GET", "/api/profile/"+author.uid, nil, 404)
		absent := f.request(t, reader, "GET", "/api/profile/"+unknown, nil, 404)
		if !bytes.Equal(hidden.body, absent.body) {
			t.Fatal("profile reveals whether a hidden account exists")
		}
		f.request(t, reader, "GET", "/api/files/"+saved.Avatar, nil, 404)
		if p := f.readProfile(t, owner, author); p.Wrap != envelope(owner.uid) || p.Avatar != saved.Avatar {
			t.Fatal("owner lost an existing profile grant")
		}
		f.request(t, owner, "GET", "/api/files/"+saved.Avatar, nil, 200)
		for _, denied := range []actor{reader, {uid: unknown}} {
			patch := obj{"revision": saved.Revision, "keys": obj{denied.uid: envelope(denied.uid)}}
			f.request(t, author, "PATCH", "/api/profile", patch, 404)
			f.request(t, author, "PUT", "/api/profile", editProfile(saved.Revision, saved.Avatar, "", author, denied), 404)
		}
		updated := f.writeProfile(t, author, editProfile(saved.Revision, saved.Avatar, "", author))
		if !slices.Equal(*updated.Missing, []string{owner.uid}) {
			t.Fatal("profile key request revealed an inaccessible member")
		}
		grant := obj{"revision": updated.Revision, "keys": obj{owner.uid: envelope(owner.uid)}}
		f.request(t, author, "PATCH", "/api/profile", grant, 200)
		f.request(t, owner, "GET", "/api/files/"+saved.Avatar, nil, 200)
	}
	avatar := f.profileUpload(t, owner, "avatar", sealedCloudBytes(80))
	f.writeProfile(t, owner, editProfile("", avatar, "", owner, limited, other))
	for who, hidden := range map[actor]actor{limited: other, other: limited} {
		reply := f.request(t, who, "GET", "/api/profile/"+owner.uid, nil, 200)
		p := as[profileReply](t, reply)
		if p.Missing != nil || p.Wrap != envelope(who.uid) || bytes.Contains(reply.body, []byte(hidden.uid)) || bytes.Contains(reply.body, []byte(envelope(hidden.uid))) {
			t.Fatal("owner profile disclosed another reader's identity or key")
		}
		f.request(t, who, "GET", "/api/files/"+avatar, nil, 200)
	}
}
