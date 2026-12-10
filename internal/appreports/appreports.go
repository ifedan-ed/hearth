// Package appreports keeps the problem reports the native apps send: a
// person's own words and what the app adds (error kinds and codes, never
// file names), with the app's platform, version, build and device kind.
// The apps post them to the API instead of handing a text file to the
// share sheet, so a report reaches the admins without the person having
// to mail it. Admins read and delete them (Administration, Problem
// reports); a recurring job deletes any older than Keep.
package appreports

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// Keep is how long a report is kept: long enough to look at a release's
// reports, short enough that nobody's words pile up.
const Keep = 30 * 24 * time.Hour

// MaxBody is the most a report's request may carry, all fields together.
// The apps' reports are a few lines of text and codes; anything near
// this is not one.
const MaxBody = 64 << 10

// listLimit is how many reports the admins' list shows: thirty days of
// any real use fit, and a flood never makes the page heavy.
const listLimit = 500

// The platforms a native app reports from.
const (
	PlatformIOS     = "ios"
	PlatformAndroid = "android"
	PlatformMacOS   = "macos"
)

// kindPurge is the daily job that deletes reports older than Keep.
const kindPurge = "appreports.purge"

// Report is what an app sends.
type Report struct {
	Platform string
	Version  string
	Build    int
	Device   string
	Text     string
}

// Item is one report as the admins see it, with who sent it.
type Item struct {
	ID          int64
	Report      Report
	At          time.Time
	UserID      int64
	Username    string
	DisplayName string
}

// Service stores, lists and purges reports.
type Service struct {
	q *store.Queries
}

// New is the service on Hearth's database.
func New(pool *pgxpool.Pool) *Service {
	return &Service{q: store.New(pool)}
}

// RegisterJobs adds the daily purge.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	r.Register(jobs.Kind{Name: kindPurge, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := s.Purge(ctx)
		return err
	}})
}

// Add stores a report from userID and returns its id. The text is kept
// as sent (its line breaks and spacing are the report's layout); the
// short fields are trimmed.
func (s *Service) Add(ctx context.Context, userID int64, r Report) (int64, error) {
	r.Version, r.Device = strings.TrimSpace(r.Version), strings.TrimSpace(r.Device)
	if err := r.check(); err != nil {
		return 0, err
	}
	return s.q.AddAppReport(ctx, store.AddAppReportParams{
		UserID: userID, Platform: r.Platform, Version: r.Version, Build: int32(r.Build), Device: r.Device, Text: r.Text,
	})
}

// check refuses what the table would refuse, with a message the app can
// show. The API's schema refuses most of it first; a version or device
// of spaces alone is empty only once trimmed.
func (r Report) check() error {
	switch {
	case r.Platform != PlatformIOS && r.Platform != PlatformAndroid && r.Platform != PlatformMacOS:
		return fault.Invalid("report_platform", "The platform must be ios, android or macos")
	case r.Version == "" || len(r.Version) > 64:
		return fault.Invalid("report_version", "The version must be 1 to 64 characters")
	case r.Build < 0 || r.Build > 1<<31-1:
		return fault.Invalid("report_build", "The build must be a whole number from 0")
	case r.Device == "" || len(r.Device) > 64:
		return fault.Invalid("report_device", "The device must be 1 to 64 characters")
	case strings.TrimSpace(r.Text) == "":
		return fault.Invalid("report_text", "The report is empty")
	}
	return nil
}

// List is the newest reports first.
func (s *Service) List(ctx context.Context) ([]Item, error) {
	rows, err := s.q.AppReports(ctx, listLimit)
	if err != nil {
		return nil, err
	}
	out := make([]Item, len(rows))
	for i, r := range rows {
		out[i] = Item{
			ID:     r.ID,
			Report: Report{Platform: r.Platform, Version: r.Version, Build: int(r.Build), Device: r.Device, Text: r.Text},
			At:     r.CreatedAt, UserID: r.UserID, Username: r.Username, DisplayName: r.DisplayName,
		}
	}
	return out, nil
}

// errNotFound answers the deletion of a report that is not there (a
// second admin was quicker, or the purge was).
var errNotFound = fault.New(404, "not_found", "That report is gone")

// Delete removes one report.
func (s *Service) Delete(ctx context.Context, id int64) error {
	n, err := s.q.DeleteAppReport(ctx, id)
	if err == nil && n == 0 {
		return errNotFound
	}
	return err
}

// Purge deletes the reports older than Keep and says how many went.
func (s *Service) Purge(ctx context.Context) (int64, error) {
	return s.q.PurgeAppReports(ctx, time.Now().Add(-Keep))
}
