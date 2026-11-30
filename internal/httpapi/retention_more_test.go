package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"hearth/internal/audit"
	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// TestRetentionLibraries: a space's library follows the space's own
// policy (O7 extended). Its retention days keep its deleted files from
// being deleted for good, by a person or by the daily expiry, for that
// long; an admin's legal hold on the space keeps its trash whatever its
// age and every version, leaves putting files in the trash alone, and
// refuses deleting the library, the space and the team it belongs to,
// until released; both audited.
func TestRetentionLibraries(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	olive := e.user("olive", false, "user")
	admin := e.client()
	must(t, admin.signin("boss", pw), 200)
	o := e.client()
	must(t, o.signin("olive", pw), 200)
	team := num(t, must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201).body["team"].(map[string]any), "id")
	e.app.Files.Invalidate(olive.ID)
	var space, lib int64
	var key string
	if err := e.app.Pool.QueryRow(ctx, `SELECT s.id, l.id, l.storage_key FROM spaces s JOIN space_libraries l ON l.space_id = s.id WHERE s.team_id = $1`, team).Scan(&space, &lib, &key); err != nil {
		t.Fatal(err)
	}
	trash := func() []any { return must(t, o.do("GET", "/api/v1/trash", nil), 200).body["items"].([]any) }
	trashed := func(name string) string {
		must(t, o.put("/Crew/"+name, "rota"), 200)
		must(t, o.do("DELETE", "/api/v1/files?path="+q("/Crew/"+name), nil), 204)
		for _, it := range trash() {
			if it := it.(map[string]any); it["name"] == name {
				return itoa(int64(it["id"].(float64)))
			}
		}
		t.Fatalf("%s not in the trash", name)
		return ""
	}
	sql := func(s string, args ...any) {
		t.Helper()
		if _, err := e.app.Pool.Exec(ctx, s, args...); err != nil {
			t.Fatal(err)
		}
	}
	expire := func() {
		t.Helper()
		if _, err := e.app.Files.ExpireTrash(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// The library's retention: 60 days keeps a 40-day-old deletion from
	// the person and from the expiry (TRASH_DAYS 30); without it, it goes.
	id := trashed("a.txt")
	sql(`UPDATE space_libraries SET retention_days = 60 WHERE id = $1`, lib)
	if r := o.do("DELETE", "/api/v1/trash/"+id, nil); r.status != 403 || r.code() != "kept" {
		t.Fatalf("deleted for good within the library's days: %d %s", r.status, r.raw)
	}
	sql(`UPDATE trash_items SET deleted_at = now() - interval '40 days'`)
	expire()
	if len(trash()) != 1 {
		t.Fatal("expired within the library's days")
	}
	sql(`UPDATE space_libraries SET retention_days = NULL WHERE id = $1`, lib)
	expire()
	if len(trash()) != 0 {
		t.Fatalf("kept past the library's days: %v", trash())
	}

	// An admin's legal hold on the space.
	must(t, o.do("PUT", "/api/v1/admin/holds/spaces/"+itoa(space), map[string]any{"reason": "x"}), 403)
	must(t, admin.do("PUT", "/api/v1/admin/holds/spaces/"+itoa(space), map[string]any{"reason": "Case 7"}), 204)
	sh := must(t, admin.do("GET", "/api/v1/admin/holds", nil), 200).body["spaces"].([]any)
	if len(sh) != 1 || sh[0].(map[string]any)["title"] != "Crew" || sh[0].(map[string]any)["reason"] != "Case 7" {
		t.Fatalf("held spaces: %v", sh)
	}
	id = trashed("b.txt") // to the trash still works
	sql(`UPDATE trash_items SET deleted_at = now() - interval '400 days'`)
	if r := o.do("DELETE", "/api/v1/trash/"+id, nil); r.status != 403 || r.code() != "legal_hold" {
		t.Fatalf("deleted for good under the space's hold: %d %s", r.status, r.raw)
	}
	expire()
	if len(trash()) != 1 {
		t.Fatal("expired under the space's hold")
	}
	for _, body := range []string{"one", "two", "three", "four"} {
		must(t, o.put("/Crew/v.txt", body), 200)
	}
	if vs := must(t, o.do("GET", "/api/v1/files/versions?path="+q("/Crew/v.txt"), nil), 200).body["versions"].([]any); len(vs) != 3 {
		t.Fatalf("library versions under a hold: %d", len(vs))
	}
	if r := o.do("DELETE", "/api/v1/teams/"+itoa(team), nil); r.status != 409 || r.code() != "legal_hold" {
		t.Fatalf("the team deleted under its space's hold: %d %s", r.status, r.raw)
	}
	if r := o.do("DELETE", "/api/v1/spaces/"+itoa(space)+"/libraries/"+itoa(lib), nil); r.status != 409 || r.code() != "legal_hold" {
		t.Fatalf("the library deleted under its space's hold: %d %s", r.status, r.raw)
	}

	// Released: the ordinary rules again, both recorded.
	must(t, admin.do("DELETE", "/api/v1/admin/holds/spaces/"+itoa(space), nil), 204)
	must(t, admin.do("DELETE", "/api/v1/admin/holds/spaces/"+itoa(space), nil), 404)
	must(t, o.do("DELETE", "/api/v1/trash/"+id, nil), 204)
	n := 0
	for _, en := range must(t, admin.do("GET", "/api/v1/admin/audit?prefix=admin.", nil), 200).body["entries"].([]any) {
		if en := en.(map[string]any); en["targetName"] == "Crew" && strings.HasPrefix(en["action"].(string), "admin.legal_hold") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("the space's hold recorded %d times", n)
	}
	must(t, o.do("DELETE", "/api/v1/teams/"+itoa(team), nil), 204)
}

// TestRetentionMailAndTalk: under a person's legal hold, a JMAP request
// through Hearth that destroys messages (Email/set destroy, a mailbox
// destroyed with its messages) is refused before it reaches any mailbox,
// while one that moves or reads is not; a Talk deletion (kind 3) is
// refused while a written message is not, and every sealed message
// stays; released, both work again.
func TestRetentionMailAndTalk(t *testing.T) {
	e := talkEnv(t)
	ctx := context.Background()
	a := newTalker(t, e, "alice")
	b := newTalker(t, e, "bob")
	room := createRoom(t, a, "direct", "", b.p.User)
	fps := map[int64]string{a.p.User: a.p.Fingerprint(), b.p.User: b.p.Fingerprint()}
	must(t, a.send(t, room, 1, "first", fps), 200)
	key := a.keys[roomKeyName(room, 1)]
	alice := talk.Person{ID: a.p.User, Username: "alice"}
	send := func(kind byte, n byte) error {
		client := make([]byte, 16) // a client id is 16 bytes
		client[15] = n
		body := a.p.Seal(key, talktest.Head{Kind: kind, Room: room, Generation: 1, Ref: 1, Client: client}, []byte(`{"v":1,"text":"x"}`))
		_, err := e.app.Talk.Send(ctx, alice, room, body, nil)
		return err
	}
	del := func(n byte) error { return send(talk.KindDelete, n) }
	destroy := `{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"a","destroy":["m1"]},"0"]]}`
	wipe := `{"using":["urn:ietf:params:jmap:mail"],"methodCalls":[["Mailbox/set",{"accountId":"a","destroy":["b1"],"onDestroyRemoveEmails":true},"0"]]}`
	move := `{"using":["urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"a","update":{"m1":{"mailboxIds":{"trash":true}}},"destroy":[]},"0"]]}`
	jmap := func(body string) resp { return a.client.do("POST", "/api/v1/mail/accounts/999999/jmap", []byte(body)) }

	if err := e.app.Policies.PutHold(ctx, audit.Actor{Name: "test"}, a.p.User, "Case 9"); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{destroy, wipe} {
		if r := jmap(body); r.status != 403 || r.code() != "legal_hold" {
			t.Fatalf("a destroy under a hold: %d %s", r.status, r.raw)
		}
	}
	if r := jmap(move); r.status != 404 { // no such mailbox: reached it
		t.Fatalf("a move under a hold: %d %s", r.status, r.raw)
	}
	if err := del(1); err != talk.ErrHeld {
		t.Fatalf("a Talk deletion under a hold: %v", err)
	}
	if err := send(1, 9); err != nil { // a written message still goes
		t.Fatalf("a message under a hold: %v", err)
	}

	if err := e.app.Policies.ReleaseHold(ctx, audit.Actor{Name: "test"}, a.p.User); err != nil {
		t.Fatal(err)
	}
	if r := jmap(destroy); r.status != 404 {
		t.Fatalf("a destroy after the hold: %d %s", r.status, r.raw)
	}
	if err := del(2); err != nil {
		t.Fatalf("a Talk deletion after the hold: %v", err)
	}
	var kept int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM talk_messages WHERE room_id = $1 AND kind = 1`, room).Scan(&kept); err != nil || kept != 2 {
		t.Fatalf("sealed messages kept: %d %v", kept, err)
	}
}
