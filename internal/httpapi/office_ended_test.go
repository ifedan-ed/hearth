package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/office"
)

// Access that ends while a document is open (internal/office ended.go):
// whom the engine is told to drop, what their page hears, and what their
// token is still good for. The real engine's part is
// web/e2e/office-ended.spec.ts.

// dropEngine is the signed stand-in engine, taking commands too.
type dropEngine struct {
	mu    sync.Mutex
	drops []string // "<file> <user>"
	saves []string // the files it was asked to save, each after its drop
}

func newDropEnv(t *testing.T) (*officeEnv, *dropEngine) {
	t.Helper()
	eng, de := newFakeEngine(t, true), &dropEngine{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/coauthoring/CommandService.ashx" {
			eng.srv.Config.Handler.ServeHTTP(w, r)
			return
		}
		claims := jwt.MapClaims{}
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if _, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(convertSecret), nil }, jwt.WithValidMethods([]string{"HS256"})); err != nil {
			_, _ = w.Write([]byte(`{"error":6}`))
			return
		}
		de.mu.Lock()
		defer de.mu.Unlock()
		if claims["c"] == "drop" {
			for _, u := range claims["users"].([]any) {
				de.drops = append(de.drops, fmt.Sprint(claims["key"], " ", u))
			}
		}
		if claims["c"] == "forcesave" {
			de.saves = append(de.saves, fmt.Sprint(claims["key"]))
		}
		_, _ = w.Write([]byte(`{"error":0}`))
	}))
	t.Cleanup(srv.Close)
	e := newEnv(t, func(c *config.Config) { c.Office.JWTSecret = convertSecret })
	e.useEngine(t, true, srv.URL, e.base, nil)
	return &officeEnv{env: e, eng: eng}, de
}

// dropped waits for as many drops as are wanted, then a little longer for
// one too many, and compares them in any order.
func (de *dropEngine) dropped(t *testing.T, what string, want ...string) {
	t.Helper()
	read := func() []string {
		de.mu.Lock()
		defer de.mu.Unlock()
		return slices.Sorted(slices.Values(de.drops))
	}
	if len(want) == 0 {
		time.Sleep(3 * time.Second)
	}
	for end := time.Now().Add(15 * time.Second); len(read()) < len(want) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	slices.Sort(want)
	if got := read(); !slices.Equal(got, want) {
		t.Fatalf("%s: dropped %v, want %v", what, got, want)
	}
	de.mu.Lock()
	defer de.mu.Unlock()
	for _, d := range want {
		if file, _, _ := strings.Cut(d, " "); !slices.Contains(de.saves, file) {
			t.Fatalf("%s: the engine was asked to save %v, not %s", what, de.saves, file)
		}
	}
	de.drops, de.saves = nil, nil
}

// toldEnded is the next word on a page's stream that its access ended.
func toldEnded(t *testing.T, what string, sub *events.Sub) office.Ended {
	t.Helper()
	for late := time.After(10 * time.Second); ; {
		select {
		case ev := <-sub.C:
			if ev.Type == office.EventEnded {
				var e office.Ended
				if err := json.Unmarshal(ev.Data, &e); err != nil {
					t.Fatal(err)
				}
				return e
			}
		case <-late:
			t.Fatalf("%s: the page was not told", what)
		}
	}
}

func TestOfficeAccessEnds(t *testing.T) {
	o, de := newDropEnv(t)
	ctx := context.Background()
	o.user("alice", false, "user")
	bob, carol := o.user("bob", false, "user"), o.user("carol", false, "user")
	al, bo, ca := o.client(), o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	must(t, ca.signin("carol", pw), 200)
	page := o.app.Hub.Subscribe(bob.ID, "")
	defer o.app.Hub.Unsubscribe(page)

	file := func(p string) int64 { return upload(t, al, p, "as opened") }
	share := func(p, typ string, with int64, perm int) string {
		r := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": p, "type": typ, "withId": with, "permissions": perm}), 201)
		sid := int64(r.body["id"].(float64))
		if _, err := o.app.Files.PlaceShare(ctx, files.User{ID: bob.ID}, sid); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/v1/shares/%d", sid)
	}
	stop := func(at string) { must(t, al.do("DELETE", at, nil), 204) }
	edit := func(c *client, id int64) string {
		tok, sess := o.open(t, c, id, "edit")
		if sess["mode"] != "edit" {
			t.Fatalf("opened as %v", sess["mode"])
		}
		return tok
	}
	op := func(id int64, tok, name string) wopiResp {
		return o.wopi(t, "POST", id, "", tok, map[string]string{"X-WOPI-Override": name, "X-WOPI-Lock": "L"}, nil)
	}
	u := func(id, user int64) string { return fmt.Sprintf("%d u%d", id, user) }

	// A share with a person. Alice goes on; Bob's token opens nothing and
	// joins nothing, but what he typed before is saved with it.
	id := file("/direct.docx")
	at := share("/direct.docx", "user", bob.ID, 3)
	ta, tb := edit(al, id), edit(bo, id)
	wantStatus(t, "LOCK", op(id, tb, "LOCK"), 200)
	stop(at)
	if e := toldEnded(t, "direct", page); e.File != id || e.View {
		t.Fatalf("direct: told %+v", e)
	}
	de.dropped(t, "direct", u(id, bob.ID))
	wantStatus(t, "opening again", o.wopi(t, "GET", id, "", tb, nil, nil), 404)
	wantStatus(t, "reading", o.wopi(t, "GET", id, "/contents", tb, nil, nil), 404)
	wantStatus(t, "joining again", op(id, tb, "LOCK"), 404)
	wantStatus(t, "renaming", op(id, tb, "RENAME_FILE"), 404)
	wantStatus(t, "renewing the lock", op(id, tb, "REFRESH_LOCK"), 200)
	wantStatus(t, "the last words", o.wopi(t, "POST", id, "/contents", tb, map[string]string{"X-WOPI-Lock": "L"}, []byte("typed before")), 200)
	wantStatus(t, "another lock", o.wopi(t, "POST", id, "/contents", tb, map[string]string{"X-WOPI-Lock": "X"}, []byte("no")), 409)
	if _, b := al.raw("GET", "/api/v1/files/content?path="+q("/direct.docx"), nil, nil); string(b) != "typed before" {
		t.Fatalf("in the file: %q", b)
	}
	wantStatus(t, "Alice goes on", o.wopi(t, "POST", id, "/contents", ta, map[string]string{"X-WOPI-Lock": "L"}, []byte("hers")), 200)
	// Longer than a minute after: nothing new, whatever the engine says; but
	// the lock is renewed, and the save when the last editor leaves, with
	// nothing changed since, is answered and writes nothing.
	o.endedAgo(t, tb, 2*time.Minute)
	late := func(mark ...string) wopiResp {
		h := map[string]string{"X-WOPI-Lock": "L"}
		for _, m := range mark {
			h["X-LOOL-WOPI-"+m] = "true"
		}
		return o.wopi(t, "POST", id, "/contents", tb, h, []byte("too late"))
	}
	wantStatus(t, "a late save", late("IsModifiedByUser"), 401)
	wantStatus(t, "a late save that says nothing", late(), 401)
	wantStatus(t, "changed, at the last close", late("IsExitSave", "IsModifiedByUser"), 401)
	wantStatus(t, "unchanged, at the last close", late("IsExitSave"), 200)
	if _, b := al.raw("GET", "/api/v1/files/content?path="+q("/direct.docx"), nil, nil); string(b) != "hers" {
		t.Fatalf("after the late saves: %q", b)
	}
	wantStatus(t, "renewing the lock later", op(id, tb, "REFRESH_LOCK"), 200)
	wantStatus(t, "UNLOCK", op(id, tb, "UNLOCK"), 200)

	// A reader hears it too, there is nobody to drop, and their token saves
	// nothing.
	id = file("/read.docx")
	at = share("/read.docx", "user", bob.ID, 1)
	tr, _ := o.open(t, bo, id, "view")
	stop(at)
	if e := toldEnded(t, "a reader", page); e.File != id || e.View {
		t.Fatalf("a reader: told %+v", e)
	}
	de.dropped(t, "a reader")
	wantStatus(t, "a reader reads on", o.wopi(t, "GET", id, "", tr, nil, nil), 404)
	wantStatus(t, "a reader saves", o.wopi(t, "POST", id, "/contents", tr, map[string]string{"X-WOPI-Lock": "L"}, []byte("no")), 401)

	// A folder, and what Bob shared on from it.
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Team"}), 201)
	id = file("/Team/folder.docx")
	at = share("/Team", "user", bob.ID, 31)
	mine := must(t, bo.do("GET", fmt.Sprintf("/api/v1/files/by-id/%d", id), nil), 200)
	shareTo(t, bo, map[string]any{"path": mine.body["path"], "type": "user", "withId": carol.ID, "permissions": 3})
	edit(bo, id)
	edit(ca, id)
	stop(at)
	de.dropped(t, "folder", u(id, bob.ID), u(id, carol.ID))

	// A team, once with nothing else, once with a share of his own beside.
	tm := must(t, al.do("POST", "/api/v1/teams", map[string]string{"name": "Ward"}), 201)
	team := int64(tm.body["team"].(map[string]any)["id"].(float64))
	must(t, al.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, bob.ID), map[string]string{"role": "member"}), 200)
	id = file("/team.docx")
	at = share("/team.docx", "team", team, 3)
	edit(bo, id)
	stop(at)
	de.dropped(t, "team", u(id, bob.ID))
	id = file("/both.docx")
	at = share("/both.docx", "team", team, 3)
	other := share("/both.docx", "user", bob.ID, 3)
	tb = edit(bo, id)
	stop(at)
	de.dropped(t, "still shared another way")
	wantStatus(t, "still shared another way", o.wopi(t, "GET", id, "", tb, nil, nil), 200)
	stop(other)
	de.dropped(t, "the last way", u(id, bob.ID))

	// Taken out of the team, and out of a group: the file's owner stands in
	// for the save.
	id = file("/member.docx")
	share("/member.docx", "team", team, 3)
	tb = edit(bo, id)
	wantStatus(t, "LOCK", op(id, tb, "LOCK"), 200)
	must(t, al.do("DELETE", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, bob.ID), nil), 204)
	de.dropped(t, "out of the team", u(id, bob.ID))
	wantStatus(t, "typed in the team", o.wopi(t, "POST", id, "/contents", tb, map[string]string{"X-WOPI-Lock": "L"}, []byte("typed before")), 200)
	// The same for a file of the team's space, which is nobody's own: Alice,
	// who has it open too, stands in.
	must(t, al.do("PUT", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, bob.ID), map[string]string{"role": "member"}), 200)
	id = file("/Ward/space.docx")
	edit(al, id)
	tb = edit(bo, id)
	wantStatus(t, "LOCK in the space", op(id, tb, "LOCK"), 200)
	must(t, al.do("DELETE", fmt.Sprintf("/api/v1/teams/%d/members/%d", team, bob.ID), nil), 204)
	de.dropped(t, "out of the team's space", u(id, bob.ID))
	wantStatus(t, "typed in the space", o.wopi(t, "POST", id, "/contents", tb, map[string]string{"X-WOPI-Lock": "L"}, []byte("typed before")), 200)
	wantStatus(t, "the lock in the space", op(id, tb, "REFRESH_LOCK"), 200)
	g, err := o.app.Users.CreateGroup(ctx, auditActor(), "ward")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.app.Users.SetGroups(ctx, auditActor(), bob.ID, []int64{g.ID}); err != nil {
		t.Fatal(err)
	}
	id = file("/group.docx")
	share("/group.docx", "group", g.ID, 3)
	edit(bo, id)
	if err := o.app.Users.SetGroups(ctx, auditActor(), bob.ID, nil); err != nil {
		t.Fatal(err)
	}
	de.dropped(t, "out of the group", u(id, bob.ID))

	// Lowered to viewing: out of the editor, and he may read on.
	id = file("/lowered.docx")
	at = share("/lowered.docx", "user", bob.ID, 3)
	edit(bo, id)
	must(t, al.do("PATCH", at, map[string]any{"permissions": 1}), 200)
	for e := toldEnded(t, "lowered", page); e.File != id || !e.View; e = toldEnded(t, "lowered", page) {
	}
	de.dropped(t, "lowered", u(id, bob.ID))
	if _, sess := o.open(t, bo, id, "view"); sess["mode"] != "view" || sess["canEdit"] != false {
		t.Fatalf("after lowering: %v", sess)
	}

	// Expired: the job that clears shares at their end.
	id = file("/expired.docx")
	at = share("/expired.docx", "user", bob.ID, 3)
	edit(bo, id)
	if _, err := o.app.Pool.Exec(ctx, "UPDATE shares SET expires_at = now() - interval '1 second' WHERE id = $1", shareID(t, at)); err != nil {
		t.Fatal(err)
	}
	if n, err := o.app.Shares.ExpireDue(ctx); err != nil || n != 1 {
		t.Fatalf("expired %d, %v", n, err)
	}
	de.dropped(t, "expired", u(id, bob.ID))
}

// shareID is the id at the end of a share's address.
func shareID(t *testing.T, at string) (id int64) {
	t.Helper()
	if _, err := fmt.Sscanf(at, "/api/v1/shares/%d", &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestOfficeLinkEnds: a link's visitor, by the stream their page holds.
func TestOfficeLinkEnds(t *testing.T) {
	o, de := newDropEnv(t)
	o.user("alice", false, "user")
	al, visitor := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/memo.docx", "memo")
	for _, lower := range []bool{true, false} {
		l := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": 3}), 201)
		link, token := int64(l.body["id"].(float64)), l.body["token"].(string)
		must(t, visitor.do("POST", "/api/v1/public/"+token+"/office/open", map[string]any{"mode": "edit", "path": "/", "visitor": "visitor-123456", "name": "Ann"}), 200)
		sub, stop := o.app.Office.VisitorEnded(link, "visitor-123456")
		if lower {
			must(t, al.do("PATCH", fmt.Sprintf("/api/v1/shares/%d", link), map[string]any{"permissions": 1}), 200)
		} else {
			must(t, al.do("DELETE", fmt.Sprintf("/api/v1/shares/%d", link), nil), 204)
		}
		if e := toldEnded(t, "link", sub); e.File != id || e.View != lower {
			t.Fatalf("lowered %v: told %+v", lower, e)
		}
		stop()
		de.dropped(t, "link", fmt.Sprintf("%d link-%d-visitor-123456", id, link))
		if !lower {
			must(t, visitor.do("GET", "/api/v1/public/"+token+"/office/ended?visitor=visitor-123456", nil), 404)
		}
	}
}

// TestOfficeLinkPasswordEnds: a password set or changed on a link ends what
// was opened before it; taking it away, or another change, does not.
func TestOfficeLinkPasswordEnds(t *testing.T) {
	o, de := newDropEnv(t)
	o.user("alice", false, "user")
	al, visitor := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/memo.docx", "memo")
	l := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": 3}), 201)
	link, token := int64(l.body["id"].(float64)), l.body["token"].(string)
	change := func(what map[string]any) {
		t.Helper()
		must(t, al.do("PATCH", fmt.Sprintf("/api/v1/shares/%d", link), what), 200)
	}
	open := func() {
		t.Helper()
		must(t, visitor.do("POST", "/api/v1/public/"+token+"/office/open", map[string]any{"mode": "edit", "path": "/", "visitor": "visitor-123456", "name": "Ann"}), 200)
	}
	for _, word := range []string{"first secret 1", "second secret 2"} {
		open()
		sub, stop := o.app.Office.VisitorEnded(link, "visitor-123456")
		change(map[string]any{"label": "for " + word})
		change(map[string]any{"password": word})
		if e := toldEnded(t, "link", sub); e.File != id || e.View {
			t.Fatalf("%s: told %+v", word, e)
		}
		stop()
		de.dropped(t, "link", fmt.Sprintf("%d link-%d-visitor-123456", id, link))
		must(t, visitor.do("POST", "/api/v1/public/"+token+"/office/open", map[string]any{"mode": "edit", "path": "/", "visitor": "visitor-123456", "name": "Ann"}), 401)
		must(t, visitor.do("POST", "/api/v1/public/"+token+"/unlock", map[string]any{"password": word}), 200)
	}
	// Opened with the password as it is now.
	open()
}

// TestOfficeAccountDisabled: somebody whose account is disabled while they
// edit is taken out of the document, and what was typed before is saved.
func TestOfficeAccountDisabled(t *testing.T) {
	o, de := newDropEnv(t)
	o.user("alice", false, "user")
	bob := o.user("bob", false, "user")
	al, bo := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	id := upload(t, al, "/both.docx", "as opened")
	shareTo(t, al, map[string]any{"path": "/both.docx", "type": "user", "withId": bob.ID, "permissions": 3})
	o.open(t, al, id, "edit")
	tb, sess := o.open(t, bo, id, "edit")
	if sess["mode"] != "edit" {
		t.Fatalf("opened as %v", sess["mode"])
	}
	lock := map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L"}
	wantStatus(t, "LOCK", o.wopi(t, "POST", id, "", tb, lock, nil), 200)
	if err := o.app.Users.SetDisabled(t.Context(), auditActor(), bob.ID, true); err != nil {
		t.Fatal(err)
	}
	de.dropped(t, "disabled", fmt.Sprintf("%d u%d", id, bob.ID))
	wantStatus(t, "opening again", o.wopi(t, "GET", id, "", tb, nil, nil), 404)
	wantStatus(t, "the last words", o.wopi(t, "POST", id, "/contents", tb, map[string]string{"X-WOPI-Lock": "L"}, []byte("typed before")), 200)
	if _, b := al.raw("GET", "/api/v1/files/content?path="+q("/both.docx"), nil, nil); string(b) != "typed before" {
		t.Fatalf("in the file: %q", b)
	}
}

// TestOfficeOwnerDisabled: the account disabled is the one whose file it is:
// what the owner typed before is saved all the same, and whoever they
// shared the file with goes on in it (docs/decisions.md: what an account
// shared of its own files stays).
func TestOfficeOwnerDisabled(t *testing.T) {
	o, de := newDropEnv(t)
	alice, bob := o.user("alice", false, "user"), o.user("bob", false, "user")
	al, bo := o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	id := upload(t, al, "/both.docx", "as opened")
	shareTo(t, al, map[string]any{"path": "/both.docx", "type": "user", "withId": bob.ID, "permissions": 3})
	ta, _ := o.open(t, al, id, "edit")
	tb, _ := o.open(t, bo, id, "edit")
	wantStatus(t, "LOCK", o.wopi(t, "POST", id, "", tb, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L"}, nil), 200)
	if err := o.app.Users.SetDisabled(t.Context(), auditActor(), alice.ID, true); err != nil {
		t.Fatal(err)
	}
	de.dropped(t, "disabled", fmt.Sprintf("%d u%d", id, alice.ID))
	wantStatus(t, "bob reading on", o.wopi(t, "GET", id, "", tb, nil, nil), 200)
	wantStatus(t, "alice opening again", o.wopi(t, "GET", id, "", ta, nil, nil), 404)
	for who, tok := range map[string]string{"alice's last words": ta, "bob": tb} {
		wantStatus(t, who, o.wopi(t, "POST", id, "/contents", tok, map[string]string{"X-WOPI-Lock": "L"}, []byte("typed by "+who)), 200)
		if b := o.readFile(files.User{ID: alice.ID, Username: "alice"}, "/both.docx"); string(b) != "typed by "+who {
			t.Fatalf("in the file: %q", b)
		}
	}
	o.endedAgo(t, ta, 2*time.Minute)
	wantStatus(t, "alice later", o.wopi(t, "POST", id, "/contents", ta, map[string]string{"X-WOPI-Lock": "L", "X-LOOL-WOPI-IsModifiedByUser": "true"}, []byte("too late")), 401)
}

// TestOfficeLinkUsedUp: the last download a link allows ends the document
// another visitor has open through it, and what they typed is saved.
func TestOfficeLinkUsedUp(t *testing.T) {
	o, de := newDropEnv(t)
	o.user("alice", false, "user")
	al, visitor, other := o.client(), o.client(), o.client()
	must(t, al.signin("alice", pw), 200)
	id := upload(t, al, "/memo.docx", "memo")
	l := must(t, al.do("POST", "/api/v1/shares", map[string]any{"path": "/memo.docx", "type": "link", "permissions": 3, "downloadLimit": 2}), 201)
	link, token := int64(l.body["id"].(float64)), l.body["token"].(string)
	s := must(t, visitor.do("POST", "/api/v1/public/"+token+"/office/open", map[string]any{"mode": "edit", "path": "/", "visitor": "visitor-123456", "name": "Ann"}), 200)
	tok := s.body["fields"].(map[string]any)["access_token"].(string)
	wantStatus(t, "LOCK", o.wopi(t, "POST", id, "", tok, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L"}, nil), 200)
	sub, stop := o.app.Office.VisitorEnded(link, "visitor-123456")
	defer stop()
	download := func() {
		t.Helper()
		if res, b := other.raw("GET", "/api/v1/public/"+token+"/content?path=/&download=true", nil, nil); res.StatusCode != 200 || string(b) != "memo" {
			t.Fatalf("download: %d %q", res.StatusCode, b)
		}
	}
	download()
	de.dropped(t, "one download left")
	download()
	if e := toldEnded(t, "used up", sub); e.File != id || e.View {
		t.Fatalf("told %+v", e)
	}
	de.dropped(t, "used up", fmt.Sprintf("%d link-%d-visitor-123456", id, link))
	wantStatus(t, "the last words", o.wopi(t, "POST", id, "/contents", tok, map[string]string{"X-WOPI-Lock": "L"}, []byte("typed before")), 200)
	if _, b := al.raw("GET", "/api/v1/files/content?path="+q("/memo.docx"), nil, nil); string(b) != "typed before" {
		t.Fatalf("in the file: %q", b)
	}
}

// endedAgo moves the end of a token's access back in time.
func (o *officeEnv) endedAgo(t *testing.T, token string, d time.Duration) {
	t.Helper()
	sum := sha256.Sum256([]byte(token))
	kv, key := o.app.KV, "hearth:office:tok:"+hex.EncodeToString(sum[:])
	raw, err := kv.Do(t.Context(), kv.B().Get().Key(key).Build()).AsBytes()
	if err != nil {
		t.Fatal(err)
	}
	var g office.Grant
	if err := json.Unmarshal(raw, &g); err != nil || g.EndedAt == 0 {
		t.Fatalf("not an ended token: %s, %v", raw, err)
	}
	g.EndedAt -= d.Milliseconds()
	raw, _ = json.Marshal(g)
	if err := kv.Do(t.Context(), kv.B().Set().Key(key).Value(string(raw)).Keepttl().Build()).Error(); err != nil {
		t.Fatal(err)
	}
}
