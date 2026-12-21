package references

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/csl"
	"hearth/internal/ncbi"
	"hearth/internal/secretbox"
	"hearth/internal/testenv"
)

func TestFoldAndDerive(t *testing.T) {
	if foldKey("The Lancet: Respiratory-Medicine!") != foldKey("the lancet respiratory medicine") {
		t.Fatal("fold")
	}
	if foldKey("Évaluation") != "evaluation" {
		t.Fatalf("accents: %q", foldKey("Évaluation"))
	}
	it := csl.Item{Type: "article-journal", Title: "Inhaled steroids in children", Author: []csl.Name{{Family: "Axelsson", Given: "Inge"}, {Family: "Zhang", Given: "L"}},
		Issued: csl.NewDate(2019, 6, 10), DOI: "https://doi.org/10.1002/14651858.CD010126.pub2", PMID: "PMID: 31194879", ContainerTitle: "Cochrane"}
	d := derive(it, []string{"asthma"}, []string{"a note about growth"})
	if *d.DOI != "10.1002/14651858.cd010126.pub2" || *d.PMID != "31194879" || *d.Year != 2019 || d.FirstAuthor != "axelsson" ||
		d.Authors != "Axelsson I, Zhang L" || !strings.Contains(d.WD, "growth") || !strings.Contains(d.WC, "asthma") {
		t.Fatalf("derived %+v", d)
	}
	if got := cleanTags([]string{" a ", "A", "", "b  c"}); len(got) != 2 || got[1] != "b c" {
		t.Fatalf("tags %v", got)
	}
}

func TestRights(t *testing.T) {
	cases := []struct {
		role  string
		guest bool
		want  Need
	}{{"owner", false, NeedDelete}, {"admin", false, NeedDelete}, {"member", false, NeedEdit}, {"member", true, NeedRead}, {"", false, 0}}
	for _, c := range cases {
		if got := rights(c.role, c.guest); got != c.want {
			t.Errorf("%s guest=%v: %d", c.role, c.guest, got)
		}
	}
}

// world is a database with dan, his team (ann its admin, mel a member,
// gus a guest) and carol, who is in nothing; and a stand-in for NCBI and
// Crossref answering from internal/ncbi's recorded fixtures.
type world struct {
	s                         *Service
	pool                      *pgxpool.Pool
	dan, ann, mel, gus, carol Actor
	team                      int64
	personal, teamLib         Grant
	callsMu                   sync.Mutex
	calls                     []string
	box                       *secretbox.Box
	// hook may answer a request to the stand-in services itself (true
	// when it did): the checks' tests add DataCite, OpenAlex and a source
	// that is down.
	hook func(rw http.ResponseWriter, r *http.Request) bool
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pool := testenv.Postgres(t)
	ctx := context.Background()
	w := &world{pool: pool}
	mk := func(name, kind string) Actor {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, kind, webauthn_handle) VALUES ($1, 'x', $2, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, name, kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return Actor{ID: id, Username: name, Guest: kind == "guest"}
	}
	w.dan, w.ann, w.mel, w.gus, w.carol = mk("dan", "user"), mk("ann", "user"), mk("mel", "user"), mk("gus", "guest"), mk("carol", "user")
	if err := pool.QueryRow(ctx, `INSERT INTO teams (name) VALUES ('Cardiology') RETURNING id`).Scan(&w.team); err != nil {
		t.Fatal(err)
	}
	for a, role := range map[int64]string{w.dan.ID: "owner", w.ann.ID: "admin", w.mel.ID: "member", w.gus.ID: "member"} {
		if _, err := pool.Exec(ctx, `INSERT INTO team_members (team_id, user_id, role) VALUES ($1, $2, $3)`, w.team, a, role); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.callsMu.Lock()
		w.calls = append(w.calls, r.URL.Path+"?"+r.URL.RawQuery)
		w.callsMu.Unlock()
		if w.hook != nil && w.hook(rw, r) {
			return
		}
		q := r.URL.Query()
		if strings.HasPrefix(q.Get("api_key"), "bad") {
			_, _ = rw.Write([]byte(`{"error":"API key invalid","api-key":"x","type":"invalid"}`))
			return
		}
		file := ""
		switch {
		case strings.HasSuffix(r.URL.Path, "/efetch.fcgi"):
			file = "efetch.xml"
		case strings.HasSuffix(r.URL.Path, "/esearch.fcgi"):
			file = "esearch.json"
			if strings.Contains(q.Get("term"), "rheumatik") {
				file = "esearch-empty.json"
			}
		case strings.HasSuffix(r.URL.Path, "/espell.fcgi"):
			file = "espell.xml"
		case strings.HasSuffix(r.URL.Path, "/esummary.fcgi"):
			file = "esummary.json"
		case strings.HasPrefix(r.URL.Path, "/idconv"):
			if q.Get("idtype") == "pmid" {
				file = "idconv-pmid.json"
			} else {
				_, _ = rw.Write([]byte(`{"status":"ok","records":[{"requested-id":"` + q.Get("ids") + `","status":"error"}]}`))
				return
			}
		case strings.Contains(r.URL.Path, "/works/10.1056"):
			file = "crossref-csl.json"
		}
		if file == "" {
			http.NotFound(rw, r)
			return
		}
		b, err := os.ReadFile("../ncbi/testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		_, _ = rw.Write(b)
	}))
	t.Cleanup(srv.Close)
	lit, err := ncbi.New(ncbi.Config{Tool: "hearth-test", APIKey: "deployment-key", EutilsURL: srv.URL + "/eutils", IDConvURL: srv.URL + "/idconv/",
		CrossrefURL: srv.URL, DataCiteURL: srv.URL, OpenAlexURL: srv.URL, OpenLibraryURL: srv.URL, OpenAlexKey: "oa-test", AllowPrivate: true,
		Keys: ncbi.KeyFunc(func(ctx context.Context, id int64) (string, error) { return w.s.PersonalKey(ctx, id) })})
	if err != nil {
		t.Fatal(err)
	}
	mk32 := make([]byte, 32)
	_, _ = rand.Read(mk32)
	box, err := secretbox.New(mk32)
	if err != nil {
		t.Fatal(err)
	}
	w.box = box
	// Checks at the sources are off here (no arXiv): check_test.go turns
	// them on.
	w.s = New(pool, nil, lit, nil, box, "https://hearth.example")
	if _, err := w.s.Libraries(ctx, w.dan); err != nil {
		t.Fatal(err)
	}
	libs, _ := w.s.Libraries(ctx, w.dan)
	for _, l := range libs {
		g, err := w.s.Authorize(ctx, w.dan, Target{Kind: OnLibrary, ID: l.ID}, NeedDelete)
		if err != nil {
			t.Fatal(err)
		}
		if l.Team == 0 {
			w.personal = g
		} else {
			w.teamLib = g
		}
	}
	return w
}

func TestLibrariesAndAccess(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	libs, err := w.s.Libraries(ctx, w.dan)
	if err != nil || len(libs) != 2 || libs[0].Name != "My library" || libs[1].Name != "Cardiology" || libs[1].Can != "delete" {
		t.Fatalf("dan's libraries %+v %v", libs, err)
	}
	if l, _ := w.s.Libraries(ctx, w.gus); len(l) != 2 || l[1].Can != "read" {
		t.Fatalf("the guest's %+v", l)
	}
	rec, err := w.s.Create(ctx, w.dan, w.teamLib, NewRecord{CSL: csl.Item{Type: "article-journal", Title: "Rheumatic heart disease in children"}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(a Actor, tg Target, need Need, want error) {
		t.Helper()
		_, err := w.s.Authorize(ctx, a, tg, need)
		if !errors.Is(err, want) && !(want == nil && err == nil) {
			t.Errorf("%s %v need %d: %v, want %v", a.Username, tg, need, err, want)
		}
	}
	item := Target{Kind: OnItem, ID: rec.ID}
	check(w.ann, item, NeedDelete, nil)
	check(w.mel, item, NeedEdit, nil)
	check(w.mel, item, NeedDelete, ErrForbidden)
	check(w.gus, item, NeedRead, nil)
	check(w.gus, item, NeedEdit, ErrForbidden)
	check(w.carol, item, NeedRead, ErrNotFound)
	check(w.ann, Target{Kind: OnLibrary, ID: w.personal.Library}, NeedRead, ErrNotFound)
	check(w.dan, Target{Kind: OnItem, ID: 999999}, NeedRead, ErrNotFound)
	// Leaving the team leaves its library.
	if _, err := w.pool.Exec(ctx, `DELETE FROM team_members WHERE user_id = $1`, w.mel.ID); err != nil {
		t.Fatal(err)
	}
	check(w.mel, item, NeedRead, ErrNotFound)
}

func TestRecordsNotesSearchAndTrash(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	g := w.personal
	r, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: csl.Item{Type: "nonsense", Title: "  Echocardiographic screening for rheumatic heart disease ",
		Author: []csl.Name{{Family: "Okello", Given: "Emmy"}}, Issued: csl.NewDate(2021, 0, 0), DOI: "10.1000/ECHO.1"}, Tags: []string{"RHD", "rhd", "screening"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.CSL.Type != "document" || r.CSL.Title != "Echocardiographic screening for rheumatic heart disease" || len(r.Tags) != 2 ||
		r.CSL.ID != r.Key || len(r.Key) != 8 || r.URI != "https://hearth.example/references/items/"+g.UID+"/"+r.Key {
		t.Fatalf("created %+v", r)
	}
	if _, err := w.s.Create(ctx, w.dan, g, NewRecord{CSL: csl.Item{Type: "book"}}); err == nil {
		t.Fatal("an empty record was accepted")
	}
	// Notes feed the search.
	if _, err := w.s.AddNote(ctx, w.dan, g, r.ID, 0, "Handheld devices were **cheaper** than standard echo."); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"echocardiographic", "okello", "handheld", "10.1000/echo.1", "screening"} {
		rows, err := w.s.List(ctx, g, ListQuery{Words: q})
		if err != nil || len(rows) != 1 || !rows[0].HasNote {
			t.Errorf("search %q: %+v %v", q, rows, err)
		}
	}
	found, err := w.s.Search(ctx, w.dan, "rheumatic", 10)
	if err != nil || len(found) != 1 || found[0].CSL.Title == "" {
		t.Fatalf("search across libraries %+v %v", found, err)
	}
	if f, _ := w.s.Search(ctx, w.carol, "rheumatic", 10); len(f) != 0 {
		t.Fatal("carol found dan's record")
	}
	// Edit: the type, title and tags.
	it := r.CSL
	it.Title = "Handheld echocardiography for rheumatic heart disease"
	up, err := w.s.Update(ctx, w.dan, g, r.ID, Change{CSL: &it, Tags: []string{}, SetTags: true})
	if err != nil || up.CSL.Title != it.Title || len(up.Tags) != 0 || up.CSL.ID != r.Key {
		t.Fatalf("updated %+v %v", up, err)
	}
	// Collections and batches.
	c, err := w.s.CreateCollection(ctx, g, CollectionEdit{Name: "Thesis"})
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := w.s.CreateCollection(ctx, g, CollectionEdit{Name: "Chapter 2", Parent: c.ID})
	if err := w.s.UpdateCollection(ctx, g, c.ID, CollectionEdit{Name: "Thesis", Parent: sub.ID}); err == nil {
		t.Fatal("a collection went inside its own child")
	}
	if err := w.s.Apply(ctx, g, Batch{IDs: []int64{r.ID}, AddTo: sub.ID, AddTags: []string{"chapter two"}}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := w.s.List(ctx, g, ListQuery{Collections: []int64{sub.ID}}); len(rows) != 1 || rows[0].Tags[0] != "chapter two" {
		t.Fatalf("in the collection %+v", rows)
	}
	if err := w.s.Apply(ctx, w.teamLib, Batch{IDs: []int64{r.ID}, AddTo: sub.ID}); err == nil {
		t.Fatal("a collection of another library was used")
	}
	// Trash, restore, empty.
	if err := w.s.Trash(ctx, g, []int64{r.ID}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := w.s.List(ctx, g, ListQuery{}); len(rows) != 0 {
		t.Fatal("a trashed record is listed")
	}
	if rows, _ := w.s.List(ctx, g, ListQuery{Trash: true}); len(rows) != 1 {
		t.Fatal("the trash is empty")
	}
	_ = w.s.Restore(ctx, g, []int64{r.ID})
	_ = w.s.Trash(ctx, g, []int64{r.ID})
	if n, err := w.s.EmptyTrash(ctx, g); err != nil || n != 1 {
		t.Fatalf("emptied %d %v", n, err)
	}
	if err := w.s.DeleteCollection(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if cols, _ := w.s.Collections(ctx, g); len(cols) != 0 {
		t.Fatalf("the child collection was left: %+v", cols)
	}
}

func TestIdentifiersAndPubMed(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	g := w.personal
	res, err := w.s.ImportIDs(ctx, w.dan, g, "PMID: 31194879\n10.1056/NEJMoa2034577\nrubbish", 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 2 || res.Duplicates != 0 || len(res.Problems) != 1 {
		t.Fatalf("first paste %+v", res)
	}
	again, err := w.s.ImportIDs(ctx, w.dan, g, "31194879 10.1056/nejmoa2034577", 0)
	if err != nil || again.Added != 0 || again.Duplicates != 2 {
		t.Fatalf("second paste %+v %v", again, err)
	}
	rec, err := w.s.Get(ctx, w.dan, g, res.IDs[0])
	if err != nil || rec.CSL.PMID != "31194879" || rec.Extra["MeSH"] == "" || rec.CSL.Abstract == "" {
		t.Fatalf("the PubMed record %+v %v", rec, err)
	}
	// Adding from a PubMed search names the existing record.
	got, err := w.s.AddFromPubMed(ctx, w.dan, g, []string{"31194879", "10711858"}, 0)
	if err != nil || len(got) != 2 || !got[0].Exists || got[0].ID != res.IDs[0] || got[1].Exists {
		t.Fatalf("added %+v %v", got, err)
	}
	pm, err := w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "asthma"})
	if err != nil || pm.Total != 5104 {
		t.Fatalf("pubmed %+v %v", pm, err)
	}
	for _, p := range pm.Papers {
		if p.PMID == "31194879" && len(p.Records) != 1 {
			t.Fatalf("not marked as in the library: %+v", p)
		}
	}
	// Resolve: by id and by the URI a document carries; nobody else's.
	rec0, _ := w.s.Get(ctx, w.dan, g, res.IDs[0])
	got2, err := w.s.Resolve(ctx, w.dan, []int64{res.IDs[1]}, []string{rec0.URI, "http://zotero.org/users/1/items/ABCD2345"})
	if err != nil || len(got2) != 2 || got2[rec0.URI].ID != res.IDs[0] || got2[strconv.FormatInt(res.IDs[1], 10)].CSL.Title == "" {
		t.Fatalf("resolve %+v %v", got2, err)
	}
	if other, _ := w.s.Resolve(ctx, w.carol, []int64{res.IDs[0]}, []string{rec0.URI}); len(other) != 0 {
		t.Fatalf("carol resolved dan's records: %+v", other)
	}
	// The same paper in a team library is not a duplicate of dan's own.
	if res, err := w.s.ImportIDs(ctx, w.ann, w.teamLib, "31194879", 0); err != nil || res.Added != 1 {
		t.Fatalf("team paste %+v %v", res, err)
	}
	// Duplicates by title, year and first author, and by DOI.
	base := csl.Item{Type: "article-journal", Title: "A randomised trial of penicillin prophylaxis", Author: []csl.Name{{Family: "Beaton", Given: "A"}}, Issued: csl.NewDate(2022, 0, 0)}
	a, _ := w.s.Create(ctx, w.dan, g, NewRecord{CSL: base})
	b2 := base
	b2.Title = "A Randomised Trial of Penicillin Prophylaxis."
	b, _ := w.s.Create(ctx, w.dan, g, NewRecord{CSL: b2})
	groups, err := w.s.Duplicates(ctx, g, DuplicateQuery{})
	if err != nil || len(groups) != 1 || groups[0].Reason != "title" || groups[0].IDs[0] != a.ID || groups[0].IDs[1] != b.ID {
		t.Fatalf("groups %+v %v", groups, err)
	}
}

func TestNoLiterature(t *testing.T) {
	w := newWorld(t)
	s := New(w.pool, nil, nil, nil, w.box, "x")
	if _, err := s.ImportIDs(context.Background(), w.dan, w.personal, "31194879", 0); !errors.Is(err, ErrNoLiterature) {
		t.Fatalf("%v", err)
	}
}

// TestPersonalNCBIKey: a person's own key is checked with NCBI before it
// is kept, kept sealed, never shown, used for their lookups only, and
// removed on request; a key NCBI later refuses fails their lookups with
// the reason, without falling back to the deployment's key.
func TestPersonalNCBIKey(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.s.SetSettings(ctx, w.dan, SettingsChange{NCBIKey: "bad-key-0123456789abcdef"}); err == nil {
		t.Fatal("a refused key was kept")
	}
	if _, err := w.s.SetSettings(ctx, w.dan, SettingsChange{NCBIKey: "short"}); err == nil {
		t.Fatal("a malformed key was kept")
	}
	st, err := w.s.SetSettings(ctx, w.dan, SettingsChange{NCBIKey: "dan-own-key-0123456789abcdef"})
	if err != nil || !st.NCBIKeySet {
		t.Fatalf("set: %+v %v", st, err)
	}
	var raw []byte
	if err := w.pool.QueryRow(ctx, `SELECT ncbi_key FROM ref_user_settings WHERE user_id = $1`, w.dan.ID).Scan(&raw); err != nil || strings.Contains(string(raw), "dan-own-key") {
		t.Fatalf("the key is not sealed (%v)", err)
	}
	w.calls = nil
	if _, err := w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "asthma"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.PubMed(ctx, w.ann, ncbi.Query{Terms: "asthma children"}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(w.calls, "\n")
	if !strings.Contains(w.calls[0], "api_key=dan-own-key") || strings.Contains(joined, "api_key=dan-own-key") && strings.Count(joined, "api_key=dan-own-key") != 2 ||
		!strings.Contains(joined, "api_key=deployment-key") {
		t.Fatalf("keys used: %v", w.calls)
	}
	// Revoked later: dan's lookups fail with the reason, ann's work.
	sealed, _ := w.box.Seal([]byte("bad-revoked-key-0123456789"), sealContext(w.dan.ID))
	if _, err := w.pool.Exec(ctx, `UPDATE ref_user_settings SET ncbi_key = $2 WHERE user_id = $1`, w.dan.ID, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.PubMed(ctx, w.dan, ncbi.Query{Terms: "growth velocity"}); !errors.Is(err, ncbi.ErrPersonalKey) {
		t.Fatalf("a revoked key: %v", err)
	}
	if _, err := w.s.PubMed(ctx, w.ann, ncbi.Query{Terms: "growth velocity"}); err != nil {
		t.Fatalf("ann: %v", err)
	}
	st, err = w.s.SetSettings(ctx, w.dan, SettingsChange{NCBIKey: ""})
	if err != nil || st.NCBIKeySet {
		t.Fatalf("removed: %+v %v", st, err)
	}
	// Gone with the account.
	if _, err := w.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, w.dan.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = w.pool.QueryRow(ctx, `SELECT count(*) FROM ref_user_settings WHERE user_id = $1`, w.dan.ID).Scan(&n)
	if n != 0 {
		t.Fatal("the settings outlived the account")
	}
}
