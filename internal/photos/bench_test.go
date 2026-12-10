package photos_test

// BenchmarkTimelineSpine and BenchmarkTimelineWindow: the timeline's two
// requests over a generated library of 100,000 photos, in the service
// (no HTTP). The budgets themselves are held by
// internal/httpapi TestPhotosTimelineBudgets, through the whole API.

import (
	"context"
	"log/slog"
	"testing"

	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/photos"
	"hearth/internal/photos/photogen"
	"hearth/internal/storage/local"
	"hearth/internal/testenv"
)

func benchLibrary(b *testing.B) (*photos.Service, files.User) {
	pool := testenv.Postgres(b)
	kv := testenv.Valkey(b)
	store, err := local.New(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	fs := files.New(files.Deps{Pool: pool, Primary: store, Hub: events.NewHub(kv, slog.Default()), Log: slog.Default(), Locks: files.NewLocks(kv)})
	ctx := context.Background()
	var id int64
	if err := pool.QueryRow(ctx, "INSERT INTO users (username, password_hash, webauthn_handle) VALUES ('bench', 'x', decode(md5('bench') || md5('hearth'), 'hex')) RETURNING id").Scan(&id); err != nil {
		b.Fatal(err)
	}
	u := files.User{ID: id, Username: "bench"}
	if _, err := fs.Mkdir(ctx, u, "/Photos"); err != nil {
		b.Fatal(err)
	}
	if _, err := photogen.GenerateLibrary(ctx, pool, photogen.PhotoLibrary{UserID: id, Count: 100_000, Seed: 3}); err != nil {
		b.Fatal(err)
	}
	s := photos.New(photos.Deps{Pool: pool, Files: fs, Jobs: jobs.New(pool, slog.Default(), 1), Log: slog.Default()})
	return s, u
}

func BenchmarkTimelineSpine(b *testing.B) {
	s, u := benchLibrary(b)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Forget(u.ID) // computed afresh each time
		if sp, err := s.Timeline(ctx, u, "", ""); err != nil || sp.Count != 100_000 {
			b.Fatal(err, sp.Count)
		}
	}
}

func BenchmarkTimelineWindow(b *testing.B) {
	s, u := benchLibrary(b)
	ctx := context.Background()
	sp, err := s.Timeline(ctx, u, "", "")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		from := (i * 7919 * 500) % 99_500
		if _, err := s.WindowOf(ctx, u, "", "", from, 500, sp.Version); err != nil {
			b.Fatal(err)
		}
	}
}
