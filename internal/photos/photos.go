// Package photos is Hearth's Photos (docs/photos.md): an index and a
// timeline over pictures and videos that are ordinary files in a person's
// storage. Nothing is copied: delete Photos' tables and every picture is
// still in its folder; the index is rebuilt from the files.
//
// The shape:
//
//   - Sources (sources.go): the folders a person's timeline shows, their
//     Photos folder always and any other they add (a team folder, a share,
//     an external storage). A source is followed in storage terms
//     (storage key and path), so a change in a shared folder reaches
//     everyone who shows it, and a file is read once whoever sees it.
//   - The index (index.go): Files tells every watcher of every change;
//     Photos queues a sync of what changed, which puts each media file in
//     the timeline of each person whose source holds it (photo_items) and
//     out of everyone else's, and queues the stages of files it has not
//     read.
//   - The stages (stages.go, tiers.go): meta (dates, size, camera,
//     place, hashes, Live Photo and RAW pairs), thumb (the grid picture
//     and its ThumbHash), preview (the viewer's picture), each a job in a
//     lane on internal/jobs, with its state in photo_stages. The backlog
//     waits while the server is busy and runs fastest at night; what a
//     person is looking at is made at once.
//   - The timeline (timeline.go): the spine (every photo's day and shape,
//     packed) and windows of 500, cached by the library's version.
//   - Actions (actions.go): favourite (Files' favourite), archive, hide,
//     delete (Files' trash, pairs together), restore.
//
// Who sees what is decided here once (Visible) and checked against Files'
// own permissions, so a person never sees another's photo by its id and a
// share taken away takes its photos with it.
package photos

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
)

// Config is Photos' deploy settings (config.Photos).
type Config struct {
	// RateDay and RateNight cap the backlog's jobs a minute in each lane
	// (jobs.DayNight), Night inside NightHours.
	RateDay, RateNight int
	NightHours         jobs.Hours
}

// Deps is what the service is built on.
type Deps struct {
	Pool   *pgxpool.Pool
	Files  *files.Service
	Jobs   *jobs.Runner
	Hub    *events.Hub
	Log    *slog.Logger
	Config Config
	// Previewer makes the tiers (internal/preview through internal/app's
	// adapter, bounded there); nil: no pictures, placeholders only.
	Previewer files.Previewer
}

// Service is Photos.
type Service struct {
	pool  *pgxpool.Pool
	files *files.Service
	jobs  *jobs.Runner
	hub   *events.Hub
	log   *slog.Logger
	cfg   Config
	prev  files.Previewer

	spines spineCache
	mu     sync.Mutex
	// scanQueued: sources whose first scan this process queued (Open).
	scanQueued map[int64]bool
	// retried: when each offline source was last asked again (cover).
	retried map[int64]time.Time
	// placing bounds the pictures placed beside their write at once
	// (header.go); more go to the sync job.
	placing chan struct{}
}

// New makes the service.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, files: d.Files, jobs: d.Jobs, hub: d.Hub, log: d.Log, cfg: d.Config, prev: d.Previewer,
		spines: newSpineCache(32), scanQueued: map[int64]bool{}, retried: map[int64]time.Time{}, placing: make(chan struct{}, 4)}
}

// The lanes Photos' work runs in (docs/photos.md 7.1): reading files
// (metadata and hashes) and making pictures. Two each: enough to keep up
// with uploads, never more than two decoders on the machine.
const (
	laneMeta    = "photos-meta"
	laneImaging = "photos-imaging"
)

// Job kinds.
const (
	kindSync    = "photos.sync"    // a changed file or folder
	kindScan    = "photos.scan"    // walk one source
	kindCatchup = "photos.catchup" // hourly: files changed outside Hearth's writes
	kindMeta    = "photos.meta"    // stage meta
	kindThumb   = "photos.thumb"   // stage thumb
	kindPreview = "photos.preview" // stage preview
)

// Register adds Photos' lanes and kinds to the runner and its watcher to
// Files. Call once at start-up, before the runner runs.
func (s *Service) Register() {
	rate := jobs.DayNight{Day: s.cfg.RateDay, Night: s.cfg.RateNight, Window: s.cfg.NightHours}
	s.jobs.AddLane(jobs.Lane{Name: laneMeta, Width: 2, Rate: rate.At})
	s.jobs.AddLane(jobs.Lane{Name: laneImaging, Width: 2, Rate: rate.At})
	s.jobs.Register(jobs.Kind{Name: kindSync, Lane: laneMeta, Forget: true, Handler: s.runSync})
	s.jobs.Register(jobs.Kind{Name: kindScan, Lane: laneMeta, Forget: true, Timeout: time.Hour, Handler: s.runScan})
	s.jobs.Register(jobs.Kind{Name: kindCatchup, Lane: laneMeta, Every: time.Hour, Handler: s.runCatchup})
	s.jobs.Register(jobs.Kind{Name: kindMeta, Lane: laneMeta, Forget: true, MaxAttempts: 3, Handler: s.stage(s.runMeta, "meta"), OnFail: s.stageFailed("meta")})
	s.jobs.Register(jobs.Kind{Name: kindThumb, Lane: laneImaging, Forget: true, MaxAttempts: 3, Handler: s.stage(s.runThumb, "thumb"), OnFail: s.stageFailed("thumb")})
	s.jobs.Register(jobs.Kind{Name: kindPreview, Lane: laneImaging, Forget: true, MaxAttempts: 3, Handler: s.stage(s.runPreview, "preview"), OnFail: s.stageFailed("preview")})
	s.files.AddWatcher(watcher{s})
}

// stageJob is a stage job's payload.
type stageJob struct {
	File     int64 `json:"file"`
	Priority int   `json:"priority"`
}

// stage wraps a stage's handler: a failure for good is written to the
// stage row (with the error, for Settings and Admin), so one bad file
// never blocks the others and "what is left" stays a query.
func (s *Service) stage(fn func(context.Context, stageJob) error, name string) jobs.Handler {
	return func(ctx context.Context, raw json.RawMessage) error {
		var j stageJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return jobs.Permanent(err)
		}
		err := fn(ctx, j)
		var skip skipped
		switch {
		case err == nil:
			return nil
		case errors.As(err, &skip):
			s.finishStage(ctx, j.File, name, "skipped", "", skip.why)
			return nil
		case errors.Is(err, files.ErrNotFound):
			return nil // the file went meanwhile: its rows went with it
		}
		return err
	}
}

// stageFailed records a stage that failed for good (its attempts used up
// or a permanent error) on the stage row, where Photos settings and
// Admin see it.
func (s *Service) stageFailed(name string) func(context.Context, json.RawMessage, error) {
	return func(ctx context.Context, raw json.RawMessage, err error) {
		var j stageJob
		if json.Unmarshal(raw, &j) == nil {
			s.finishStage(ctx, j.File, name, "failed", "", err.Error())
		}
	}
}

// skipped is a stage that cannot apply to a file, with the reason
// (a format with no decoder here): recorded, never retried.
type skipped struct{ why string }

func (s skipped) Error() string { return s.why }

func (s *Service) finishStage(ctx context.Context, id int64, stage, state, tool, msg string) {
	if len(msg) > 500 {
		msg = strings.ToValidUTF8(msg[:500], "") // not half a letter
	}
	if err := store.New(s.pool).FinishPhotoStage(ctx, store.FinishPhotoStageParams{FileID: id, Stage: stage, State: state, Tool: tool, Error: msg}); err != nil {
		s.log.WarnContext(ctx, "photos: stage not recorded", "file", id, "stage", stage, "err", err)
	}
}

// ErrNotFound is a photo the person does not have (or that is gone):
// the same answer either way, so ids reveal nothing.
var ErrNotFound = fault.New(404, "not_found", "Not found")

// user is a person as Files needs them, read from the database (for jobs,
// which run for nobody in particular).
func (s *Service) user(ctx context.Context, id int64) (files.User, error) {
	var name, kind string
	if err := s.pool.QueryRow(ctx, "SELECT username, kind FROM users WHERE id = $1", id).Scan(&name, &kind); err != nil {
		return files.User{}, err
	}
	return files.User{ID: id, Username: name, Guest: kind == "guest"}, nil
}

// publish tells a person's open tabs that their library changed (the
// timeline fetches its spine again).
func (s *Service) publish(ctx context.Context, users []int64) {
	if s.hub == nil || len(users) == 0 {
		return
	}
	if err := s.hub.Publish(ctx, users, nil, events.Photos, map[string]bool{"changed": true}); err != nil {
		s.log.WarnContext(ctx, "photos: event not sent", "err", err)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
