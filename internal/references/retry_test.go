package references

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// Check the retry list independently of the human messages, which are
// limited to 50 even when many more inputs could not be added.
func checkRetry(t *testing.T, got Imported, want ...string) {
	t.Helper()
	if !slices.Equal(got.Retry, want) || len(got.Problems) != min(50, len(want)) {
		t.Errorf("retry %q, want %q, messages %d", got.Retry, want, len(got.Problems))
	}
}

func TestPasteRetryOnlyFailures(t *testing.T) {
	w := newCheckWorld(t)
	paste := func(raw string, added, duplicates int) Imported {
		t.Helper()
		got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, raw, 0)
		if err != nil || got.Added != added || got.Duplicates != duplicates {
			t.Fatalf("pasted %q: %+v, error %v", raw, got, err)
		}
		return got
	}
	checkRetry(t, paste("PMID: 31194879; oops", 1, 0), "oops")
	checkRetry(t, paste("31194879, oops", 0, 1), "oops")
	checkRetry(t, paste("PMID:31194879", 0, 1))
	// Each failed input must survive pasting again. A decoded DOI may
	// itself contain a separator. Repeated inputs share one lookup.
	missing := []string{"PMC999999", "arXiv:2001.12345", "https://doi.org/10.1234/a%3Bb", "9780262033848", "PMID:33301246", "33301246"}
	got := paste(strings.Join(missing, ",")+" 31194879", 0, 1)
	checkRetry(t, got, missing...)
	checkRetry(t, paste(strings.Join(got.Retry, "\n"), 0, 0), missing...)
	var bad []string
	for i := range 63 {
		bad = append(bad, fmt.Sprintf("unknown-%d", i))
	}
	checkRetry(t, paste("31194879 "+strings.Join(bad, ";"), 0, 1), bad...)
}

// The HTTP request allows 100,000 characters. Repeated inputs still
// count towards that bound, while the lookup limit counts distinct IDs.
func TestPasteRetryBounds(t *testing.T) {
	w := newWorld(t)
	got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, strings.Repeat("x ", 50000), 0)
	if err != nil || len(got.Retry) != 50000 || len(got.Problems) != 50 || len(strings.Join(got.Retry, "\n")) > 100000 {
		t.Fatalf("retry %d inputs, %d messages, error %v", len(got.Retry), len(got.Problems), err)
	}
	var text strings.Builder
	for i := 1; i <= maxPastedIDs+1; i++ {
		fmt.Fprintln(&text, i)
	}
	if _, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, text.String(), 0); err == nil {
		t.Error("too many PMIDs accepted")
	}
	got, err = w.s.ImportIDs(t.Context(), w.dan, w.personal, strings.Repeat("31194879 ", maxPastedIDs+1), 0)
	if err != nil || got.Added != 1 || got.Duplicates != 0 || len(got.Retry) != 0 {
		t.Fatalf("repeated PMID added %d, duplicates %d, retry %d, error %v", got.Added, got.Duplicates, len(got.Retry), err)
	}
}

// Source records pass the same checks as typed records. A bad record
// must leave a retry alongside any other failures in the paste.
func TestPasteRetryRejectedRecord(t *testing.T) {
	w := newWorld(t)
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/works/10.1234/huge/") {
			fmt.Fprintf(rw, `{"DOI":"10.1234/huge","title":%q,"type":"journal-article"}`, strings.Repeat("x", maxTitle+1))
			return true
		}
		return false
	}
	got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, "10.1234/huge 31194879 bad", 0)
	if err != nil || got.Added != 1 || got.Duplicates != 0 {
		t.Fatalf("paste %+v, error %v", got, err)
	}
	checkRetry(t, got, "10.1234/huge", "bad")
	if len(got.Problems) == 0 || got.Problems[0] != "10.1234/huge: The title is too long" {
		t.Errorf("missing reason for rejected source record: %q", got.Problems)
	}
}

// An insert error rolls back the complete batch. Returning an error
// lets the caller keep the original paste, including its valid inputs.
func TestPasteRetryInsertRollback(t *testing.T) {
	w := newWorld(t)
	w.hook = func(rw http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/works/10.1234/invalid/") {
			// A zero byte is valid in JSON strings but not PostgreSQL text.
			fmt.Fprint(rw, `{"DOI":"10.1234/invalid","title":"bad\u0000title","type":"journal-article"}`)
			return true
		}
		return false
	}
	got, err := w.s.ImportIDs(t.Context(), w.dan, w.personal, "31194879 10.1234/invalid bad", 0)
	if err == nil || got.Added != 0 || len(got.IDs) != 0 {
		t.Fatalf("failed transaction reported %+v, error %v", got, err)
	}
	var count int
	if err := w.pool.QueryRow(t.Context(), "SELECT count(*) FROM ref_items WHERE library_id=$1", w.personal.Library).Scan(&count); err != nil || count != 0 {
		t.Fatalf("saved %d records after failure, error %v", count, err)
	}
}
