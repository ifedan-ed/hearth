// Package backup is the server's own backup (Administration, Backups): every
// night, encrypted and deduplicated snapshots with restic of everything a
// Hearth needs to come back whole, kept by a retention policy, tested
// every week by restoring into a throwaway copy, and restorable whole, for
// one person or for one folder.
//
// What is in a backup is declared, not listed here: each module adds the
// Parts it keeps outside the others (internal/app wires them), so a new
// module's state is in the next night's backup by itself. The database is
// one part (every table, internal/backup/dbcopy, so a new table needs
// nothing), the file store another (one folder, with the module-declared
// leftovers such as thumbnails excluded), Valkey and Passwords'
// Vaultwarden their own.
//
// The mail is Hearth Mail's, in its own database. With that database's
// address set it is a backup of its own (mail.go): into the same
// repositories, with its own switch, time, runs and history, so either goes
// on when the other fails or is off.
//
// The master key is never in the backup itself: without it the database's
// sealed secrets and every file encrypted at rest stay closed, so a stolen
// backup alone opens nothing. Its copy, when an admin gives an age public
// key, is encrypted to that key and kept in a second repository beside the
// first, with its own password (run.go, keyItems).
//
// One backup is a "run": a snapshot per part, all tagged with the run's
// id, and last a manifest (manifest.go) that says what the run holds. A
// run without a manifest did not finish and is never restored from.
//
// It goes to every place the admins chose (place.go), one after the other.
// Each has repositories of its own, whole without the others; what is
// dumped is dumped once for all of them (run.go, hold).
//
// Runs, tests and restores are jobs in one lane of width one ("backup"):
// never two at once across instances, stopped by a deploy and run again.
package backup

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/atrest"
	"hearth/internal/config"
	"hearth/internal/files"
	"hearth/internal/jobs"
	hmail "hearth/internal/mail"
	"hearth/internal/notifications"
	"hearth/internal/pim"
	"hearth/internal/secretbox"
)

// Part is one thing a backup holds, declared by the module it belongs to.
// It is either a stream (Dump and Load) or a folder on disk (Dir).
type Part struct {
	// Name is the part's stable id: its snapshots' tag ("part=<name>") and
	// the name of its stream ("/<name>").
	Name string
	// Title names it for people; Covers says what it holds ("Sign-in
	// sessions"), for the Backups page.
	Title  string
	Covers []string
	// Dump writes the part to w; what it returns is kept in the manifest
	// as the part's summary (JSON).
	Dump func(ctx context.Context, w io.Writer) (any, error)
	// Load puts a stream Dump wrote back into a restored server.
	Load func(ctx context.Context, r io.Reader, to Destination) (any, error)
	// Ready refuses a destination Load could not write to, before any part
	// is loaded; nil: nothing to look at.
	Ready func(to Destination) error
	// Verify reads a stream Dump wrote without putting it anywhere: the
	// weekly test's check of a part it does not restore whole. Nil: the
	// test restores it (Load into a throwaway destination) or, for a
	// folder, samples it.
	Verify func(ctx context.Context, r io.Reader, scratch string) (any, error)
	// Dir is a folder part's folder; Exclude are folders at its top left
	// out ("previews"), ExcludeNames names left out at any depth (restic
	// patterns such as ".hearth-tmp-*").
	Dir          string
	Exclude      []string
	ExcludeNames []string
}

// Stream says whether the part is a stream (else a folder).
func (p Part) Stream() bool { return p.Dump != nil }

// Destination is where a whole-server restore puts each part: the new
// server's services and folders.
type Destination struct {
	// Pool is the new, empty database.
	Pool *pgxpool.Pool
	// Valkey restores the sign-in sessions; nil leaves them out (people
	// sign in again).
	Valkey valkey.Client
	// Dirs maps a part's name to the folder its files go into: the file
	// store's folder, Vaultwarden's.
	Dirs map[string]string
}

// Omission is a line the Backups page shows about what is not backed up here
// and why ("Qdrant: rebuilt from the files and mail").
type Omission struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// Deps is what the service is built on.
type Deps struct {
	Pool    *pgxpool.Pool
	Box     *secretbox.Box
	Keyring *atrest.Keyring
	Files   *files.Service
	Jobs    *jobs.Runner
	Notes   *notifications.Service
	// PIM receives restored calendars and contacts; nil: such a restore
	// is refused.
	PIM *pim.Service
	// MailPool reads Hearth Mail's database (BACKUP_MAIL_DATABASE_URL_FILE);
	// nil: the mail is not backed up here (mail.go). MailHere: a Hearth
	// Mail is joined to this Hearth, so the page has something to say.
	MailPool *pgxpool.Pool
	MailHere bool
	Log      *slog.Logger
	Config   config.Backup
	// MasterKey is the key itself (for its encrypted copy).
	MasterKey []byte
	// DatabaseURL is the server's own, for the restore test's throwaway
	// database beside it.
	DatabaseURL string
	// Zone is the zone of the schedule's times (JOBS_TIME_ZONE).
	Zone *time.Location
	// Release names this build in each manifest.
	Release string
	// Admins lists the admins to tell of a failure.
	Admins func(ctx context.Context) ([]int64, error)
	// Mailer sends a failure to the admins by email as well
	// (internal/mail; nil or not Enabled: no mail, the notification only).
	// An admin who is away from Hearth still learns that the night's
	// backup failed: a notification waits until they open it.
	Mailer Mailer
	// AdminEmails lists the active admins' addresses for that mail.
	AdminEmails func(ctx context.Context) ([]string, error)
	// Origin is Hearth's public address, for the mail's link.
	Origin string
	// Now is the clock (tests set it).
	Now func() time.Time
}

// Mailer sends one message (internal/mail.Mailer; a nil *Mailer is off).
type Mailer interface {
	Send(ctx context.Context, msg hmail.Message) error
	Enabled() bool
}

// Service is the server's backup.
type Service struct {
	d     Deps
	parts []Part
	notes []Omission
}

// New makes the service. Parts are added with Add before Register.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Zone == nil {
		d.Zone = time.UTC
	}
	return &Service{d: d}
}

// Add declares a part. Parts are backed up in the order added: the
// database first, so files written while the store is read are at worst
// files the database does not know yet (found by the next scan), never
// rows for files the backup lacks.
func (s *Service) Add(p Part) { s.parts = append(s.parts, p) }

// AddOmission declares something not in the backup, with the reason.
func (s *Service) AddOmission(n Omission) { s.notes = append(s.notes, n) }

// Parts are the declared parts, in order.
func (s *Service) Parts() []Part { return s.parts }

// Enabled says whether this deploy can make backups (restic is there).
func (s *Service) Enabled() bool { return s.d.Config.Restic != "" }

// Job kinds and their lane.
const (
	lane        = "backup"
	kindTick    = "backup.tick"
	kindRun     = "backup.run"
	kindTest    = "backup.test"
	kindRestore = "backup.restore"
	kindMail    = "backup.mail"
	// runTimeout bounds one run: a first upload of a large store takes
	// hours; later nights upload only what changed.
	runTimeout = 12 * time.Hour
)

// Register adds the lane and the job kinds. Call once before the runner
// runs.
func (s *Service) Register() {
	s.d.Jobs.AddLane(jobs.Lane{Name: lane, Width: 1})
	// The tick is the clock: every few minutes it queues what is due (the
	// nightly run, the weekly test), so a changed schedule needs no
	// rescheduling and a server that was down catches up.
	s.d.Jobs.Register(jobs.Kind{Name: kindTick, Every: 5 * time.Minute, Handler: s.tick})
	s.d.Jobs.Register(jobs.Kind{Name: kindRun, Lane: lane, Timeout: runTimeout, MaxAttempts: 2, Handler: s.backupJob(kindRun, s.Run)})
	s.d.Jobs.Register(jobs.Kind{Name: kindMail, Lane: lane, Timeout: runTimeout, MaxAttempts: 2, Handler: s.backupJob(kindMail, s.RunMail)})
	s.d.Jobs.Register(jobs.Kind{Name: kindTest, Lane: lane, Timeout: runTimeout, MaxAttempts: 1, Handler: s.testJob})
	s.d.Jobs.Register(jobs.Kind{Name: kindRestore, Lane: lane, Timeout: runTimeout, MaxAttempts: 1, Handler: s.restoreJob})
}
