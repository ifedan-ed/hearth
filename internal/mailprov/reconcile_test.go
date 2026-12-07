package mailprov

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeServer answers the management API's session and directory pages
// from a list of accounts, and lets a test spoil the answers.
type fakeServer struct {
	accounts []map[string]any
	// spoil changes a page's query and get answers before they are sent.
	spoil func(pos int, q, g map[string]any)
	pages int
	// sorts is each page's sort as it was asked for.
	sorts []string
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/jmap/session" {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities":    map[string]any{"urn:ietf:params:jmap:core": map[string]any{"maxObjectsInGet": 3, "maxObjectsInSet": 3}, "urn:hearth-mail:jmap": map[string]any{}},
			"primaryAccounts": map[string]string{"urn:hearth-mail:jmap": "key"}})
		return
	}
	var req struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var args struct {
		Position, Limit int
		Sort            json.RawMessage
	}
	_ = json.Unmarshal(req.MethodCalls[0][1], &args)
	f.pages++
	f.sorts = append(f.sorts, string(args.Sort))
	end := min(args.Position+args.Limit, len(f.accounts))
	page := f.accounts[min(args.Position, len(f.accounts)):end]
	ids := []any{}
	list := []any{}
	for _, a := range page {
		ids = append(ids, a["id"])
		list = append(list, a)
	}
	q := map[string]any{"ids": ids, "total": len(f.accounts), "position": args.Position}
	g := map[string]any{"list": list, "notFound": []any{}}
	if f.spoil != nil {
		f.spoil(args.Position, q, g)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"methodResponses": []any{[]any{"x:Account/query", q, "q"}, []any{"x:Account/get", g, "g"}}})
}

// TestDirectoryPages: the directory is read in pages of the server's own
// size, one request each, and any listing that does not hold together is
// refused whole: a page with fewer accounts than ids, an id the server
// then says it has not, a total that moves between pages, a page that
// ends early, an account of another domain, the same account twice.
func TestDirectoryPages(t *testing.T) {
	accounts := func() []map[string]any {
		var out []map[string]any
		for i := 0; i < 8; i++ {
			out = append(out, map[string]any{"id": fmt.Sprintf("a%d", i), "@type": "User", "name": fmt.Sprintf("p%d", i), "domainId": "d",
				"emailAddress": fmt.Sprintf("p%d@example.org", i), "quotas": map[string]any{"maxDiskQuota": 100 << 20}, "externalId": OldMark(int64(i))})
		}
		return out
	}
	read := func(f *fakeServer) ([]DirAccount, error) {
		srv := httptest.NewServer(f)
		defer srv.Close()
		return NewClient(srv.URL, "key", nil).Directory(context.Background(), "d")
	}
	f := &fakeServer{accounts: accounts()}
	list, err := read(f)
	if err != nil || len(list) != 8 || f.pages != 3 || list[7].Address != "p7@example.org" || list[0].QuotaMB() != 100 || *list[3].ExternalID != OldMark(3) {
		t.Fatalf("%d accounts in %d pages: %v", len(list), f.pages, err)
	}
	// Every page asks for one order, said outright (the server's own
	// default is newest first, where an account made meanwhile would move
	// every later page).
	for _, sort := range f.sorts {
		if sort != `[{"isAscending":true,"property":"id"}]` {
			t.Fatalf("a page sorted by %s", sort)
		}
	}
	if list, err := read(&fakeServer{}); err != nil || len(list) != 0 {
		t.Fatalf("an empty domain: %d %v", len(list), err)
	}
	for name, spoil := range map[string]func(pos int, q, g map[string]any){
		"fewer accounts than ids": func(pos int, q, g map[string]any) {
			if pos == 3 {
				g["list"] = g["list"].([]any)[:1]
			}
		},
		"an id not found": func(pos int, q, g map[string]any) {
			if pos == 0 {
				g["list"], g["notFound"] = g["list"].([]any)[:2], []any{"a2"}
			}
		},
		"the total moves": func(pos int, q, g map[string]any) {
			if pos == 3 {
				q["total"] = 5
			}
		},
		"a page ends early": func(pos int, q, g map[string]any) {
			if pos == 3 {
				q["ids"], g["list"] = []any{}, []any{}
			}
		},
		"no total": func(pos int, q, g map[string]any) { delete(q, "total") },
		"another domain's account": func(pos int, q, g map[string]any) {
			if pos == 0 {
				g["list"].([]any)[0] = map[string]any{"id": "a0", "@type": "User", "domainId": "other"}
			}
		},
		"the same account twice": func(pos int, q, g map[string]any) {
			if pos == 3 {
				q["ids"], g["list"] = []any{"a0", "a1", "a2"}, []any{map[string]any{"id": "a0", "domainId": "d"}, map[string]any{"id": "a1", "domainId": "d"}, map[string]any{"id": "a2", "domainId": "d"}}
			}
		},
	} {
		if list, err := read(&fakeServer{accounts: accounts(), spoil: spoil}); !errors.Is(err, ErrIncomplete) || list != nil {
			t.Errorf("%s: %d accounts, %v", name, len(list), err)
		}
	}
}

// TestRenameOffer: a rename is offered only after the person's name
// changed and the pattern then gives another address; a numbered address
// (a taken one's) counts as the pattern's, and a changed pattern alone
// offers nothing.
func TestRenameOffer(t *testing.T) {
	for _, c := range []struct{ pattern, local, namedFor, name, username, want string }{
		{"first.last", "ada.lovelace", "Ada Lovelace", "Ada King", "ada", "ada.king"},
		{"first.last", "ada.lovelace2", "Ada Lovelace", "Ada King", "ada", "ada.king"},
		{"first.last", "ada.lovelace", "Ada Lovelace", "Ada Lovelace", "ada", ""},
		{"first.last", "ada.lovelace2", "Ada Lovelace", "Ada  LOVELACE", "ada", ""},
		{"flast", "ada.lovelace", "Ada Lovelace", "Ada Lovelace", "ada", ""}, // the pattern changed, the name did not
		{"first.last", "grace", "Grace", "Grace Example", "gh", "grace.example"},
		{"username", "ada", "Ada Lovelace", "Ada King", "ada", ""},
		{"first.last", "ada.lovelace", "", "Ada King", "ada", ""}, // not known what it was made for
	} {
		if got := RenameOffer(c.pattern, c.local, c.namedFor, c.name, c.username); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// TestSuspicious: one or two mailboxes are acted on whatever the size;
// more only up to a tenth.
func TestSuspicious(t *testing.T) {
	for _, c := range []struct {
		n, of int
		want  bool
	}{{0, 0, false}, {1, 1, false}, {2, 3, false}, {3, 5, true}, {3, 30, false}, {4, 30, true}, {50, 500, false}, {51, 500, true}, {3, 0, true}} {
		if got := suspicious(c.n, c.of); got != c.want {
			t.Errorf("%d of %d: %v", c.n, c.of, got)
		}
	}
}

// TestReadMark: this install's marks name a person here; old marks
// ("hearth:<id>") are told apart (this Hearth's only where its rows say
// so); another install's, or a "hearth:" mark that does not parse, is
// another Hearth's and never this one's.
func TestReadMark(t *testing.T) {
	const inst = "00112233445566778899aabbccddeeff"
	s := func(v string) *string { return &v }
	for _, c := range []struct {
		ext  *string
		kind int
		id   int64
	}{
		{nil, markNone, 0},
		{s("scim-7"), markNone, 0},
		{s(OldMark(42)), markOld, 42},
		{s(MarkOf(inst, 42)), markOurs, 42},
		{s("hearth:ffeeddccbbaa99887766554433221100:42"), markForeign, 0},
		{s("hearth:" + inst + ":x"), markForeign, 0},
		{s("hearth:"), markForeign, 0},
	} {
		if kind, id := readMark(c.ext, inst); kind != c.kind || id != c.id {
			t.Errorf("%v: %d %d, not %d %d", strOf(c.ext), kind, id, c.kind, c.id)
		}
	}
}
