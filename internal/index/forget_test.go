package index

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

// indexed is how many documents of a kind and ref the index holds.
func indexed(t *testing.T, s *Service, kind, ref string) int {
	t.Helper()
	var n int
	if err := s.Pool.QueryRow(context.Background(), `SELECT count(*) FROM index_docs WHERE kind = $1 AND ref = $2`, kind, ref).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestGoneWhileRead: a document deleted, or kept out of search, while its
// job reads it leaves no row behind: what forgot it came before the row.
func TestGoneWhileRead(t *testing.T) {
	s, src, _ := ocrService(t)
	src.files["a.pdf"] = ocrFile{"a.pdf", "application/pdf", []byte("one")}
	var loads atomic.Int32
	src.loading = func(string) {
		if loads.Add(1) == 2 {
			src.mu.Lock()
			delete(src.files, "a.pdf")
			src.mu.Unlock()
		}
	}
	if err := s.IndexNow(context.Background(), "file", "a.pdf"); err != nil {
		t.Fatal(err)
	}
	if loads.Load() != 2 || indexed(t, s, "file", "a.pdf") != 0 {
		t.Errorf("after %d looks at it, %d rows left", loads.Load(), indexed(t, s, "file", "a.pdf"))
	}
}

// twoTables is a source of pages and rows, each numbered for itself.
type twoTables struct{ *ocrFiles }

func (twoTables) Kinds() []string { return []string{"page", "row"} }
func (twoTables) OwnRefs()        {}
func (s twoTables) Load(ctx context.Context, kind, ref string) (Loaded, error) {
	ld, err := s.ocrFiles.Load(ctx, kind, kind+ref)
	ld.Doc.Ref = ref
	return ld, err
}

// TestRowGonePageStays: a row that is gone takes only itself out of the
// index, not the page of the same number.
func TestRowGonePageStays(t *testing.T) {
	pool := testenv.Postgres(t)
	log := slog.New(slog.DiscardHandler)
	s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, Reader: scanReader{}})
	src := twoTables{&ocrFiles{files: map[string]ocrFile{
		"page57": {"page.pdf", "application/pdf", []byte("page")},
		"row57":  {"row.pdf", "application/pdf", []byte("row")},
	}}}
	s.AddSource(src)
	s.Register()
	ctx := context.Background()
	for _, kind := range []string{"page", "row"} {
		if err := s.IndexNow(ctx, kind, "57"); err != nil {
			t.Fatal(err)
		}
	}
	delete(src.files, "row57")
	if err := s.IndexNow(ctx, "row", "57"); err != nil {
		t.Fatal(err)
	}
	if indexed(t, s, "row", "57") != 0 || indexed(t, s, "page", "57") != 1 {
		t.Errorf("rows %d, pages %d: want 0 and 1", indexed(t, s, "row", "57"), indexed(t, s, "page", "57"))
	}
}

// TestTriedWhileTheServerIsAway: a document and a scan's page get the
// tries of a day, so a mail server or a storage away for a while leaves
// nothing out of search.
func TestTriedWhileTheServerIsAway(t *testing.T) {
	s, _, _ := ocrService(t)
	ctx := context.Background()
	if err := s.Queue(ctx, []Ref{{"file", "1"}}, Now); err != nil {
		t.Fatal(err)
	}
	if err := s.queueOCR(ctx, make([]byte, 32), 1, Now); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{kindDoc, kindOCR} {
		var tries int
		if err := s.Pool.QueryRow(ctx, `SELECT max_attempts FROM jobs WHERE kind = $1`, kind).Scan(&tries); err != nil || tries != jobs.MailAttempts {
			t.Errorf("%s is tried %d times, %v", kind, tries, err)
		}
	}
}
