package files_test

import (
	"testing"

	"hearth/internal/files"
)

func TestSearchNameMisspelling(t *testing.T) {
	e := newEnv(t, nil)
	ada := e.user("ada")
	ben := e.user("ben")
	e.write(ada, "/Quarterly-notes.txt", "report")
	e.write(ada, "/Budget_2028.pdf", "draft")
	e.write(ada, "/Quartermaster.pdf", "extra")
	e.write(ada, "/Résumé.PDF", "document")
	e.write(ben, "/Quatrerly.txt", "personal")
	e.write(ben, "/Quarterly.txt", "personal")

	find := func(q string, want ...string) {
		t.Helper()
		rows, err := e.svc.Search(e.ctx, ada, q, 20)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(want) {
			t.Fatalf("%q returned %d results, want %d", q, len(rows), len(want))
		}
		for i, path := range want {
			if rows[i].Path != path {
				t.Fatalf("%q returned %q, want %q", q, rows[i].Path, path)
			}
		}
	}
	for _, q := range []string{"qUARTERLY", "uarterl", "quatrerly", "quaterly", "quaRterxly", "quxrterly"} {
		find(q, "/Quarterly-notes.txt")
	}
	find("budegt", "/Budget_2028.pdf")
	find("Résmué", "/Résumé.PDF")
	find("qutrly")
	find("udgt")
	find("q%arterly")
	find("q_arterly")
	find("qua.terly")
	find("quarterly$")
	find("qu[a]terly")
	find("q*arterly")
	e.write(ada, "/Quatrerly memo.md", "a closer match")
	find("quatrerly", "/Quatrerly memo.md")

	if _, err := e.svc.Mkdir(e.ctx, ada, "/Invoices.2027"); err != nil {
		t.Fatal(err)
	}
	find("invocies", "/Invoices.2027")
}

func TestSearchNameTypoCursor(t *testing.T) {
	e := newEnv(t, nil)
	ada := e.user("ada")
	for _, f := range []string{"one", "two", "three", "four", "five"} {
		e.write(ada, "/Quarterly "+f+".txt", "data")
	}
	var next *files.NameCursor
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		rows, after, err := e.svc.SearchPage(e.ctx, ada, "quatrerly", 2, next)
		if err != nil || len(rows) != min(2, 5-2*i) || (after == nil) != (i == 2) {
			t.Fatalf("page %d: %d rows, cursor %v, error %v", i, len(rows), after, err)
		}
		for _, row := range rows {
			if seen[row.Path] || row.Path == "/Quatrerly.txt" {
				t.Fatalf("unexpected result on page %d: %q", i, row.Path)
			}
			seen[row.Path] = true
		}
		next = after
		if i == 0 {
			// A new literal hit must not switch a running search to a different list.
			e.write(ada, "/Quatrerly.txt", "new")
		}
	}
	if len(seen) != 5 {
		t.Fatalf("saw %d names", len(seen))
	}
}
