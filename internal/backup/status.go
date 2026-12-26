package backup

import (
	"context"
	"encoding/json"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/storage/external"
)

// Overview is everything the Backups page shows.
type Overview struct {
	// Enabled: this deploy has restic (BACKUP_RESTIC).
	Enabled  bool            `json:"enabled"`
	Settings Plan            `json:"settings"`
	Kinds    []external.Kind `json:"kinds"`
	// What a backup holds, part by part, and what it leaves out.
	Parts []PartSummary `json:"parts"`
	Notes []Omission    `json:"notes"`
	// LocalRoots are the folders a "Folder on this server" target may be
	// in.
	LocalRoots []string   `json:"localRoots"`
	Zone       string     `json:"zone"`
	NextRun    *time.Time `json:"nextRun,omitempty"`
	NextTest   *time.Time `json:"nextTest,omitempty"`
	// Mail is Hearth Mail's own backup; nil without a Hearth Mail.
	Mail *MailOverview `json:"mail,omitempty"`
	// History: the newest runs, tests and restores, running ones first.
	History []HistoryRow `json:"history"`
}

// PartSummary is one part as the page lists it.
type PartSummary struct {
	Name   string   `json:"name"`
	Title  string   `json:"title"`
	Covers []string `json:"covers"`
}

// HistoryRow is one backup_runs row.
type HistoryRow struct {
	ID       int64           `json:"id"`
	Kind     string          `json:"kind"`
	State    string          `json:"state"`
	Run      string          `json:"run"`
	Started  time.Time       `json:"started"`
	Finished *time.Time      `json:"finished,omitempty"`
	Error    string          `json:"error,omitempty"`
	Report   json.RawMessage `json:"report"`
}

// Status gives the page's view.
func (s *Service) Status(ctx context.Context) (Overview, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return Overview{}, err
	}
	st := Overview{Enabled: s.Enabled(), Settings: set, Kinds: s.kinds(set.Kind), Notes: s.notes, LocalRoots: s.d.Config.LocalRoots,
		Zone: s.d.Zone.String()}
	if st.Notes == nil {
		st.Notes = []Omission{}
	}
	if st.LocalRoots == nil {
		st.LocalRoots = []string{}
	}
	for _, p := range s.parts {
		covers := p.Covers
		if covers == nil {
			covers = []string{}
		}
		st.Parts = append(st.Parts, PartSummary{Name: p.Name, Title: p.Title, Covers: covers})
	}
	if t := s.NextRun(set); !t.IsZero() {
		st.NextRun = &t
	}
	if t := s.NextTest(set); !t.IsZero() {
		st.NextTest = &t
	}
	if st.Mail, err = s.mailStatus(ctx, set); err != nil {
		return st, err
	}
	rows, err := store.New(s.d.Pool).BackupRuns(ctx, store.BackupRunsParams{Kinds: []string{"backup", "mail", "test", "restore"}, Lim: 30})
	if err != nil {
		return st, err
	}
	st.History = make([]HistoryRow, len(rows))
	for i, r := range rows {
		st.History[i] = historyRow(r)
	}
	return st, nil
}

func historyRow(r store.BackupRun) HistoryRow {
	return HistoryRow{ID: r.ID, Kind: r.Kind, State: r.State, Run: r.RunRef, Started: r.StartedAt, Finished: r.FinishedAt,
		Error: r.Error, Report: r.Report}
}

// kinds are the targets this deploy offers: a folder on the server only
// where BACKUP_LOCAL_ROOTS names some (or the one already chosen).
func (s *Service) kinds(current string) []external.Kind {
	var out []external.Kind
	for _, k := range TargetKinds() {
		if k.Name == "local" && len(s.d.Config.LocalRoots) == 0 && current != "local" {
			continue
		}
		out = append(out, k)
	}
	return out
}
