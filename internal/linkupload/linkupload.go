// Package linkupload is Files' and Home's "From a link": a person pastes
// an address and Hearth downloads it into one of their folders in the
// background, and the person's upload folder (where Home's Upload and a
// link's file go unless another folder is picked for once).
//
// An upload is a row of link_uploads (migration 00117) and a job in the
// "links" lane, which runs in the jobs process (decisions.md, "Web and
// jobs apart"): the request that starts it only checks the address and
// the person's limit, records it and queues the job. The job fetches the
// link through internal/linkfetch (the open internet only, pinned
// addresses, the size limit and timeouts), and writes the file as the
// person through files.Service, so the quota, the virus scan, versions,
// the activity feed and the content index treat it as any upload. Once a
// second it writes its progress into the row, which is also how a Cancel
// made in the web process reaches it, and tells the person's tabs
// (events "files.link"). A notification says when it is done or failed.
// Starting and the end are in the audit log (the host only: an address
// may carry a token).
package linkupload

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"path"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/linkfetch"
	"hearth/internal/notifications"
)

const (
	// Kind is the job of one upload, Lane its lane: four downloads at
	// once across instances.
	Kind      = "files.link"
	Lane      = "links"
	LaneWidth = 4
	// SweepKind deletes finished uploads' rows a week old.
	SweepKind = "files.link-sweep"
	// Event is what the person's tabs hear: an upload's state.
	Event = "files.link"
	// PerPerson is how many uploads one person may have unfinished.
	PerPerson = 3
	// Timeout bounds one download (a 5 GB file at 1 MB/s takes 85 minutes).
	Timeout = 3 * time.Hour
	// DefaultMaxBytes is the largest download until an admin sets
	// another (the column's default in migration 00117).
	DefaultMaxBytes = 5 << 30
	// tick is how often a running upload writes its progress.
	tick = time.Second
)

// Audit actions (the admin screen's "Files" group).
const (
	AuditStarted = "files.link_upload_started"
	AuditDone    = "files.link_upload_done"
	AuditFailed  = "files.link_upload_failed"
)

// Refusals.
var (
	ErrBusy      = fault.New(429, "link_busy", "Three links are downloading already; wait for one to finish")
	ErrEncrypted = fault.Conflict("link_encrypted", "End-to-end encrypted folders take files from your devices only")
	ErrGone      = fault.Invalid("link_folder_gone", "The folder is gone")
	ErrTooLong   = fault.Invalid("link_too_long", "The download took longer than "+strconv.Itoa(int(Timeout/time.Hour))+" hours")
)

// errCancelled is the cause a Cancel stops a running download with.
var errCancelled = errors.New("linkupload: cancelled")

// Queue is the job runner (*jobs.Runner).
type Queue interface {
	Enqueue(ctx context.Context, kind, key string, payload any, runAt time.Time) (int64, error)
	Cancel(ctx context.Context, kind, key string) (bool, error)
}

// Deps are what the service works with.
type Deps struct {
	Pool   *pgxpool.Pool
	Files  *files.Service
	Fetch  *linkfetch.Fetcher
	Jobs   Queue
	Hub    *events.Hub
	Notify *notifications.Service
	Log    *slog.Logger
}

// Service starts, runs and reports uploads from links.
type Service struct{ d Deps }

// New is the service.
func New(d Deps) *Service { return &Service{d: d} }

// Upload is an upload as the web app shows it.
type LinkUpload struct {
	ID   int64  `json:"id"`
	URL  string `json:"url"`
	Host string `json:"host"`
	// Name is the file's, once the answer gave it.
	Name     string `json:"name"`
	State    string `json:"state" enum:"queued,running,cancelling,cancelled,done,failed"`
	Received int64  `json:"received"`
	// Total is the size announced, -1 when the answer did not say.
	Total int64 `json:"total"`
	// FileID is the file made, once done.
	FileID int64     `json:"fileId,omitempty"`
	Error  string    `json:"error,omitempty"`
	At     time.Time `json:"at"`
}

func view(r store.LinkUpload) LinkUpload {
	u := LinkUpload{ID: r.ID, URL: r.Url, Host: hostOf(r.Url), Name: r.Name, State: r.State, Received: r.Received, Total: r.Total,
		Error: r.Error, At: r.CreatedAt}
	if r.FileID != nil {
		u.FileID = *r.FileID
	}
	return u
}

// linkTitle names an upload whose answer gave no name: the address's
// last part ("report.pdf"), or its host.
func linkTitle(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		if b := path.Base(u.Path); b != "/" && b != "." {
			return b
		}
		return u.Hostname()
	}
	return ""
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return ""
}

// Settings are the admins' limits.
type LinkSettings struct {
	// MaxBytes is the largest file downloaded from a link.
	MaxBytes int64 `json:"maxBytes" minimum:"1048576" maximum:"1099511627776"`
}

// Settings reads the admins' limits.
func (s *Service) Settings(ctx context.Context) (LinkSettings, error) {
	r, err := store.New(s.d.Pool).GetLinkUploadSettings(ctx)
	if db.NotFound(err) {
		// The row the migration writes, emptied (tests empty every table).
		return LinkSettings{MaxBytes: DefaultMaxBytes}, nil
	}
	return LinkSettings{MaxBytes: r.MaxBytes}, err
}

// SetSettings changes them, in the audit log.
func (s *Service) SetSettings(ctx context.Context, actor audit.Actor, v LinkSettings) error {
	return db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := q.SetLinkUploadSettings(ctx, v.MaxBytes); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, "admin.link_upload_limit_changed", audit.Target{}, map[string]any{"maxBytes": v.MaxBytes})
	})
}

// ---------------------------------------------------------------- folder --

// Folder is a person's upload folder: its entry (0 for the top of their
// files) and where it is now.
type UploadFolder struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
	// Gone: the folder chosen was deleted or is out of reach; nothing is
	// uploaded until another is chosen.
	Gone bool `json:"gone,omitempty"`
}

// UploadFolder is where u's uploads go.
func (s *Service) UploadFolder(ctx context.Context, u files.User) (UploadFolder, error) {
	id, err := store.New(s.d.Pool).GetUploadFolder(ctx, u.ID)
	if db.NotFound(err) {
		id, err = nil, nil
	}
	if err != nil {
		return UploadFolder{}, err
	}
	return s.FolderOf(ctx, u, id)
}

// FolderOf is the upload folder whose entry the setting holds (nil: none
// chosen, the top of u's files), where it is now. Home reads the setting's
// id in a statement of its own (HomeStarted) and answers through this, so
// its Upload shows the folder without a request of the page's.
func (s *Service) FolderOf(ctx context.Context, u files.User, id *int64) (UploadFolder, error) {
	if id == nil {
		return UploadFolder{Path: "/"}, nil
	}
	p, _, err := s.d.Files.PathOfID(ctx, u, *id)
	if errors.Is(err, files.ErrNotFound) {
		return UploadFolder{ID: *id, Gone: true}, nil
	}
	return UploadFolder{ID: *id, Path: p}, err
}

// SetUploadFolder makes dir u's upload folder ("/": the top of their
// files): a folder they may add files to, not end-to-end encrypted.
func (s *Service) SetUploadFolder(ctx context.Context, u files.User, dir string) (UploadFolder, error) {
	n, err := s.folder(ctx, u, dir)
	if err != nil {
		return UploadFolder{}, err
	}
	var id *int64
	if n.Path != "/" {
		id = &n.ID
	}
	if err := store.New(s.d.Pool).SetUploadFolder(ctx, store.SetUploadFolderParams{UserID: u.ID, FolderID: id}); err != nil {
		return UploadFolder{}, err
	}
	if id == nil {
		return UploadFolder{Path: "/"}, nil
	}
	return UploadFolder{ID: n.ID, Path: n.Path}, nil
}

// folder is dir, judged as a place for uploads.
func (s *Service) folder(ctx context.Context, u files.User, dir string) (files.Node, error) {
	n, err := s.d.Files.Stat(ctx, u, dir)
	if err != nil {
		return files.Node{}, err
	}
	if !n.IsDir {
		return files.Node{}, files.ErrNotDir
	}
	if n.Crypt != nil {
		return files.Node{}, ErrEncrypted
	}
	if _, err := s.d.Files.RoomIn(ctx, u, dir); err != nil {
		return files.Node{}, err
	}
	return n, nil
}

// ----------------------------------------------------------------- start --

// Start records an upload of raw into the folder dir and queues its job.
// The address is judged as typed (linkfetch.Check); the rest when the job
// runs.
func (s *Service) Start(ctx context.Context, u files.User, raw, dir string) (LinkUpload, error) {
	if u.Guest {
		return LinkUpload{}, fault.Forbidden
	}
	addr, err := s.d.Fetch.Check(raw)
	if err != nil {
		return LinkUpload{}, err
	}
	n, err := s.folder(ctx, u, dir)
	if err != nil {
		return LinkUpload{}, err
	}
	var folder *int64
	if n.Path != "/" {
		folder = &n.ID
	}
	var row store.LinkUpload
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if err := q.LockLinkUploadsOf(ctx, int32(u.ID)); err != nil {
			return err
		}
		busy, err := q.CountUnfinishedLinkUploads(ctx, u.ID)
		if err != nil {
			return err
		}
		if busy >= PerPerson {
			return ErrBusy
		}
		if row, err = q.CreateLinkUpload(ctx, store.CreateLinkUploadParams{UserID: u.ID, Url: addr.String(), FolderID: folder}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: u.ID, Name: u.Username}, AuditStarted, target(row.ID),
			map[string]any{"host": addr.Hostname()})
	})
	if err != nil {
		return LinkUpload{}, err
	}
	if _, err := s.d.Jobs.Enqueue(ctx, Kind, key(row.ID), payload{ID: row.ID}, time.Now()); err != nil {
		// Recorded but never to run: end it, so it does not count.
		s.end(context.WithoutCancel(ctx), row, "failed", "The download could not be started", nil, 0, "")
		return LinkUpload{}, err
	}
	return view(row), nil
}

func target(id int64) audit.Target { return audit.Target{Type: "link_upload", ID: id} }

func key(id int64) string { return strconv.FormatInt(id, 10) }

type payload struct {
	ID int64 `json:"id"`
}

// List is u's uploads, newest first.
func (s *Service) List(ctx context.Context, u files.User) ([]LinkUpload, error) {
	rows, err := store.New(s.d.Pool).ListLinkUploads(ctx, store.ListLinkUploadsParams{UserID: u.ID, Limit: 50})
	out := make([]LinkUpload, 0, len(rows))
	for _, r := range rows {
		out = append(out, view(r))
	}
	return out, err
}

// Unfinished is u's uploads still waiting or running, oldest first: Files
// sends them with its first listing (internal/httpapi files-list, the
// X-Hearth-Links header), so a page opened while one waits shows it as
// Waiting at once, with no request of its own; the event stream carries it
// from there. One statement through link_uploads_user.
func (s *Service) Unfinished(ctx context.Context, u files.User) ([]LinkUpload, error) {
	rows, err := store.New(s.d.Pool).ListUnfinishedLinkUploads(ctx, u.ID)
	out := make([]LinkUpload, 0, len(rows))
	for _, r := range rows {
		out = append(out, view(r))
	}
	return out, err
}

// Cancel stops one of u's uploads: a queued one at once, a running one
// within a second (its job sees the state on its next tick and removes
// what it received).
func (s *Service) Cancel(ctx context.Context, u files.User, id int64) (LinkUpload, error) {
	q := store.New(s.d.Pool)
	state, err := q.CancelLinkUpload(ctx, store.CancelLinkUploadParams{ID: id, UserID: u.ID})
	if err != nil && !db.NotFound(err) {
		return LinkUpload{}, err
	}
	if err == nil && state == "cancelled" {
		_, _ = s.d.Jobs.Cancel(ctx, Kind, key(id))
	}
	r, err := q.GetLinkUpload(ctx, store.GetLinkUploadParams{ID: id, UserID: u.ID})
	if db.NotFound(err) {
		return LinkUpload{}, fault.NotFound
	}
	if err != nil {
		return LinkUpload{}, err
	}
	s.tell(ctx, r)
	return view(r), nil
}

// ------------------------------------------------------------------- job --

// Job is the upload's job kind. A run cut short by a deploy starts again
// on the next instance, from the first byte (nothing of it was stored:
// the file is written whole or not at all). Errors of the server's own
// (the database) are tried again twice; the link's refusals end the
// upload with their reason at once.
func (s *Service) Job() jobs.Kind {
	return jobs.Kind{Name: Kind, Lane: Lane, Timeout: Timeout, MaxAttempts: 3, Handler: s.run,
		OnFail: func(ctx context.Context, raw json.RawMessage, _ error) {
			var p payload
			if json.Unmarshal(raw, &p) != nil {
				return
			}
			if r, err := store.New(s.d.Pool).LinkUploadByID(ctx, p.ID); err == nil {
				s.end(ctx, r, "failed", "The download stopped; try again", nil, r.Received, "")
			}
		}}
}

// SweepJob deletes finished uploads' rows a week old, daily.
func (s *Service) SweepJob() jobs.Kind {
	return jobs.Kind{Name: SweepKind, Every: 24 * time.Hour, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, err := store.New(s.d.Pool).SweepLinkUploads(ctx)
		return err
	}}
}

// Run runs the job of upload id now (tests; the lane calls run).
func (s *Service) Run(ctx context.Context, id int64) error {
	raw, _ := json.Marshal(payload{ID: id})
	return s.run(ctx, raw)
}

func (s *Service) run(ctx context.Context, raw json.RawMessage) error {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	q := store.New(s.d.Pool)
	state, err := q.StartLinkUpload(ctx, p.ID)
	if db.NotFound(err) {
		return nil // cancelled while it waited, or gone
	}
	if err != nil {
		return err
	}
	r, err := q.LinkUploadByID(ctx, p.ID)
	if err != nil {
		return err
	}
	if state == "cancelling" {
		s.end(ctx, r, "cancelled", "", nil, 0, "")
		return nil
	}
	s.tell(ctx, r)
	owner, err := q.GetUser(ctx, r.UserID)
	if db.NotFound(err) {
		return nil // the account is gone (its rows with it)
	}
	if err != nil {
		return err
	}
	u := files.User{ID: owner.ID, Username: owner.Username, Guest: owner.Kind == "guest"}
	d := &download{s: s, row: r, u: u}
	d.total.Store(-1)
	return d.run(ctx)
}

// download is one run of an upload's job.
type download struct {
	s   *Service
	row store.LinkUpload
	u   files.User
	// received is the bytes read so far, name the file's name once known
	// (the ticker reads both).
	received atomic.Int64
	total    atomic.Int64
	name     atomic.Pointer[string]
}

func (d *download) run(ctx context.Context) error {
	s := d.s
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	dir := "/"
	if d.row.FolderID != nil {
		p, _, err := s.d.Files.PathOfID(ctx, d.u, *d.row.FolderID)
		if err != nil {
			return d.fail(ctx, folderFault(err))
		}
		dir = p
	}
	n, err := s.folder(ctx, d.u, dir)
	if err != nil {
		return d.fail(ctx, folderFault(err))
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	room, err := s.d.Files.RoomIn(ctx, d.u, dir)
	if err != nil {
		return d.fail(ctx, folderFault(err))
	}
	limit, over := set.MaxBytes, error(fault.Invalid("link_too_big", "The file is larger than "+sizeText(set.MaxBytes)))
	if room >= 0 && room < limit {
		limit, over = room, files.ErrQuota
	}
	// The ticker: progress into the row and to the tabs once a second,
	// and a Cancel from the row's state.
	ticking := make(chan struct{})
	defer close(ticking)
	go d.tick(ctx, cancel, ticking)
	dl, err := s.d.Fetch.Open(ctx, d.row.Url, limit, over)
	if err != nil {
		return d.fail(ctx, err)
	}
	defer dl.Body.Close()
	name, err := s.d.Files.FreeName(ctx, d.u, dir, dl.Name)
	if err != nil {
		return d.fail(ctx, err)
	}
	d.name.Store(&name)
	d.total.Store(dl.Size)
	// Counted as it comes off the network, read ahead of the write.
	body := &counting{r: dl.Body, n: &d.received}
	in := readAhead(body)
	defer in.stop()
	var done files.Done
	opt := files.WriteOptions{IfNoneMatch: "*"}
	if d.row.FolderID != nil {
		// By the folder's id: a move of the folder during the download
		// takes the file with it, never to whatever has its old path.
		done, err = s.d.Files.WriteTo(ctx, d.u, files.Target{Parent: n.ID, Name: name}, in, dl.Size, opt)
	} else {
		done, err = s.d.Files.WriteEntry(ctx, d.u, path.Join(dir, name), in, dl.Size, opt)
	}
	if err != nil {
		// The body's own refusal says more than the write's.
		if berr := body.failed(); berr != nil && !errors.Is(err, files.ErrQuota) {
			err = berr
		}
		return d.fail(ctx, err)
	}
	id := done.Node.ID
	s.end(ctx, d.row, "done", "", &id, d.received.Load(), name)
	return nil
}

// folderFault is a folder's refusal in the person's words.
func folderFault(err error) error {
	if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrNotDir) {
		return ErrGone
	}
	return err
}

// fail ends the upload for err: cancelled when the person cancelled; a
// refusal (the link's, the folder's, the quota, the scan) failed with
// its words; a deploy's stop is handed back to the runner (the job runs
// again on the next instance); anything else is the server's and tried
// again.
func (d *download) fail(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), errCancelled) {
		d.s.end(ctx, d.row, "cancelled", "", nil, d.received.Load(), d.nameNow())
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The job's own bound (Timeout): trying again from the first byte
		// would take as long, so it ends here with its reason rather than
		// being retried for hours more.
		d.s.end(ctx, d.row, "failed", ErrTooLong.Message, nil, d.received.Load(), d.nameNow())
		return nil
	}
	if ctx.Err() != nil {
		// A deploy's stop: the runner releases the job, and the next
		// instance runs it again from the start.
		return ctx.Err()
	}
	if f, ok := fault.As(err); ok {
		d.s.end(ctx, d.row, "failed", f.Message, nil, d.received.Load(), d.nameNow())
		return nil
	}
	return err
}

func (d *download) nameNow() string {
	if p := d.name.Load(); p != nil {
		return *p
	}
	return d.row.Name
}

// tick writes the progress once a second until stop, and stops the
// download when the row says it was cancelled.
func (d *download) tick(ctx context.Context, cancel context.CancelCauseFunc, stop <-chan struct{}) {
	t := time.NewTicker(tick)
	defer t.Stop()
	q := store.New(d.s.d.Pool)
	last := int64(-1)
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-t.C:
		}
		got := d.received.Load()
		state, err := q.LinkUploadProgress(ctx, store.LinkUploadProgressParams{ID: d.row.ID, Received: got, Total: d.total.Load(), Name: d.nameNow()})
		if err != nil {
			continue // the next tick tries again
		}
		if state == "cancelling" {
			cancel(errCancelled)
			return
		}
		if got != last {
			last = got
			r := d.row
			r.State, r.Received, r.Total, r.Name = state, got, d.total.Load(), d.nameNow()
			d.s.tell(ctx, r)
		}
	}
}

// counting counts what passes and keeps the body's own error. It is
// read on the read-ahead's goroutine and asked from the job's, so both
// are atomic.
type counting struct {
	r   io.Reader
	n   *atomic.Int64
	err atomic.Pointer[error]
}

func (c *counting) Read(p []byte) (int, error) {
	k, err := c.r.Read(p)
	c.n.Add(int64(k))
	if err != nil && !errors.Is(err, io.EOF) {
		c.err.Store(&err)
	}
	return k, err
}

// failed is the body's own error, nil while it has none.
func (c *counting) failed() error {
	if p := c.err.Load(); p != nil {
		return *p
	}
	return nil
}

// end records how an upload ended (if it had not already), tells the
// tabs, notifies the person (done or failed; a cancel they did
// themselves) and writes the audit entry.
func (s *Service) end(ctx context.Context, r store.LinkUpload, state, msg string, file *int64, received int64, name string) {
	ctx = context.WithoutCancel(ctx)
	n := name
	if n == "" {
		n = r.Name
	}
	var row store.LinkUpload
	var announce func()
	err := db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		var err error
		row, err = q.EndLinkUpload(ctx, store.EndLinkUploadParams{ID: r.ID, State: state, Error: msg, FileID: file, Name: n, Received: received})
		if err != nil {
			return err
		}
		if state == "cancelled" {
			return nil
		}
		action, details := AuditDone, map[string]any{"bytes": received}
		if state == "failed" {
			action, details = AuditFailed, map[string]any{"bytes": received, "reason": msg}
		}
		if file != nil {
			details["file"] = *file
		}
		who := audit.Actor{ID: r.UserID}
		if owner, err := q.GetUser(ctx, r.UserID); err == nil {
			who.Name = owner.Username
		}
		if err := audit.Record(ctx, q, who, action, target(r.ID), details); err != nil {
			return err
		}
		if s.d.Notify == nil {
			return nil
		}
		subject, link := "Downloaded "+n, "/files"
		if file != nil {
			link = "/files/id/" + strconv.FormatInt(*file, 10)
		}
		if state == "failed" {
			shown := n
			if shown == "" {
				shown = linkTitle(r.Url)
			}
			subject = shown + " was not downloaded: " + msg
		}
		announce, err = s.d.Notify.Notify(ctx, q, r.UserID, notifications.KindFiles, subject, link)
		return err
	})
	if err != nil {
		if !db.NotFound(err) && s.d.Log != nil {
			s.d.Log.ErrorContext(ctx, "link upload: recording the end", "upload", r.ID, "err", err)
		}
		return
	}
	if announce != nil {
		announce()
	}
	s.tell(ctx, row)
}

// tell sends an upload's state to its owner's tabs (best effort: the
// panel reads the list again when its stream reconnects).
func (s *Service) tell(ctx context.Context, r store.LinkUpload) {
	if s.d.Hub != nil {
		_ = s.d.Hub.Publish(context.WithoutCancel(ctx), []int64{r.UserID}, nil, Event, view(r))
	}
}

// sizeText is a size in the largest whole unit ("5 GB").
func sizeText(n int64) string {
	switch {
	case n >= 1<<30 && n%(1<<30) == 0:
		return strconv.FormatInt(n>>30, 10) + " GB"
	case n >= 1<<20:
		return strconv.FormatInt(n>>20, 10) + " MB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}
