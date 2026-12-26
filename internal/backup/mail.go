package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/backup/restic"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// The mail's backup. Everything Hearth Mail holds (messages, folders,
// accounts, settings, certificates, the queue) is in its PostgreSQL, which
// this reads as a role that may only read, in one snapshot while mail goes
// on arriving (dbcopy.DumpData). It is a backup beside Hearth's own: in the
// same repository, kept by the same numbers of days and weeks, but with
// runs of its own, so a mail server that is down fails no backup of
// Hearth's, and the mail can be backed up here while Hearth's own backup
// is off.
//
// Its snapshots carry other tags than Hearth's own, so neither's retention
// counts or forgets the other's, and an older release, which knows nothing
// of them, passes them by.
const (
	mailTag      = "hearth-mail"
	partMail     = "mail"
	mailManifest = "mail-manifest"
)

// ErrNoMail: the mail database's address is not set.
var ErrNoMail = fault.Conflict("no_mail_database", "The mail database is not set up for backups (BACKUP_MAIL_DATABASE_URL_FILE)")

// MailPlan is the admins' choices for the mail's backup.
type MailPlan struct {
	On bool `json:"on"`
	// Apart: at its own Hour and Minute instead of with Hearth's backup.
	Apart  bool `json:"apart"`
	Hour   int  `json:"hour" minimum:"0" maximum:"23"`
	Minute int  `json:"minute" minimum:"0" maximum:"59"`
}

// MailOverview is the mail's backup as the page shows it.
type MailOverview struct {
	// Ready: the mail database's address is set.
	Ready bool       `json:"ready"`
	Plan  MailPlan   `json:"plan"`
	Next  *time.Time `json:"next,omitempty"`
	// Last is the newest run, running or ended.
	Last *HistoryRow `json:"last,omitempty"`
}

// MailTest is what the weekly test found of the mail.
type MailTest struct {
	Run    string `json:"run"`
	Tables int    `json:"tables"`
	Rows   int64  `json:"rows"`
}

func toMailPlan(r store.BackupSetting) MailPlan {
	return MailPlan{On: r.MailOn, Apart: r.MailApart, Hour: int(r.MailHour), Minute: int(r.MailMinute)}
}

// mailTime is the latest moment the mail was to be backed up; false when it
// is not backed up by the clock.
func (s *Service) mailTime(set Plan, m MailPlan) (time.Time, bool) {
	if s.d.MailPool == nil || !s.Enabled() || set.Kind == "" || !m.On {
		return time.Time{}, false
	}
	if m.Apart {
		return lastDaily(s.d.Now(), m.Hour, m.Minute, s.d.Zone), true
	}
	return lastDaily(s.d.Now(), set.Hour, set.Minute, s.d.Zone), set.Schedule
}

func (s *Service) mailStatus(ctx context.Context, set Plan) (*MailOverview, error) {
	if !s.d.MailHere && s.d.MailPool == nil {
		return nil, nil
	}
	q := store.New(s.d.Pool)
	row, err := q.BackupSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := &MailOverview{Ready: s.d.MailPool != nil, Plan: toMailPlan(row)}
	if at, ok := s.mailTime(set, out.Plan); ok {
		at = at.AddDate(0, 0, 1)
		out.Next = &at
	}
	last, err := q.BackupRuns(ctx, store.BackupRunsParams{Kinds: []string{"mail"}, Lim: 1})
	if err != nil {
		return nil, err
	}
	if len(last) > 0 {
		h := historyRow(last[0])
		out.Last = &h
	}
	return out, nil
}

// SetMail stores the choices for the mail's backup.
func (s *Service) SetMail(ctx context.Context, in MailPlan) error {
	q := store.New(s.d.Pool)
	if err := q.EnsureBackupSettings(ctx); err != nil {
		return err
	}
	return q.SetMailBackup(ctx, store.SetMailBackupParams{MailOn: in.On, MailApart: in.Apart, MailHour: int16(in.Hour), MailMinute: int16(in.Minute)})
}

// BackUpMailNow queues a backup of the mail at once.
func (s *Service) BackUpMailNow(ctx context.Context, by int64) error {
	if !s.Enabled() {
		return ErrOff
	}
	if s.d.MailPool == nil {
		return ErrNoMail
	}
	_, err := s.d.Jobs.EnqueueAt(ctx, kindMail, "now", map[string]any{"by": by}, s.d.Now(), jobs.PriorityInteractive)
	return err
}

func (s *Service) mailJob(ctx context.Context, raw json.RawMessage) error {
	var p struct {
		By *int64 `json:"by"`
	}
	_ = json.Unmarshal(raw, &p)
	_, err := s.RunMail(ctx, p.By)
	if errors.Is(err, ErrNoTarget) || errors.Is(err, ErrOff) || errors.Is(err, ErrNoMail) {
		return jobs.Permanent(err)
	}
	return err
}

// RunMail backs up the mail now. by is the admin who asked (nil: the
// schedule).
func (s *Service) RunMail(ctx context.Context, by *int64) (RunReport, error) {
	started := s.d.Now()
	rep := RunReport{Run: newRunID(started)}
	row, err := store.New(s.d.Pool).StartBackupRun(ctx, store.StartBackupRunParams{Kind: "mail", ByUser: by, RunRef: rep.Run})
	if err != nil {
		return rep, err
	}
	runErr := s.runMail(ctx, started, &rep)
	rep.Seconds = s.d.Now().Sub(started).Seconds()
	runErr = stopped(ctx, runErr)
	s.finish(ctx, row.ID, rep.Run, rep, runErr)
	if runErr != nil && !errors.Is(runErr, errStopped) {
		s.tellFailure(ctx, "mail", "The backup of the mail failed: "+short(runErr))
	}
	return rep, runErr
}

func (s *Service) runMail(ctx context.Context, started time.Time, rep *RunReport) error {
	if s.d.MailPool == nil {
		return ErrNoMail
	}
	l, data, keys, err := s.repos(ctx)
	if err != nil {
		return err
	}
	defer data.close()
	defer keys.close()
	if err := prepare(ctx, data.repo, keys.repo); err != nil {
		return err
	}
	tags := func(part string) []string { return []string{mailTag, "run=" + rep.Run, "part=" + part} }
	part := Part{Name: partMail, Title: "Mail",
		Dump: func(ctx context.Context, w io.Writer) (any, error) { return dbcopy.DumpData(ctx, s.d.MailPool, w) }}
	rec, err := s.backupPart(ctx, data.repo, part, tags(partMail))
	if err != nil {
		return err
	}
	m := Manifest{Format: ManifestFormat, Run: rep.Run, Started: started.UTC(), Release: s.d.Release, Parts: []RunPart{rec},
		Database: s.dbSummary(rec.Summary)}
	m.Parts[0].Summary, rec.Summary = nil, nil
	rep.Parts = []RunPart{rec}
	m.Finished = s.d.Now().UTC()
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// Last, as with Hearth's own: a run without one did not finish.
	if _, err := data.repo.Backup(ctx, tags(mailManifest), manifestFile, bytes.NewReader(body), nil, nil); err != nil {
		return fmt.Errorf("the manifest: %w", err)
	}
	return s.applyRetention(ctx, l, data.repo, keys.repo, mailTag, rep)
}

// testMail reads the mail's newest backup through for the weekly test.
func (s *Service) testMail(ctx context.Context, repo restic.Repo, m Manifest, rep *TestReport) {
	problem := func(what string) { rep.Problems = append(rep.Problems, "Mail: "+what) }
	rec, ok := m.Part(partMail)
	if !ok || m.Database == nil {
		problem("the run holds none")
		return
	}
	v, err := s.streamPart(ctx, repo, rec, func(r io.Reader) (any, error) { return dbcopy.Verify(r) })
	if err != nil {
		problem(err.Error())
		return
	}
	sum := v.(dbcopy.Summary)
	if diff := dbcopy.CompareRows(m.Database.Rows(), sum.Rows()); len(diff) > 0 {
		problem(strings.Join(diff, "; "))
		return
	}
	rep.Mail = &MailTest{Run: m.Run, Tables: len(sum.Tables)}
	for _, t := range sum.Tables {
		rep.Mail.Rows += t.Rows
	}
}

// MailReport is what a restore of the mail put back.
type MailReport struct {
	Run    string    `json:"run"`
	Taken  time.Time `json:"taken"`
	Tables int       `json:"tables"`
	Rows   int64     `json:"rows"`
}

// RestoreMail puts a run of the mail's backup into to, Hearth Mail's
// database: one its server has started on once, so its tables are there,
// and that holds no mail, with the server stopped. k says where the backup
// is; nil: this server's own settings. The server reads the restored
// database as its own at its next start.
func (s *Service) RestoreMail(ctx context.Context, k *RestoreKit, run string, to *pgxpool.Pool) (MailReport, error) {
	var data opened
	var err error
	if k != nil {
		data, err = s.openKit(*k, repoData)
	} else {
		var keys opened
		if _, data, keys, err = s.repos(ctx); err == nil {
			keys.close()
		}
	}
	if err != nil {
		return MailReport{}, err
	}
	defer data.close()
	m, err := findTagged(ctx, data.repo, "part="+mailManifest, run)
	if err != nil {
		return MailReport{}, err
	}
	rec, ok := m.Part(partMail)
	if !ok {
		return MailReport{}, fmt.Errorf("backup: run %s holds no mail", m.Run)
	}
	if err := readyForMail(ctx, to); err != nil {
		return MailReport{}, err
	}
	v, err := s.streamPart(ctx, data.repo, rec, func(r io.Reader) (any, error) { return dbcopy.LoadData(ctx, to, r) })
	if err != nil {
		return MailReport{}, err
	}
	rep := MailReport{Run: m.Run, Taken: m.Started}
	for _, t := range v.(dbcopy.Summary).Tables {
		rep.Tables++
		rep.Rows += t.Rows
	}
	return rep, nil
}

// readyForMail refuses a database a restore must not write over: one
// Hearth Mail has never started on, one with mail in it, and one in use.
func readyForMail(ctx context.Context, pool *pgxpool.Pool) error {
	var made, mail, used bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.s_email') IS NOT NULL`).Scan(&made); err != nil {
		return err
	}
	if !made {
		return errors.New("backup: Hearth Mail has not made its tables in this database yet: start the mail server once, stop it, and run this again")
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.s_email)`).Scan(&mail); err != nil {
		return err
	}
	if mail {
		return errors.New("backup: this database holds mail; a restore needs an empty one")
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
		AND usename = current_user AND backend_type = 'client backend' AND pid <> pg_backend_pid())`).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("backup: the mail server is running on this database: stop it first")
	}
	return nil
}
