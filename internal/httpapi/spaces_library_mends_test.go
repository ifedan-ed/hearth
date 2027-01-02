package httpapi_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"hearth/internal/files"
)

// Discarding a check-out gives back the very content it began with,
// however many saves were made since and where the library asks for
// check-out; when that content is gone the file stays checked out.
func TestSpaceDiscardCheckOut(t *testing.T) {
	w := newSpaceWorld(t)
	ctx, fs := context.Background(), w.e.app.Files
	member := files.User{ID: w.memberID}
	lib := num(t, obj(list(must(t, w.owner.do("GET", w.base+"/contents", nil), 200), "libraries")[0]), "id")
	lb := w.base + "/libraries/" + itoa(lib)
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true, "requireCheckout": true}), 200)
	hour := time.Now().Add(-3 * time.Hour).Truncate(time.Hour)
	write := func(path, text string, at time.Time) {
		t.Helper()
		if _, _, err := fs.Write(ctx, member, "/Crew"+path, strings.NewReader(text), int64(len(text)), files.WriteOptions{MTime: at}); err != nil {
			t.Fatal(err)
		}
	}
	in := func(path string) map[string]any { return map[string]any{"path": path} }
	read := func(path string) string {
		return string(must(t, w.member.do("GET", lb+"/content?path="+path, nil), 200).raw)
	}
	for i, c := range []*client{w.member, w.owner} { // the holder, and an owner taking it back
		path := fmt.Sprintf("/d%d.txt", i)
		write(path, "older", hour.Add(-2*time.Hour))
		must(t, w.member.do("POST", lb+"/checkout", in(path)), 200)
		write(path, "at check-out", hour.Add(5*time.Minute))
		must(t, w.member.do("POST", lb+"/checkin", in(path)), 200)
		must(t, w.member.do("POST", lb+"/checkout", in(path)), 200)
		for m := 10; m <= 40; m += 10 { // one hour, of which history keeps one
			write(path, fmt.Sprint("change ", m), hour.Add(time.Duration(m)*time.Minute))
		}
		must(t, c.do("POST", lb+"/discard", in(path)), 200)
		if got := read(path); got != "at check-out" {
			t.Errorf("%s discarded: %q", path, got)
		}
	}

	write("/gone.txt", "first", hour)
	must(t, w.member.do("POST", lb+"/checkout", in("/gone.txt")), 200)
	write("/gone.txt", "second", hour.Add(time.Minute))
	if _, err := w.e.app.Pool.Exec(ctx, "DELETE FROM file_versions v USING fs_entries e WHERE e.id = v.file_id AND e.name = 'gone.txt'"); err != nil {
		t.Fatal(err)
	}
	if r := w.member.do("POST", lb+"/discard", in("/gone.txt")); r.status != 409 || r.code() != "checkout_version_gone" {
		t.Fatalf("discarded to a version not kept: %d %s", r.status, r.raw)
	}
	if d := must(t, w.member.do("GET", lb+"/doc?path=/gone.txt", nil), 200); d.body["checkedOutBy"] == nil || read("/gone.txt") != "second" {
		t.Errorf("after a refused discard: %s", d.raw)
	}
}

// A space whose library a hold or retention keeps is not deleted, by its
// manager or an admin.
func TestSpaceDeleteKeepsHeldLibraries(t *testing.T) {
	w := newSpaceWorld(t)
	w.e.user("root", true, "user")
	ad := w.e.client()
	must(t, ad.signin("root", pw), 200)
	id := num(t, must(t, w.member.do("POST", "/api/v1/spaces", map[string]any{"title": "Records", "template": "blank"}), 201).body, "id")
	b := "/api/v1/spaces/" + itoa(id)
	lib := num(t, must(t, w.member.do("POST", b+"/libraries", map[string]any{"title": "Deeds"}), 201).body, "id")
	lb := b + "/libraries/" + itoa(lib)
	must(t, w.member.do("PUT", lb+"/content?path=/deed.txt", []byte("deed")), 200)
	for code, rule := range map[string]map[string]any{
		"held":     {"title": "Deeds", "hold": true},
		"retained": {"title": "Deeds", "retentionDays": 365},
	} {
		must(t, w.member.do("PUT", lb, rule), 200)
		for who, r := range map[string]resp{"manager": w.member.do("DELETE", b, nil), "admin": ad.do("DELETE", "/api/v1/admin/spaces/"+itoa(id), nil)} {
			if r.status != 423 || r.code() != code {
				t.Errorf("%s, %s: %d %s", code, who, r.status, r.raw)
			}
		}
	}
	must(t, w.member.do("PUT", lb, map[string]any{"title": "Deeds"}), 200)
	// One file held, or checked out by another, keeps the library and the
	// space too.
	kept := func(code string) {
		t.Helper()
		for _, path := range []string{lb, b} {
			if r := w.member.do("DELETE", path, nil); r.status != 423 || r.code() != code {
				t.Errorf("%s, one file: %d %s", code, r.status, r.raw)
			}
		}
	}
	must(t, w.member.do("POST", lb+"/hold", map[string]any{"path": "/deed.txt", "on": true}), 200)
	kept("held")
	must(t, w.member.do("POST", lb+"/hold", map[string]any{"path": "/deed.txt", "on": false}), 200)
	if _, err := w.e.app.Pool.Exec(t.Context(), "UPDATE space_doc_meta SET checked_out_by = $1, checked_out_at = now() WHERE library_id = $2", w.ownerID, lib); err != nil {
		t.Fatal(err)
	}
	kept("checked_out")
	if _, err := w.e.app.Pool.Exec(t.Context(), "UPDATE space_doc_meta SET checked_out_by = NULL, checked_out_at = NULL WHERE library_id = $1", lib); err != nil {
		t.Fatal(err)
	}
	must(t, w.member.do("DELETE", b, nil), 204)
}

// A team is not deleted with a held file in its space, nor the account of
// its only member.
func TestTeamDeleteKeepsHeldFiles(t *testing.T) {
	w := newSpaceWorld(t)
	w.e.user("root", true, "user")
	ad := w.e.client()
	must(t, ad.signin("root", pw), 200)
	team := num(t, obj(must(t, w.member.do("POST", "/api/v1/teams", map[string]any{"name": "Archive"}), 201).body["team"]), "id")
	sql := func(q string) {
		t.Helper()
		if tag, err := w.e.app.Pool.Exec(t.Context(), q, team); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("%v: %v", tag, err)
		}
	}
	must(t, w.member.put("/Archive/deed.txt", "deed"), 200)
	sql(`INSERT INTO space_doc_meta (file_id, library_id, hold) SELECT e.id, l.id, true FROM space_libraries l JOIN spaces s ON s.id = l.space_id
		JOIN fs_entries e ON e.storage_key = l.storage_key AND e.name = 'deed.txt' WHERE s.team_id = $1 ON CONFLICT (file_id) DO UPDATE SET hold = true`)
	if r := w.member.do("DELETE", "/api/v1/teams/"+itoa(team), nil); r.status != 423 || r.code() != "held" {
		t.Errorf("team with a held file: %d %s", r.status, r.raw)
	}
	var id int64
	if err := w.e.app.Pool.QueryRow(t.Context(), "SELECT user_id FROM team_members WHERE team_id = $1", team).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if r := ad.do("DELETE", "/api/v1/admin/users/"+itoa(id), nil); r.status != 409 || r.code() != "legal_hold" {
		t.Errorf("account of its only member: %d %s", r.status, r.raw)
	}
	sql(`UPDATE space_doc_meta SET hold = false WHERE library_id IN (SELECT l.id FROM space_libraries l JOIN spaces s ON s.id = l.space_id WHERE s.team_id = $1)`)
	sql(`UPDATE space_libraries SET retention_days = 30 FROM spaces s WHERE s.id = space_id AND s.team_id = $1`)
	if r := ad.do("DELETE", "/api/v1/admin/users/"+itoa(id), nil); r.status != 409 || r.code() != "legal_hold" {
		t.Errorf("account of its only member, retention: %d %s", r.status, r.raw)
	}
	sql(`UPDATE space_libraries SET retention_days = NULL FROM spaces s WHERE s.id = space_id AND s.team_id = $1`)
	must(t, w.member.do("DELETE", "/api/v1/teams/"+itoa(team), nil), 204)
}

// A manager who cannot read the hub their space is in may still save its
// settings; joining such a hub is refused.
func TestSpaceKeepsAHubItsManagerCannotRead(t *testing.T) {
	w := newSpaceWorld(t)
	hub := num(t, must(t, w.stranger.do("POST", "/api/v1/spaces", map[string]any{"title": "Closed hub", "template": "blank"}), 201).body, "id")
	must(t, w.stranger.do("PUT", "/api/v1/spaces/"+itoa(hub), map[string]any{"title": "Closed hub", "isHub": true}), 200)
	edit := map[string]any{"title": "Crew", "description": "Sails", "hubId": hub}
	must(t, w.owner.do("PUT", w.base, edit), 422)
	if _, err := w.e.app.Pool.Exec(t.Context(), "UPDATE spaces SET hub_id = $1 WHERE id = $2", hub, w.space); err != nil {
		t.Fatal(err)
	}
	if r := must(t, w.owner.do("PUT", w.base, edit), 200); num(t, r.body, "hubId") != hub {
		t.Errorf("the hub is not kept: %s", r.raw)
	}
}

// Thirty newer pages somebody may not see do not hide one they may.
func TestSpaceSearchPastHiddenPages(t *testing.T) {
	w := newSpaceWorld(t)
	page := func(title string) int64 {
		return num(t, must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": title, "content": wikiText("lanternword")}), 201).body, "id")
	}
	page("Shown")
	for i := range 31 {
		must(t, w.owner.do("PUT", w.base+"/permissions", map[string]any{"object": map[string]any{"kind": "page", "id": page(fmt.Sprint("Hidden ", i))},
			"grants": []any{map[string]any{"kind": "user", "id": w.ownerID, "level": "full"}}}), 200)
	}
	for _, c := range []*client{w.visitor, w.member} {
		hits := list(must(t, c.do("GET", w.base+"/search?q=lanternword", nil), 200), "hits")
		if len(hits) != 1 || obj(hits[0])["title"] != "Shown" {
			t.Errorf("hits: %v", hits)
		}
	}
}

// pngPreviewer previews pictures as their own bytes.
type pngPreviewer struct{ fakePreviewer }

func (*pngPreviewer) Supported(mime string) bool { return mime == "image/png" }

// The public page keeps the approved picture while a newer one waits, and
// its search takes a long line in any alphabet.
func TestSpacePublicPictureAndLongSearch(t *testing.T) {
	w := newSpaceWorld(t)
	w.e.app.Files.SetPreviewer(&pngPreviewer{})
	lib := num(t, must(t, w.owner.do("POST", w.base+"/libraries", map[string]any{"title": "Pictures", "contentApproval": true}), 201).body, "id")
	lb := w.base + "/libraries/" + itoa(lib)
	put := func(text string) {
		t.Helper()
		must(t, w.member.do("PUT", lb+"/content?path=/boat.png", append(tinyPNG(), text...)), 200)
	}
	put("first")
	page := must(t, w.owner.do("POST", w.base+"/pages", map[string]any{"kind": "wiki", "title": "Boat", "content": map[string]any{"blocks": []any{
		map[string]any{"id": "pic", "kind": "image", "span": 3, "libraryId": lib, "path": "/boat.png", "alt": "Boat"}}}}), 201).body
	link := must(t, w.owner.do("POST", w.base+"/public-links", map[string]any{"kind": "wiki"}), 201).body["path"].(string)
	anon, picture := newVisitor(t, w.e), link+"/"+page["slug"].(string)+"/img/pic"
	if status, _, _ := anon.get(picture); status != 404 {
		t.Errorf("a picture never approved: %d", status)
	}
	must(t, w.owner.do("POST", lb+"/approve", map[string]any{"path": "/boat.png", "on": true}), 200)
	put("second")
	if status, body, _ := anon.get(picture); status != 200 || !strings.HasSuffix(body, "first") {
		t.Errorf("the approved picture while another waits: %d", status)
	}
	if status, body, _ := anon.get(link + "?q=" + url.QueryEscape("a"+strings.Repeat("é", 150))); status != 200 || !strings.Contains(body, "Nothing found") {
		t.Errorf("a long search: %d", status)
	}
}

// A page's few files of a library (Latest files) are those changed last,
// not the first by name.
func TestLibraryBlockShowsLatestFiles(t *testing.T) {
	w := newSpaceWorld(t)
	member := files.User{ID: w.memberID}
	lib := num(t, obj(list(must(t, w.owner.do("GET", w.base+"/contents", nil), 200), "libraries")[0]), "id")
	lb := w.base + "/libraries/" + itoa(lib)
	must(t, w.owner.do("PUT", lb, map[string]any{"title": "Documents", "showInFiles": true}), 200)
	for i, name := range []string{"a.txt", "b.txt", "z.txt"} {
		at := time.Now().Add(time.Duration(i-5) * time.Hour)
		if _, _, err := w.e.app.Files.Write(t.Context(), member, "/Crew/"+name, strings.NewReader(name), int64(len(name)), files.WriteOptions{MTime: at}); err != nil {
			t.Fatal(err)
		}
	}
	got := list(must(t, w.member.do("GET", lb+"?path=/&limit=2", nil), 200), "items")
	if len(got) != 2 || obj(got[0])["name"] != "z.txt" || obj(got[1])["name"] != "b.txt" {
		t.Fatalf("latest: %v", got)
	}
}
