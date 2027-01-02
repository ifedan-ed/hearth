package httpapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/index"
	"hearth/internal/index/filesrc"
	"hearth/internal/llm/llmtest"
)

// The content index through the API, against real Postgres, Valkey and
// (when TEST_QDRANT_URL is set, as scripts/test.sh does) Qdrant, with the
// stand-in model's embeddings: what a person finds, and that nobody finds
// what they may not read, by either finder, in snippets or in counts.

// indexEnv is Hearth with the job runner running, the stand-in LiteLLM
// and the test Qdrant; meaning reports whether search by meaning is on.
func indexEnv(t *testing.T, tweak ...func(*config.Config)) (e *env, llm *llmtest.Server, meaning bool) {
	t.Helper()
	llm = llmtest.New()
	ls := httptest.NewServer(llm)
	t.Cleanup(ls.Close)
	qurl, qkey := os.Getenv("TEST_QDRANT_URL"), os.Getenv("TEST_QDRANT_KEY")
	e = newEnv(t, func(c *config.Config) {
		c.LiteLLM = config.LiteLLM{URL: ls.URL, Key: llmtest.Key}
		c.Qdrant = config.Qdrant{URL: qurl, Key: qkey}
		c.Jobs = config.Jobs{PauseMemory: 100, PauseCPU: 100, TimeZone: time.UTC}
		for _, f := range tweak {
			f(c)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	set, err := e.app.Content.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set.RateDay, set.RateNight = 100000, 100000
	if qurl != "" {
		set.EmbedModel = "standin-embed"
		meaning = true
	}
	if _, err := e.app.Content.SetSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	e.runJobs()
	return e, llm, meaning
}

// settle waits until the index has nothing left to do: the changes'
// nudge (two seconds) has passed and no index job is due.
func settle(t *testing.T, e *env) {
	t.Helper()
	// A loaded test server reads a long PDF slowly: wait up to 90 s.
	settleFor(t, e, 90*time.Second)
}

// settleFor is settle waiting up to d (a book of thousands of pages).
func settleFor(t *testing.T, e *env, d time.Duration) {
	t.Helper()
	time.Sleep(2500 * time.Millisecond)
	deadline := time.Now().Add(d)
	for {
		var n int
		if err := e.app.Pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind LIKE 'index.%'
			AND state IN ('pending', 'running') AND run_at < now() + interval '30 seconds'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("index jobs still waiting: %d", n)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// search asks the index as c, with extra query parameters; the word
// finders only unless a match is given (the meaning finder always lists
// the nearest of the person's documents, so exact lists are words').
func search(t *testing.T, c *client, q string, extra ...string) resp {
	t.Helper()
	path := "/api/v1/index/search?q=" + url.QueryEscape(q)
	if !strings.Contains(strings.Join(extra, "&"), "match=") {
		path += "&match=words"
	}
	for _, x := range extra {
		path += "&" + x
	}
	return must(t, c.do("GET", path, nil), 200)
}

// hitPaths are the paths of a search's hits, in order.
func hitPaths(r resp) []string {
	var out []string
	for _, h := range r.body["hits"].([]any) {
		out = append(out, h.(map[string]any)["path"].(string))
	}
	return out
}

func TestIndexFindsAndNeverLeaks(t *testing.T) {
	e, llm, meaning := indexEnv(t)
	ctx := context.Background()
	e.user("root", true, "user")
	e.user("alice", false, "user")
	bobU := e.user("bob", false, "user")
	al, bo, ad := e.client(), e.client(), e.client()
	must(t, al.signin("alice", pw), 200)
	must(t, bo.signin("bob", pw), 200)
	must(t, ad.signin("root", pw), 200)

	must(t, al.putBytes("/Docs/invoice.txt", []byte("Invoice INV-2026-0412 from Harper Scientific for the calibration of twelve pipettes. Total 3726.00")), 200)
	must(t, al.putBytes("/Docs/holiday.md", []byte("# Trip\n\nWe went walking in the hills above the lake.")), 200)
	must(t, al.putBytes("/Private/secret.txt", []byte("The zebracode for the safe is 7781.")), 200)
	must(t, al.putBytes("/Notebooks/Work/Ideas/Plan.md", []byte("---\nid: abcdefgh12\n---\n\nA plan about quokkas.")), 200)
	must(t, bo.putBytes("/Mine/bob.txt", []byte("Bob's marmalade recipe, only his.")), 200)
	// An end-to-end folder: never indexed, whatever is written in it.
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Vault"}), 201)
	if _, err := e.app.Pool.Exec(ctx, `INSERT INTO crypt_folders (entry_id, mode, state)
		SELECT id, 'e2ee', 'on' FROM fs_entries WHERE storage_key = 'home:' || $1::bigint AND path = 'Vault'`, e.idOf("alice")); err != nil {
		t.Fatal(err)
	}
	// Bytes a device would have sealed; here plain after the header, to prove the index
	// never reads them.
	fu := files.User{ID: e.idOf("alice"), Username: "alice"}
	if _, _, err := e.app.Files.Write(ctx, fu, "/Vault/"+strings.Repeat("ab", 16), strings.NewReader(sealedHead+"vaultword sealed"), int64(len(sealedHead)+16), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	settle(t, e)

	// Exact words: the invoice, with the match marked.
	r := search(t, al, "INV-2026-0412")
	if p := hitPaths(r); len(p) == 0 || p[0] != "/Docs/invoice.txt" {
		t.Fatalf("exact: %s", r.raw)
	}
	h := r.body["hits"].([]any)[0].(map[string]any)
	ps := h["passages"].([]any)
	if h["link"] != "/files/all/Docs/invoice.txt" || len(ps) == 0 || len(ps[0].(map[string]any)["marks"].([]any)) == 0 {
		t.Fatalf("hit: %s", r.raw)
	}
	if _, has := h["score"]; has {
		t.Fatal("a score left the index")
	}
	// A Notes page is a note, its front matter not words.
	r = search(t, al, "quokkas", "kind=note")
	if p := hitPaths(r); len(p) != 1 || p[0] != "/Notebooks/Work/Ideas/Plan.md" {
		t.Fatalf("note: %v", p)
	}
	// It opens in Notes, as what Notes finds does.
	if h := r.body["hits"].([]any)[0].(map[string]any); !strings.HasPrefix(fmt.Sprint(h["link"]), "/notes/p/") {
		t.Fatalf("a note's link: %v", h["link"])
	}
	if p := hitPaths(search(t, al, "abcdefgh12", "match=words")); len(p) != 0 {
		t.Fatalf("front matter found: %v", p)
	}
	// By meaning (the stand-in's vectors share words, so this is the
	// wiring, not the model's quality).
	if meaning {
		r := search(t, al, "pipettes calibration Harper", "match=meaning")
		if r.body["meaning"] != "on" || len(hitPaths(r)) == 0 || hitPaths(r)[0] != "/Docs/invoice.txt" {
			t.Fatalf("meaning: %s", r.raw)
		}
	}

	// Nobody finds another's private words, by any finder: not the
	// document, not its words in any passage. (The meaning finder always
	// lists the person's own nearest documents; those are theirs.)
	noLeak := func(c *client, q, secret, why string) {
		t.Helper()
		for _, m := range []string{"both", "words", "meaning"} {
			r := search(t, c, q, "match="+m)
			if strings.Contains(string(r.raw), secret) {
				t.Fatalf("%s (%s): %s", why, m, r.raw)
			}
			if m == "words" && len(r.body["hits"].([]any)) != 0 {
				t.Fatalf("%s (words): %s", why, r.raw)
			}
		}
	}
	noLeak(bo, "zebracode", "secret.txt", "bob found alice's private file")
	noLeak(al, "marmalade", "bob.txt", "alice found bob's file")
	noLeak(al, "vaultword", "Vault", "an end-to-end folder was searched")
	var vault int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE path LIKE 'Vault/%'`).Scan(&vault)
	if vault != 0 {
		t.Fatal("an end-to-end folder's file has an index row")
	}

	// A share: found while it lasts, not a moment after.
	sh := shareTo(t, al, map[string]any{"path": "/Private", "type": "user", "withId": bobU.ID, "permissions": 1})
	if p := hitPaths(search(t, bo, "zebracode")); len(p) != 1 || p[0] != "/Private/secret.txt" {
		t.Fatalf("shared: %v", p)
	}
	must(t, al.do("DELETE", "/api/v1/shares/"+itoa(int64(sh.body["id"].(float64))), nil), 204)
	noLeak(bo, "zebracode", "secret.txt", "a withdrawn share still matched")

	// A team's space: its members find its library's files, others do
	// not.
	must(t, al.do("POST", "/api/v1/teams", map[string]string{"name": "Finance"}), 201)
	must(t, al.putBytes("/Finance/budget.txt", []byte("The budgetword for next year.")), 200)
	settle(t, e)
	if p := hitPaths(search(t, al, "budgetword")); len(p) != 1 || p[0] != "/Finance/budget.txt" {
		t.Fatalf("team space: %v", p)
	}
	noLeak(bo, "budgetword", "budget.txt", "a team's space matched for someone not in it")

	// A copy costs no reading and no embedding: same text row. The team's
	// Home page is indexed in its own time, so one that arrives meanwhile
	// is its own text and call.
	var texts, texts2, pages, pages2 int
	const numPages = `SELECT count(*) FROM index_docs WHERE kind = 'page' AND state = 'ready'`
	_ = e.app.Pool.QueryRow(ctx, numPages).Scan(&pages)
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_texts`).Scan(&texts)
	calls := llm.EmbedCalls()
	must(t, al.do("POST", "/api/v1/files/copy", map[string]any{"from": "/Docs/invoice.txt", "to": "/Docs/invoice copy.txt"}), 200)
	settle(t, e)
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_texts`).Scan(&texts2)
	_ = e.app.Pool.QueryRow(ctx, numPages).Scan(&pages2)
	if late := pages2 - pages; texts2 != texts+late || llm.EmbedCalls() > calls+late {
		var docs string
		_ = e.app.Pool.QueryRow(ctx, `SELECT string_agg(kind || ' ' || ref || ' ' || path || ' ' || state || ' ' || indexed_at, E'\n' ORDER BY id) FROM index_docs`).Scan(&docs)
		t.Fatalf("a copy was read again: texts %d to %d, embedding calls %d to %d; the documents:\n%s", texts, texts2, calls, llm.EmbedCalls(), docs)
	}
	if p := hitPaths(search(t, al, "INV-2026-0412")); len(p) != 2 {
		t.Fatalf("copy not found: %v", p)
	}
	if meaning {
		if p := hitPaths(search(t, al, "pipettes calibration Harper", "match=meaning")); len(p) < 2 || !strings.Contains(p[0]+p[1], "invoice copy.txt") {
			t.Fatalf("copy's vectors: %v", p)
		}
	}

	// A move keeps it found at its new place; the trash forgets it.
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Archive"}), 201)
	must(t, al.do("POST", "/api/v1/files/move", map[string]any{"from": "/Docs", "to": "/Archive/Docs"}), 200)
	settle(t, e)
	if p := hitPaths(search(t, al, "INV-2026-0412")); len(p) != 2 || !strings.HasPrefix(p[0], "/Archive/Docs/") {
		t.Fatalf("moved: %v", p)
	}
	if meaning {
		p := hitPaths(search(t, al, "pipettes calibration Harper", "match=meaning", "folder="+url.QueryEscape("/Archive")))
		if len(p) < 2 || !strings.HasPrefix(p[0], "/Archive/Docs/invoice") || !strings.HasPrefix(p[1], "/Archive/Docs/invoice") {
			t.Fatalf("moved, by meaning in its folder: %v", p)
		}
		for _, x := range p {
			if !strings.HasPrefix(x, "/Archive/") {
				t.Fatalf("outside the folder: %v", p)
			}
		}
	}
	must(t, al.do("DELETE", "/api/v1/files?path="+url.QueryEscape("/Archive/Docs/holiday.md"), nil), 204)
	settle(t, e)
	if p := hitPaths(search(t, al, "walking hills lake")); len(p) != 0 {
		t.Fatalf("trashed file found: %v", p)
	}
	// A document job that finds its file in the trash (queued before the
	// file was trashed) lets it go, not fails: the trash's storage
	// ("trash:<id>") has no backend to open, and the job once failed on it
	// ("files: unknown storage").
	var trashedID int64
	if err := e.app.Pool.QueryRow(ctx, `SELECT id FROM fs_entries WHERE storage_key LIKE 'trash:%' AND name = 'holiday.md'`).Scan(&trashedID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Content.Queue(ctx, []index.Ref{{Kind: filesrc.KindFile, Ref: strconv.FormatInt(trashedID, 10)}}, index.Now); err != nil {
		t.Fatal(err)
	}
	settle(t, e)
	var trashErrs int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'index.doc' AND last_error LIKE '%unknown storage%'`).Scan(&trashErrs)
	if trashErrs != 0 {
		t.Fatalf("%d index jobs failed on a trashed file", trashErrs)
	}

	// A folder kept out is forgotten at once, and back when let in.
	ex := must(t, al.do("POST", "/api/v1/me/index/excluded", map[string]string{"path": "/Archive"}), 200)
	if p := hitPaths(search(t, al, "INV-2026-0412")); len(p) != 0 {
		t.Fatalf("kept-out folder found: %v", p)
	}
	must(t, al.do("POST", "/api/v1/me/index/excluded", map[string]string{"path": "/Finance"}), 400)
	id := int64(ex.body["folders"].([]any)[0].(map[string]any)["id"].(float64))
	must(t, al.do("DELETE", fmt.Sprintf("/api/v1/me/index/excluded/%d", id), nil), 204)
	settle(t, e)
	if p := hitPaths(search(t, al, "INV-2026-0412")); len(p) != 2 {
		t.Fatalf("let back in: %v", p)
	}

	// The admin view counts and the settings check the model.
	st := must(t, ad.do("GET", "/api/v1/admin/index", nil), 200)
	if st.body["ready"].(float64) < 5 || st.body["settings"].(map[string]any)["enabled"] != true {
		t.Fatalf("status: %s", st.raw)
	}
	must(t, al.do("GET", "/api/v1/admin/index", nil), 403)
	if meaning {
		set := st.body["settings"].(map[string]any)
		set["embedModel"] = "standin"
		if r := ad.do("PUT", "/api/v1/admin/index", set); r.status != 422 {
			t.Fatalf("a chat model as the embedding model: %d %s", r.status, r.raw)
		}
	}
}

// A space's document library is found by those Files shows it to.
func TestIndexSpaceLibrary(t *testing.T) {
	e, _, _ := indexEnv(t)
	ownerID := e.user("olive", false, "user").ID
	e.user("stan", false, "user")
	o, st := e.client(), e.client()
	must(t, o.signin("olive", pw), 200)
	must(t, st.signin("stan", pw), 200)
	must(t, o.do("POST", "/api/v1/teams", map[string]string{"name": "Crew"}), 201)
	// The team's space's library joins Olive's tree (her mount table is
	// cached a few seconds).
	e.app.Files.Invalidate(ownerID)
	must(t, o.putBytes("/Crew/rota.txt", []byte("The librarycode rota for May.")), 200)
	settle(t, e)
	if p := hitPaths(search(t, o, "librarycode")); len(p) != 1 || p[0] != "/Crew/rota.txt" {
		t.Fatalf("library: %v", p)
	}
	if r := search(t, st, "librarycode"); len(r.body["hits"].([]any)) != 0 {
		t.Fatalf("a stranger found the library: %s", r.raw)
	}
	var scope string
	_ = e.app.Pool.QueryRow(context.Background(), `SELECT scope FROM index_docs WHERE path LIKE '%rota.txt'`).Scan(&scope)
	if !strings.HasPrefix(scope, "lib:") {
		t.Fatalf("scope %q", scope)
	}
}

// A folder that moved, or came back from the trash, and had its encryption
// turned on before the index read the change: its files are found, and in
// their new place. A folder encrypted at rest is indexed; one encrypted end
// to end never is, and what was found at its place before is not found.
func TestIndexFolderMovedThenEncrypted(t *testing.T) {
	e, _, _ := indexEnv(t)
	ctx := context.Background()
	u := e.user("olive", false, "user")
	fu := files.User{ID: u.ID, Username: "olive"}
	c := e.client()
	must(t, c.signin("olive", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Archive"}), 201)
	must(t, c.putBytes("/Moved/a.txt", []byte("The movedphrase.")), 200)
	must(t, c.putBytes("/Back/b.txt", []byte("The backphrase.")), 200)
	must(t, c.putBytes("/Vault/c.txt", []byte("The vaultphrase.")), 200)
	settle(t, e)
	must(t, c.do("DELETE", "/api/v1/files?path="+url.QueryEscape("/Back"), nil), 204)
	settle(t, e)
	var back int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE path LIKE 'Back/%'`).Scan(&back); err != nil || back != 0 {
		t.Fatalf("index rows of a trashed folder: %d %v", back, err)
	}
	items, err := e.app.Files.Trash(ctx, fu)
	if err != nil || len(items) != 1 {
		t.Fatalf("the trash: %v %v", items, err)
	}

	// Everything at once, within the moments the index gathers changes.
	if _, _, err := e.app.Files.Move(ctx, fu, "/Moved", "/Archive/Moved", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Files.RestoreTrash(ctx, fu, items[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/Archive/Moved", "/Back"} {
		if _, err := e.app.Files.SetEncryption(ctx, fu, p, files.CryptRest, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.Files.Delete(ctx, fu, "/Vault", nil); err != nil {
		t.Fatal(err)
	}
	(&copilotEnv{env: e}).endToEndFolder(fu, "/Vault")
	settle(t, e)

	if p := hitPaths(search(t, c, "movedphrase", "folder="+url.QueryEscape("/Archive"))); len(p) != 1 || p[0] != "/Archive/Moved/a.txt" {
		t.Errorf("moved, then encrypted, searched in its new place: %v", p)
	}
	if p := hitPaths(search(t, c, "backphrase")); len(p) != 1 || p[0] != "/Back/b.txt" {
		t.Errorf("restored, then encrypted: %v", p)
	}
	if p := hitPaths(search(t, c, "vaultphrase")); len(p) != 0 {
		t.Errorf("found where an end-to-end folder is now: %v", p)
	}
	var vault int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE path LIKE 'Vault/%'`).Scan(&vault); err != nil || vault != 0 {
		t.Errorf("index rows under the end-to-end folder: %d %v", vault, err)
	}
}

// A binary upload under a text name must remove the previous revision
// from search. It must not strand a retrying job or hide other files.
func TestIndexBinaryReplacement(t *testing.T) {
	e, _, _ := indexEnv(t)
	e.user("olive", false, "user")
	c := e.client()
	must(t, c.signin("olive", pw), 200)
	must(t, c.putBytes("/minutes.txt", []byte("Previous minutephrase contents.")), 200)
	settle(t, e)
	if paths := hitPaths(search(t, c, "minutephrase")); len(paths) != 1 {
		t.Fatalf("first revision was not searchable: %v", paths)
	}
	must(t, c.putBytes("/minutes.txt", []byte("shouldnotmatch\x00trailing")), 200)
	must(t, c.putBytes("/agenda.txt", []byte("Monday agendaphrase")), 200)
	settle(t, e)
	for _, word := range []string{"minutephrase", "shouldnotmatch"} {
		if paths := hitPaths(search(t, c, word)); len(paths) != 0 {
			t.Fatalf("found %s after replacement: %v", word, paths)
		}
	}
	if paths := hitPaths(search(t, c, "agendaphrase")); len(paths) != 1 || paths[0] != "/agenda.txt" {
		t.Fatalf("another file stopped being searchable: %v", paths)
	}
	var failed int
	if err := e.app.Pool.QueryRow(t.Context(), `SELECT count(*) FROM jobs WHERE kind='index.doc' AND state='failed'`).Scan(&failed); err != nil || failed != 0 {
		t.Fatalf("index jobs failed: %d, %v", failed, err)
	}
}

// The parts of a document joined are its text (whole-document reading).
func TestIndexReadWhole(t *testing.T) {
	e, _, _ := indexEnv(t)
	e.user("alice", false, "user")
	e.user("bob", false, "user")
	al := e.client()
	must(t, al.signin("alice", pw), 200)
	body := strings.Repeat("A long handbook line about refunds and returns.\n\n", 400)
	must(t, al.putBytes("/Handbook.txt", []byte(body)), 200)
	settle(t, e)
	r := search(t, al, "refunds")
	ref := r.body["hits"].([]any)[0].(map[string]any)["ref"].(string)
	ctx := context.Background()
	v := index.Viewer{ID: e.idOf("alice")}
	v.Files.ID, v.Files.Username = v.ID, "alice"
	_, parts, err := e.app.Content.Read(ctx, v, "file", ref)
	if err != nil || len(parts) < 5 {
		t.Fatalf("read: %d parts, %v", len(parts), err)
	}
	var joined strings.Builder
	for _, p := range parts {
		joined.WriteString(p.Body)
	}
	if joined.String() != strings.TrimSpace(body) {
		t.Fatal("the parts do not join to the text")
	}
	b := index.Viewer{ID: e.idOf("bob")}
	b.Files.ID, b.Files.Username = b.ID, "bob"
	if _, _, err := e.app.Content.Read(ctx, b, "file", ref); err == nil {
		t.Fatal("bob read alice's document")
	}
	// A deleted account's documents are forgotten at once.
	if _, err := e.app.Users.Delete(ctx, audit.Actor{Name: "test"}, e.idOf("alice")); err != nil {
		t.Fatal(err)
	}
	var left int
	_ = e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM index_docs WHERE scope = 'home:' || $1::bigint`, v.ID).Scan(&left)
	if left != 0 {
		t.Fatalf("%d documents of a deleted account left", left)
	}
}
