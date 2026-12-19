package index

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

type collectingSource struct {
	*texts
	gone atomic.Bool
}

func (s *collectingSource) Load(ctx context.Context, kind, ref string) (Loaded, error) {
	if s.gone.Load() {
		return Loaded{}, ErrGone
	}
	return s.texts.Load(ctx, kind, ref)
}

// Hold the sweep's DELETE open. The worker can still see the text, but
// its foreign key check waits for the sweep to commit before failing.
// One job should restore a live file and leave a deleted file alone.
func TestIndexDocOrphanSweep(t *testing.T) {
	for _, name := range []string{"live", "deleted"} {
		t.Run(name, func(t *testing.T) {
			pool := testenv.Postgres(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			log := slog.New(slog.DiscardHandler)
			s := New(Deps{Pool: pool, Jobs: jobs.New(pool, log, 1), Log: log, Reader: scanReader{}})
			const body = "Workshop dates and travel arrangements"
			src := &collectingSource{texts: &texts{docs: map[string]Doc{
				"1": {Kind: "file", Title: "Workshop.txt", Path: body, Date: time.Now()},
			}}}
			s.AddSource(src)
			s.Register()
			if _, err := s.sourceText(ctx, body); err != nil {
				t.Fatal(err)
			}
			sweep, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sweep.Rollback(context.Background()) }()
			if n, err := store.New(sweep).ForgetOrphanTexts(ctx); err != nil || n != 1 {
				t.Fatalf("swept %d texts, want one: %v", n, err)
			}
			done := make(chan error, 1)
			go func() { done <- s.runDoc(ctx, []byte(`{"kind":"file","ref":"1"}`)) }()
			for {
				var waiting bool
				if err := sweep.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted
					AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("job returned before reaching the sweep: %v", err)
				case <-time.After(5 * time.Millisecond):
				}
			}
			src.gone.Store(name == "deleted")
			if err := sweep.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("job needed a retry: %v", err)
			}
			var docs, texts, parts int
			if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM index_docs), (SELECT count(*) FROM index_texts),
				(SELECT count(*) FROM index_docs d JOIN index_parts p USING (hash)
				 WHERE d.kind = 'file' AND d.ref = '1' AND d.state = 'ready' AND p.body = $1)`, body).Scan(&docs, &texts, &parts); err != nil {
				t.Fatal(err)
			}
			want := 1
			if name == "deleted" {
				want = 0
			}
			if docs != want || texts != want || parts != want {
				t.Fatalf("documents %d, texts %d, matching parts %d, want %d of each", docs, texts, parts, want)
			}
		})
	}
}
