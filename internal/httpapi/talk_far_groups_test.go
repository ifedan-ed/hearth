package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/talk"
)

// sweepFar has a server try the others again now.
func sweepFar(t *testing.T, e *env) {
	t.Helper()
	ctx := context.Background()
	for _, table := range []string{"talk_followers", "talk_gone"} {
		if _, err := e.app.Pool.Exec(ctx, "UPDATE "+table+" SET next_at = now()"); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.Talk.FarSweep(ctx); err != nil {
		t.Fatal(err)
	}
}

// inGroup is who is in a chat, "name role" by display name, as one of them
// is told.
func inGroup(t *testing.T, tk *talker, room int64) string {
	t.Helper()
	var out []string
	for _, m := range must(t, tk.do("GET", roomPath(room, ""), nil), 200).body["members"].([]any) {
		m := m.(map[string]any)
		name, _, _ := strings.Cut(strings.TrimPrefix(m["username"].(string), "@"), "@")
		out = append(out, name+" "+m["role"].(string))
	}
	return strings.Join(out, ", ")
}

// farGroupOf waits for a group of that name in the person's list.
func farGroupOf(t *testing.T, tk *talker, name string) int64 {
	t.Helper()
	var id int64
	soon(t, "the group "+name, func() bool {
		for _, r := range must(t, tk.do("GET", "/api/v1/talk/rooms", nil), 200).body["rooms"].([]any) {
			if m := r.(map[string]any); m["name"] == name && m["kind"] == "group" {
				id = int64(m["id"].(float64))
			}
		}
		return id != 0
	})
	return id
}

// TestTalkGroupsBetweenServers: a group on one server with people of two
// others: added, written in from everywhere, renamed, left, taken out of,
// through a time when a server is away, and deleted; its files and the
// files shared in it.
func TestTalkGroupsBetweenServers(t *testing.T) {
	ctx := context.Background()
	here, there, _ := twoServers(t, talkOn)
	third := anotherServer(t, 2, talkOn)
	dan, eve := newTalker(t, here, "dan"), newTalker(t, here, "eve")
	ana, bo, cy := newTalker(t, there, "ana"), newTalker(t, there, "bo"), newTalker(t, third, "cy")
	danAt := "dan@" + here.base
	member := map[*talker]int64{} // each one's number on Dan's server
	for tk, address := range map[*talker]string{ana: "ana@" + there.base, bo: "bo@" + there.base, cy: "cy@" + third.base} {
		at := startFar(t, dan.client, address)
		acceptFar(t, tk.client, danAt)
		soon(t, "accepted", func() bool { return peerOf(farRoom(t, dan.client, at))["state"] == nil })
		member[tk] = int64(peerOf(farRoom(t, dan.client, at))["user"].(float64))
	}
	send := func(tk *talker, room int64, kind int16, ref int64, payload string) int64 {
		t.Helper()
		return int64(must(t, tk.post(room, plainBody(room, tk.p.User, kind, ref, payload)), 200).body["seq"].(float64))
	}
	add := func(tk *talker, room int64, who ...*talker) resp {
		joiners := []map[string]any{}
		for _, w := range who {
			joiners = append(joiners, map[string]any{"user": member[w]})
		}
		return tk.do("POST", roomPath(room, "/members"), map[string]any{"joiners": joiners})
	}
	group := func(name string, standard bool) int64 {
		return int64(must(t, dan.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": name, "members": []int64{eve.p.User}, "standard": standard}), 200).body["id"].(float64))
	}

	// An ordinary group first, with things only this server has.
	at := group("Garden", true)
	dan.say(t, at, "Before anybody came")
	send(dan, at, 1, 0, `{"v":1,"card":{"kind":"note","title":"Seeds","url":"/notes/1"}}`)
	if r := add(eve, at, ana); r.status != 422 {
		t.Errorf("added by somebody they do not chat with: %d %s", r.status, r.raw)
	}
	secret := group("Secret", false)
	must(t, dan.send(t, secret, 1, "Between us two", map[int64]string{dan.p.User: dan.p.Fingerprint(), eve.p.User: eve.p.Fingerprint()}), 200)
	if r := add(dan, secret, ana); r.status != 409 || r.code() != "talk_standard_only" {
		t.Errorf("added to an Encrypted group: %d %s", r.status, r.raw)
	}

	// One server away: nobody is added, and the others keep nothing of it.
	start := third.stop(t)
	if r := add(dan, at, ana, cy); r.status != 409 || r.code() != "talk_server_away" {
		t.Fatalf("added while a server is away: %d %s", r.status, r.raw)
	}
	start()
	if got := inGroup(t, dan, at); got != "dan owner, eve member" {
		t.Fatalf("after nobody was added: %s", got)
	}
	soon(t, "the group nobody came into goes", func() bool {
		var n int
		if err := there.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_rooms WHERE kind = 'group'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0
	})

	// All at once: with what was written, everybody and their names.
	must(t, add(dan, at, ana, bo, cy), 204)
	in, cin := farGroupOf(t, ana, "Garden"), farGroupOf(t, cy, "Garden")
	if farGroupOf(t, bo, "Garden") != in {
		t.Fatal("two copies on one server")
	}
	all := "ana member, bo member, cy member, dan owner, eve member"
	for tk, room := range map[*talker]int64{dan: at, ana: in, cy: cin} {
		soon(t, "all five", func() bool { return inGroup(t, tk, room) == all })
	}
	soon(t, "what was written before", func() bool {
		return strings.Count(chatOf(t, there, in), "\n") == 2 && strings.Count(chatOf(t, third, cin), "\n") == 2
	})
	if got := chatOf(t, there, in); !strings.Contains(got, `"text":"Seeds"`) || strings.Contains(got, "card") {
		t.Errorf("a card of something only there: %s", got)
	}
	if v := farRoom(t, ana.client, in); v["elsewhere"] != true || v["far"] != true || v["unread"] != 2.0 {
		t.Errorf("the group at Ana's: %v", v)
	}
	if v := farRoom(t, dan.client, at); v["elsewhere"] != nil || v["far"] != true {
		t.Errorf("the group at Dan's: %v", v)
	}

	// Written from everywhere, the same everywhere.
	copies := func(what string, has string) {
		t.Helper()
		soon(t, what, func() bool {
			sizes := map[int]bool{}
			for _, c := range []struct {
				*env
				room int64
			}{{here, at}, {there, in}, {third, cin}} {
				got := chatOf(t, c.env, c.room)
				if !strings.Contains(got, has) {
					return false
				}
				sizes[strings.Count(got, "\n")] = true
			}
			return len(sizes) == 1
		})
	}
	first := ana.say(t, in, "From the second server")
	copies("Ana's words", "From the second server")
	send(cy, cin, talk.KindMessage, first, text("In a thread, from the third"))
	send(eve, at, talk.KindReaction, first, `{"v":1,"emoji":"🌱","on":true}`)
	send(ana, in, talk.KindEdit, first, text("From the other server"))
	copies("the edit", "From the other server")
	if r := cy.post(cin, plainBody(cin, cy.p.User, talk.KindEdit, first, text("No"))); r.status != 403 {
		t.Errorf("another's message edited: %d", r.status)
	}
	soon(t, "one unread for Bo", func() bool { return farRoom(t, bo.client, in)["unread"] == 3.0 })

	// Looked after where it was made; the others follow.
	for what, r := range map[string]resp{
		"renamed":   ana.do("PUT", roomPath(in, "/about"), map[string]any{"name": "Mine", "description": ""}),
		"added":     ana.do("POST", roomPath(in, "/members"), map[string]any{"joiners": []map[string]any{{"user": bo.p.User}}}),
		"asked":     cy.post(cin, plainBody(cin, cy.p.User, 1, 0, `{"v":1,"poll":{"question":"When?"}}`)),
		"a sticker": cy.post(cin, plainBody(cin, cy.p.User, 1, 0, `{"v":1,"pic":{"id":0,"key":"","name":"x"},"sticker":{"id":1,"set":1}}`)),
	} {
		if r.status != 409 || r.code() != "talk_only_here" {
			t.Errorf("%s: %d %s", what, r.status, r.raw)
		}
	}
	must(t, eve.do("PUT", roomPath(at, "/about"), map[string]any{"name": "Garden club", "description": "Every Thursday"}), 204)
	if _, err := here.app.Pool.Exec(ctx, "INSERT INTO talk_room_pictures (room_id, mime, data) VALUES ($1, 'image/webp', 'picture')", at); err != nil {
		t.Fatal(err)
	}
	must(t, eve.do("PUT", roomPath(at, "/about"), map[string]any{"name": "Garden club", "description": "Every Friday"}), 204)
	for tk, room := range map[*talker]int64{ana: in, cy: cin} {
		soon(t, "the new name and picture", func() bool {
			v := farRoom(t, tk.client, room)
			return v["name"] == "Garden club" && v["description"] == "Every Friday" && v["picture"] != nil
		})
		if res, b := tk.raw("GET", "/api/v1/talk/pictures/"+itoa(room), nil, nil); res.StatusCode != 200 || string(b) != "picture" {
			t.Errorf("the picture: %d %s", res.StatusCode, b)
		}
	}

	// A file: kept on the group's server, fetched where it is opened.
	upload := func(tk *talker, room int64, data []byte) int64 {
		t.Helper()
		res, b := tk.raw("POST", roomPath(room, "/attachments"), bytes.NewReader(data), map[string]string{"Content-Type": "application/octet-stream"})
		if res.StatusCode != 200 {
			t.Fatalf("an attachment: %d %s", res.StatusCode, b)
		}
		var id int64
		if _, err := fmt.Sscanf(string(b[bytes.Index(b, []byte(`"id":`)):]), `"id":%d`, &id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	fileOf := func(tk *talker, room, seq int64) int64 {
		t.Helper()
		var id int64
		soon(t, "the file's message", func() bool {
			f, _ := payloads(t, tk.client, roomPath(room, "/messages"), nil)[seq]["file"].(map[string]any)
			if f != nil {
				id = int64(f["id"].(float64))
			}
			return id != 0
		})
		return id
	}
	for _, from := range []struct {
		*talker
		room int64
	}{{ana, in}, {eve, at}} {
		data := sealed(t, bytes.Repeat([]byte("plan "), 50_000))
		id := upload(from.talker, from.room, data)
		seq := int64(must(t, from.do("POST", roomPath(from.room, "/messages"), map[string]any{"media": "file", "body": plainBody(from.room, from.p.User, 1, 0,
			fmt.Sprintf(`{"v":1,"file":{"id":%d,"key":"a","mime":"application/pdf","name":"Plan.pdf","size":9}}`, id))}), 200).body["seq"].(float64))
		for _, to := range []struct {
			*talker
			room int64
		}{{dan, at}, {bo, in}, {cy, cin}, {cy, cin}} {
			got, b := to.raw("GET", roomPath(to.room, "/attachments/"+itoa(fileOf(to.talker, to.room, seq))), nil, nil)
			if got.StatusCode != 200 || !bytes.Equal(b, data) {
				t.Errorf("the file opened: %d, %d bytes of %d", got.StatusCode, len(b), len(data))
			}
			if raw := must(t, to.do("GET", roomPath(to.room, "/media?kind=file"), nil), 200).raw; !strings.Contains(string(raw), fmt.Sprintf(`"seq":%d`, seq)) {
				t.Errorf("the file is not among the chat's files: %s", raw)
			}
		}
	}
	if r := cy.post(cin, plainBody(cin, cy.p.User, 1, 0, `{"v":1,"file":{"id":99999,"key":"a","name":"x"}}`)); r.status != 404 {
		t.Errorf("a file that is not there: %d %s", r.status, r.raw)
	}

	// A file of Files, shared with the two others: each opens it in their own.
	must(t, ana.put("/tide.txt", "high at six"), 200)
	shares := map[string]string{}
	for _, to := range []string{danAt, "cy@" + third.base} {
		shares[to] = itoa(int64(must(t, ana.do("POST", "/api/v1/shares", map[string]any{"path": "/tide.txt", "type": "remote", "with": to, "permissions": 1}), 201).body["id"].(float64)))
	}
	file := int64(must(t, ana.do("GET", "/api/v1/files/stat?path=/tide.txt", nil), 200).body["id"].(float64))
	card := send(ana, in, 1, 0, fmt.Sprintf(`{"v":1,"card":{"kind":"file","title":"tide.txt","url":"/files/id/%d","file":%d,"path":"/tide.txt","by":%d,"shares":{%q:%q,%q:%q}}}`,
		file, file, ana.p.User, danAt, shares[danAt], "cy@"+third.base, shares["cy@"+third.base]))
	for _, to := range []struct {
		*talker
		room int64
		at   string
	}{{dan, at, danAt}, {cy, cin, "cy@" + third.base}} {
		var c map[string]any
		soon(t, "the card", func() bool {
			c, _ = payloads(t, to.client, roomPath(to.room, "/messages"), nil)[card]["card"].(map[string]any)
			return c != nil
		})
		home, _ := c["home"].(map[string]any)
		if c["file"] != nil || c["path"] != nil || c["url"] != "/files/shared" || home["by"] != "ana@"+there.base {
			t.Errorf("the card elsewhere: %v", c)
		}
		got := must(t, to.do("GET", "/api/v1/shares/remote", nil), 200).body["shares"].([]any)
		if len(got) != 1 {
			t.Fatalf("shared: %v", got)
		}
		s := got[0].(map[string]any)
		if s["accepted"] != true || s["remoteId"] != shares[to.at] || s["owner"] != home["by"] {
			t.Errorf("the share: %v", s)
		}
		if res, b := to.raw("GET", "/api/v1/files/content?path="+q(s["path"].(string)), nil, nil); res.StatusCode != 200 || string(b) != "high at six" {
			t.Errorf("the file opened: %d %s", res.StatusCode, b)
		}
	}
	if c := payloads(t, bo.client, roomPath(in, "/messages"), nil)[card]["card"].(map[string]any); c["url"] != "/files/id/"+itoa(file) || c["file"] != float64(file) {
		t.Errorf("the card where the file is: %v", c)
	}

	// Bo leaves, Eve is taken out while a server is away: all hear of it.
	bo.say(t, in, "Bye")
	must(t, bo.do("DELETE", roomPath(in, "/members/"+itoa(bo.p.User)), nil), 204)
	soon(t, "Bo left", func() bool { return inGroup(t, cy, cin) == "ana member, cy member, dan owner, eve member" })
	start = third.stop(t)
	must(t, dan.do("DELETE", roomPath(at, "/members/"+itoa(eve.p.User)), nil), 204)
	dan.say(t, at, "Eve has gone")
	start()
	soon(t, "Eve left", func() bool { sweepFar(t, here); return inGroup(t, cy, cin) == "ana member, cy member, dan owner" })
	copies("written meanwhile", "Eve has gone")
	// What they wrote keeps their name, on the host and at the others.
	for tk, room := range map[*talker]int64{dan: at, cy: cin} {
		if got := writersOf(t, tk, room); !strings.Contains(got, "bo") || !strings.Contains(got, "eve") || strings.Contains(got, "?") {
			t.Errorf("the writers' names once two left: %s", got)
		}
	}

	// Ana is taken out: nothing of it stays there, and she comes back to all
	// of it.
	must(t, dan.do("DELETE", roomPath(at, "/members/"+itoa(member[ana])), nil), 204)
	soon(t, "gone at Ana's", func() bool {
		var n int
		if err := there.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_rooms WHERE id = $1", in).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0 && farRoom(t, ana.client, in) == nil
	})
	soon(t, "her server is told no more", func() bool {
		var n int
		if err := here.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_followers WHERE room_id = $1", at).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	})
	must(t, add(dan, at, ana), 204)
	in = farGroupOf(t, ana, "Garden club")
	copies("back in it", "From the other server")

	// Deleted by its owner: gone everywhere, but where somebody's words are
	// kept, until they need not be.
	if _, err := third.app.Pool.Exec(ctx, "INSERT INTO legal_holds (user_id) VALUES ($1)", cy.p.User); err != nil {
		t.Fatal(err)
	}
	must(t, dan.do("DELETE", roomPath(at, "?for=everyone"), nil), 204)
	soon(t, "deleted at Ana's", func() bool { return farRoom(t, ana.client, in) == nil })
	time.Sleep(200 * time.Millisecond)
	if farRoom(t, cy.client, cin) == nil {
		t.Error("a chat under a hold was deleted")
	}
	if _, err := third.app.Pool.Exec(ctx, "DELETE FROM legal_holds"); err != nil {
		t.Fatal(err)
	}
	sweepFar(t, here)
	if farRoom(t, cy.client, cin) != nil {
		t.Error("a deleted group is still at Cy's")
	}
	var left int
	if err := here.app.Pool.QueryRow(ctx, "SELECT count(*) FROM talk_gone").Scan(&left); err != nil || left != 0 {
		t.Errorf("servers still to be told: %d %v", left, err)
	}
}
