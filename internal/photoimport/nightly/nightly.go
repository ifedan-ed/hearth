// Package nightly repeats an Immich import every night, so Hearth keeps
// in step with an Immich that stays in use (Maintainer: the import "read only
// and repeated nightly", after his go). It is off until an admin sets up
// a source for an account (`hearth import immich nightly`): one row in
// photo_import_sources, the one setting; no row, no nightly.
//
// It runs in the job lanes like all background work (AGENTS.md): an
// hourly timed job looks for a source due (last run over 20 hours ago,
// and the clock inside the night window, JOBS_NIGHT_HOURS) and queues its
// run as backlog in a lane of width one, so it waits while the server is
// busy, never runs twice at once across instances, and stops when a
// deploy stops the server (the next night finishes it: an import resumes
// where it stopped). The run itself is the same import as the command's,
// incremental after the first complete one, so a night with nothing new
// in Immich costs a listing of what changed.
//
// The Immich key is kept sealed with Hearth's master key
// (internal/secretbox), bound to the account and the address, and opened
// only for the run.
package nightly

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/jobs"
	"hearth/internal/photoimport"
	"hearth/internal/photoimport/immich"
	"hearth/internal/secretbox"
)

// Job kinds and the lane.
const (
	kindTick = "photoimport.tick" // hourly: is a source due?
	kindRun  = "photoimport.run"  // one source's import
	lane     = "photos-import"
	// importer is the one source kind there is.
	importer = "immich"
)

// Every is how long after its last start a source is due again.
const Every = 20 * time.Hour

// Timeout bounds one night's run (a first import of a large library
// takes several nights; each resumes the last).
const Timeout = 8 * time.Hour

// Deps is what the nightly runs with.
type Deps struct {
	Pool     *pgxpool.Pool
	Box      *secretbox.Box
	Jobs     *jobs.Runner
	Importer *photoimport.Importer
	Log      *slog.Logger
	// Night is the night window (empty: any hour, once a day).
	Night jobs.Hours
	// Now is the clock (tests set it).
	Now func() time.Time
}

// Service is the nightly import.
type Service struct{ d Deps }

// New makes the service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Register adds the lane and the kinds. Call once before the runner runs.
func (s *Service) Register() {
	s.d.Jobs.AddLane(jobs.Lane{Name: lane, Width: 1})
	s.d.Jobs.Register(jobs.Kind{Name: kindTick, Every: time.Hour, Handler: s.tick})
	s.d.Jobs.Register(jobs.Kind{Name: kindRun, Lane: lane, Forget: true, Timeout: Timeout, MaxAttempts: 3, Handler: s.run})
}

// Source is a configured nightly source, without its key.
type Source struct {
	UserID       int64
	Username     string
	URL          string
	Albums       bool
	People       bool
	LastStarted  *time.Time
	LastFinished *time.Time
	LastError    string
	LastReport   json.RawMessage
}

// sealContext binds a sealed key to its account and address.
func sealContext(user int64, url string) string {
	return "photoimport-source:" + strconv.FormatInt(user, 10) + ":" + url
}

// Save sets up (or replaces) the account's nightly source. The caller has
// checked the key with Immich.
func (s *Service) Save(ctx context.Context, user int64, url, key string, albums, people bool) error {
	sealed, err := s.d.Box.Seal([]byte(key), sealContext(user, url))
	if err != nil {
		return err
	}
	return store.New(s.d.Pool).PutPhotoImportSource(ctx, store.PutPhotoImportSourceParams{UserID: user, Importer: importer,
		Url: url, KeySealed: sealed, Albums: albums, People: people})
}

// Remove turns the account's nightly off; false when there was none.
func (s *Service) Remove(ctx context.Context, user int64) (bool, error) {
	n, err := store.New(s.d.Pool).DeletePhotoImportSource(ctx, store.DeletePhotoImportSourceParams{UserID: user, Importer: importer})
	return n > 0, err
}

// List lists the configured sources.
func (s *Service) List(ctx context.Context) ([]Source, error) {
	rows, err := store.New(s.d.Pool).PhotoImportSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Source, len(rows))
	for i, r := range rows {
		out[i] = Source{UserID: r.UserID, Username: r.Username, URL: r.Url, Albums: r.Albums, People: r.People,
			LastStarted: r.LastStarted, LastFinished: r.LastFinished, LastError: r.LastError, LastReport: r.LastReport}
	}
	return out, nil
}

// due says whether a source should run now.
func (s *Service) due(last *time.Time, now time.Time) bool {
	if last != nil && now.Sub(*last) < Every {
		return false
	}
	return s.d.Night.Zone == nil || s.d.Night.Contains(now)
}

// tick queues the run of every source that is due.
func (s *Service) tick(ctx context.Context, _ json.RawMessage) error {
	rows, err := store.New(s.d.Pool).PhotoImportSources(ctx)
	if err != nil {
		return err
	}
	now := s.d.Now()
	for _, r := range rows {
		if !s.due(r.LastStarted, now) {
			continue
		}
		if _, err := s.d.Jobs.EnqueueAt(ctx, kindRun, strconv.FormatInt(r.UserID, 10), runJob{User: r.UserID}, now, jobs.PriorityBulk); err != nil {
			return err
		}
	}
	return nil
}

// runJob is a run's payload.
type runJob struct {
	User int64 `json:"user"`
}

// run imports one source; how it went is kept on its row.
func (s *Service) run(ctx context.Context, raw json.RawMessage) error {
	var j runJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	q := store.New(s.d.Pool)
	row, err := q.PhotoImportSource(ctx, store.PhotoImportSourceParams{UserID: j.User, Importer: importer})
	if db.NotFound(err) {
		return nil // turned off meanwhile
	}
	if err != nil {
		return err
	}
	if err := q.StartPhotoImportSource(ctx, store.StartPhotoImportSourceParams{UserID: j.User, Importer: importer}); err != nil {
		return err
	}
	rep, runErr := s.importOne(ctx, row)
	msg := ""
	if runErr != nil {
		msg = runErr.Error()
	}
	var report []byte
	if rep != nil {
		report, _ = json.Marshal(rep)
	}
	// Recorded even when the run was stopped (a deploy), on a context of
	// its own.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := q.FinishPhotoImportSource(fctx, store.FinishPhotoImportSourceParams{UserID: j.User, Importer: importer, LastError: msg,
		LastReport: report}); err != nil {
		return err
	}
	if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
		return nil // the next night resumes it
	}
	if runErr != nil {
		s.d.Log.WarnContext(ctx, "photo import: the nightly run stopped", "user", j.User, "err", runErr)
	}
	return nil
}

// importOne opens the key and runs the import.
func (s *Service) importOne(ctx context.Context, row store.PhotoImportSourceRow) (*photoimport.Report, error) {
	key, err := s.d.Box.Open(row.KeySealed, sealContext(row.UserID, row.Url))
	if err != nil {
		return nil, fmt.Errorf("the key does not open: %w", err)
	}
	c, err := immich.NewClient(row.Url, string(key), nil)
	if err != nil {
		return nil, err
	}
	src, _, err := immich.Open(ctx, c, immich.Needs{Albums: row.Albums, People: row.People})
	if err != nil {
		return nil, err
	}
	return s.d.Importer.Run(ctx, src, photoimport.Account{ID: row.UserID, Username: row.Username},
		photoimport.Options{Copy: true, Albums: row.Albums, People: row.People})
}

// SealedColumns is the photo source's key sealed with the master key,
// bound to its account and address (internal/reseal).
var SealedColumns = []secretbox.Column{{
	Table: "photo_import_sources", Column: "key_sealed", Fields: []string{"user_id", "url"},
	Context: func(f []string) (string, error) {
		user, err := strconv.ParseInt(f[0], 10, 64)
		return sealContext(user, f[1]), err
	},
}}
