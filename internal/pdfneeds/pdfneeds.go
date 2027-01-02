// Package pdfneeds keeps track of which PDFs ask something of their
// readers: fields to fill, places to sign. It runs the analysis
// (internal/pdfops Detect, over internal/pdfdetect) in the background when
// a PDF is uploaded or changed, keeps each result by the content's SHA-256
// (fs_entries.content_hash), and answers the three questions the screens
// ask:
//
//   - what does this PDF ask for (the workspace's bar and Fill & Sign),
//     analysed on the spot if the background job has not run yet;
//   - which of these files need something (Files' badges: one query for a
//     whole listing, from the cache only, never an analysis);
//   - which of my own files have a place to sign (Files' "Needs my
//     signature", with the signing requests waiting for the person, which
//     internal/signing answers).
//
// Recognise text runs here too, as a background job (Recognise, runOCR;
// pdfops OCR is its body): from the workspace's Tools and from Fill &
// Sign alike, the request only queues it. A scan without text is analysed
// without its places (pdfdetect Result.Unread), as the analysis never
// recognises text itself; Fill & Sign offers Recognise text, whose new
// version (the text layer) is analysed like any other, its places read
// from the layer.
//
// Keyed by content, not by file: a copy, a file moved or shared, or a
// version restored to content already seen is never analysed twice, and
// any change to the bytes is a new key, so a result is never stale.
//
// Access is always through files.Service as the person (ByIDs): a file id
// they cannot open gets nothing, and the cache's rows (positions and
// counts, never field values) are reached only through such a file.
package pdfneeds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfops"
)

// Service answers what PDFs need.
type Service struct {
	pool       *pgxpool.Pool
	files      *files.Service
	pdf        *pdfops.Service
	jobs       *jobs.Runner
	notes      Notifier
	ocrWorkers int
	log        *slog.Logger
	flight     singleflight.Group
}

// Notifier tells a person Recognise text is done (internal/notifications).
type Notifier interface {
	Notify(ctx context.Context, q *store.Queries, userID int64, kind, subject, link string) (func(), error)
}

// Deps is what the service needs.
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	PDF   *pdfops.Service
	Jobs  *jobs.Runner
	// Notify (nil: none) hears of each Recognise text done or failed.
	Notify Notifier
	// OCRWorkers is the recognition helper's slots for people
	// (OCR_WORKERS): how many Recognise text jobs run at once.
	OCRWorkers int
	Log        *slog.Logger
}

// New makes the service.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, files: d.Files, pdf: d.PDF, jobs: d.Jobs, notes: d.Notify, ocrWorkers: d.OCRWorkers, log: d.Log}
}

// The lane and kinds of the background work. One analysis at a time
// across all instances: each is an engine process with pages to draw,
// and nobody waits on it (opening a PDF analyses on the spot instead).
const (
	lane      = "pdf-detect"
	kindFile  = "pdf.detect"
	kindSweep = "pdf.detect.sweep"
	// ocrLane runs Recognise text, as many at once across instances as
	// the recognition helper has slots for people (OCR_WORKERS): a lane,
	// so long scans never take the timed jobs' places, and of its own,
	// so they never wait behind the content index's backlog.
	ocrLane = "pdf-ocr"
	kindOCR = "pdf.ocr"
)

// Register adds the lane, the kinds and the watcher of Files. Call once
// at start-up, before the runner runs, and only with the PDF tools on.
func (s *Service) Register() {
	s.jobs.AddLane(jobs.Lane{Name: lane, Width: 1})
	s.jobs.Register(jobs.Kind{Name: kindFile, Lane: lane, Forget: true, MaxAttempts: 2, Timeout: 10 * time.Minute, Handler: s.runFile})
	s.jobs.Register(jobs.Kind{Name: kindSweep, Every: 24 * time.Hour, Handler: s.runSweep})
	s.jobs.AddLane(jobs.Lane{Name: ocrLane, Width: max(1, s.ocrWorkers)})
	// A long scan takes minutes: its own timeout, never a longer lease
	// (AGENTS.md, "Background work").
	s.jobs.Register(jobs.Kind{Name: kindOCR, Lane: ocrLane, Forget: true, MaxAttempts: 2, Timeout: time.Hour, Handler: s.runOCR, OnFail: s.ocrFailed})
	s.files.AddWatcher(watcher{s})
}

// errLeft: the person an analysis ran for left before it was done.
var errLeft = errors.New("pdfneeds: the analysis was given up")

// PDFNeeds is a PDF's analysis as the screens take it.
type PDFNeeds struct {
	pdfdetect.Result
	Counts pdfdetect.DetectedCounts `json:"counts"`
	// Recognising: Recognise text was asked for and waits or runs
	// (Recognise); its new version is analysed when it is written.
	Recognising bool `json:"recognising,omitempty"`
}

// Get answers what the PDF with id asks for, as u sees it: from the cache,
// or analysed now (and cached) when the background job has not got to it
// yet. Two people opening one new file at once share one analysis.
func (s *Service) Get(ctx context.Context, u files.User, id int64) (PDFNeeds, error) {
	n, hash, err := s.pdfNode(ctx, u, id)
	if err != nil {
		return PDFNeeds{}, err
	}
	if hash != nil {
		if v, ok, err := s.cached(ctx, hash); err != nil || ok {
			return s.recognising(ctx, n.ID, v), err
		}
	}
	// Keyed by the version the person sees, so a newer upload is never
	// answered with an older analysis in flight.
	key := strconv.FormatInt(n.ID, 10) + "@" + n.ETag
	var out any
	for {
		out, err, _ = s.flight.Do(key, func() (any, error) {
			d, err := s.pdf.Detect(ctx, u, id)
			if ctx.Err() != nil {
				return PDFNeeds{}, errLeft
			}
			if err != nil {
				return PDFNeeds{}, err
			}
			return s.save(ctx, d)
		})
		// The analysis stops when the person it was started for leaves the
		// page; another who shared it starts it again.
		if !errors.Is(err, errLeft) {
			break
		}
		if ctx.Err() != nil {
			return PDFNeeds{}, ctx.Err()
		}
	}
	if err != nil {
		return PDFNeeds{}, err
	}
	return s.recognising(ctx, n.ID, out.(PDFNeeds)), nil
}

// recognising marks v when the file's Recognise text is queued or
// running (one index look-up; a failed look-up leaves the mark off
// rather than failing the answer), and drops the unread pages when the
// reader cannot place words.
func (s *Service) recognising(ctx context.Context, id int64, v PDFNeeds) PDFNeeds {
	v.Recognising, _ = s.jobs.Queued(ctx, kindOCR, ocrKey(id))
	if !s.pdf.OCRPlaced() {
		// Recognise text cannot place words here (Mistral OCR, or none):
		// it would find no place, so Fill & Sign does not offer it.
		v.Unread = nil
	}
	return v
}

// Recognising says whether Recognise text waits or runs for the file
// with id (the workspace's Tools show it).
func (s *Service) Recognising(ctx context.Context, u files.User, id int64) (bool, error) {
	if _, _, err := s.pdfNode(ctx, u, id); err != nil {
		return false, err
	}
	return s.jobs.Queued(ctx, kindOCR, ocrKey(id))
}

// ocrJob is a Recognise text job's payload: who asked (the new version
// is written as them, their rights checked again), the file, the
// version they saw and its name (for the notification), and what they
// chose.
type ocrJob struct {
	User            int64  `json:"user"`
	Entry           int64  `json:"entry"`
	ETag            string `json:"etag"`
	Name            string `json:"name"`
	Force           bool   `json:"force,omitempty"`
	BreakSignatures bool   `json:"breakSignatures,omitempty"`
}

// ocrKey is a file's Recognise text job's key: asked twice, it is queued
// once.
func ocrKey(id int64) string { return "f" + strconv.FormatInt(id, 10) }

// Recognise queues Recognise text for the PDF with id as u sees it at
// etag, ahead of the lane's other work (PriorityInteractive: the person
// asked), and returns at once: the recognition never runs in the
// request. What the person can act on (read-only, changed since, a
// signed PDF without breakSignatures, recognition off) is refused now
// (pdfops CanRecognise); the job checks it all again when it runs.
func (s *Service) Recognise(ctx context.Context, u files.User, id int64, etag string, force, breakSignatures bool) error {
	n, _, err := s.pdfNode(ctx, u, id)
	if err != nil {
		return err
	}
	if err := s.pdf.CanRecognise(ctx, u, id, etag, breakSignatures); err != nil {
		return err
	}
	_, err = s.jobs.EnqueueAt(ctx, kindOCR, ocrKey(id), ocrJob{User: u.ID, Entry: id, ETag: etag, Name: n.Name, Force: force, BreakSignatures: breakSignatures},
		time.Now(), jobs.PriorityInteractive)
	return err
}

// runOCR runs one Recognise text as the person who asked, then tells
// them (the bell, and the open workspace, which reads the new version
// when it hears). A refusal (the file changed or went since, rights
// taken away) is final. The new version is analysed by the watcher's
// job like any change.
func (s *Service) runOCR(ctx context.Context, raw json.RawMessage) error {
	var j ocrJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	row, err := store.New(s.pool).GetUser(ctx, j.User)
	if db.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	u := files.User{ID: row.ID, Username: row.Username, Guest: row.Kind == "guest"}
	r, err := s.pdf.OCR(ctx, u, j.Entry, j.ETag, j.Force, j.BreakSignatures)
	if err != nil {
		var f *fault.Error
		if errors.As(err, &f) && f.Status < 500 {
			return jobs.Permanent(err)
		}
		return err
	}
	if r.Unread > 0 {
		s.log.WarnContext(ctx, "pdfneeds: pages not read by text recognition", "entry", j.Entry, "unread", r.Unread, "read", r.Pages)
	}
	s.notify(ctx, j, ocrSubject(j.Name, r))
	return nil
}

// ocrSubject tells what Recognise text did in the PDF called name.
func ocrSubject(name string, r pdfops.PDFOCRResult) string {
	subject := "No text found to add in " + name
	if r.Words > 0 {
		subject = fmt.Sprintf("Text recognised in %s: %d words on %d page%s", name, r.Words, r.Pages, plural(r.Pages))
	}
	if r.Unread > 0 {
		subject += fmt.Sprintf("; %d page%s could not be read", r.Unread, plural(r.Unread))
	}
	return subject
}

// ocrFailed tells the person Recognise text failed for good, and logs
// why: a scan left without text looks the same as one with nothing on
// it, so the reason must be findable.
func (s *Service) ocrFailed(ctx context.Context, raw json.RawMessage, err error) {
	s.log.WarnContext(ctx, "pdfneeds: text recognition failed", "job", string(raw), "err", err)
	var j ocrJob
	if json.Unmarshal(raw, &j) != nil {
		return
	}
	why := "it failed"
	var f *fault.Error
	if errors.As(err, &f) && f.Status < 500 {
		why = f.Message
	}
	s.notify(ctx, j, "Text could not be recognised in "+j.Name+": "+why)
}

// notify sends the person a notification that opens the PDF.
func (s *Service) notify(ctx context.Context, j ocrJob, subject string) {
	if s.notes == nil {
		return
	}
	tell, err := s.notes.Notify(ctx, nil, j.User, notifications.KindFiles, subject, "/pdf/"+strconv.FormatInt(j.Entry, 10))
	if err != nil {
		s.log.WarnContext(ctx, "pdfneeds: notification not stored", "entry", j.Entry, "err", err)
		return
	}
	tell()
}

// plural is "s" but for one.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// pdfNode finds a PDF u may open and its content hash (nil while Files
// has not hashed it yet).
func (s *Service) pdfNode(ctx context.Context, u files.User, id int64) (files.Node, []byte, error) {
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, nil, err
	}
	if len(nodes) == 0 {
		return files.Node{}, nil, files.ErrNotFound
	}
	n := nodes[0]
	if !isPDF(n.Name, n.Mime, n.IsDir) {
		return n, nil, pdfops.ErrNotPDF
	}
	e, err := store.New(s.pool).GetEntryByID(ctx, id)
	if err != nil {
		return n, nil, err
	}
	return n, e.ContentHash, nil
}

// cached reads an analysis made by this version of the detector.
func (s *Service) cached(ctx context.Context, hash []byte) (PDFNeeds, bool, error) {
	row, err := store.New(s.pool).GetPDFDetection(ctx, store.GetPDFDetectionParams{ContentHash: hash, Version: pdfdetect.Version})
	if db.NotFound(err) {
		return PDFNeeds{}, false, nil
	}
	if err != nil {
		return PDFNeeds{}, false, err
	}
	var r pdfdetect.Result
	if err := json.Unmarshal(row.Result, &r); err != nil {
		return PDFNeeds{}, false, err
	}
	return PDFNeeds{Result: r, Counts: r.Counts()}, true, nil
}

// save keeps an analysis under its content's hash.
func (s *Service) save(ctx context.Context, d pdfops.Detection) (PDFNeeds, error) {
	raw, err := json.Marshal(d.Result)
	if err != nil {
		return PDFNeeds{}, err
	}
	c := d.Result.Counts()
	err = store.New(s.pool).SavePDFDetection(context.WithoutCancel(ctx), store.SavePDFDetectionParams{ContentHash: d.SHA256, Version: pdfdetect.Version,
		Result: raw, FillCount: int32(c.Fill), SignCount: int32(c.Sign), Pages: int32(d.Result.Pages), TookMs: int32(d.Took.Milliseconds())})
	if err != nil {
		return PDFNeeds{}, err
	}
	return PDFNeeds{Result: d.Result, Counts: c}, nil
}

// PDFNeedsItem is what one file asks for, for Files' badge.
type PDFNeedsItem struct {
	ID   int64 `json:"id"`
	Fill int   `json:"fill"`
	Sign int   `json:"sign"`
}

// maxBatch bounds one badge lookup (Files asks per listing, in pages of
// this size).
const maxBatch = 1000

// Batch answers, for the files among ids that u may open, which need
// something: only those with an analysis and something to do appear. It
// never analyses: a file not analysed yet gets its badge once the
// background job has run.
func (s *Service) Batch(ctx context.Context, u files.User, ids []int64) ([]PDFNeedsItem, error) {
	if len(ids) > maxBatch {
		return nil, fault.Invalid("too_many", "At most 1000 files at once")
	}
	nodes, err := s.files.ByIDs(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	seen := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		if isPDF(n.Name, n.Mime, n.IsDir) {
			seen = append(seen, n.ID)
		}
	}
	out := []PDFNeedsItem{}
	if len(seen) == 0 {
		return out, nil
	}
	rows, err := store.New(s.pool).PDFCountsByIDs(ctx, store.PDFCountsByIDsParams{Version: pdfdetect.Version, Ids: seen})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, PDFNeedsItem{ID: r.ID, Fill: int(r.FillCount), Sign: int(r.SignCount)})
	}
	return out, nil
}

// maxToSign bounds the "Needs my signature" list of one's own files.
const maxToSign = 200

// ToSign lists u's own files (their home storage, not shares, team
// folders or the trash) that have a place to sign, newest first, as u
// sees them.
func (s *Service) ToSign(ctx context.Context, u files.User) ([]files.Node, error) {
	if u.Guest {
		return []files.Node{}, nil
	}
	ids, err := store.New(s.pool).PDFsToSignIn(ctx, store.PDFsToSignInParams{StorageKey: "home:" + strconv.FormatInt(u.ID, 10),
		Version: pdfdetect.Version, Lim: maxToSign})
	if err != nil {
		return nil, err
	}
	nodes, err := s.files.ByIDs(ctx, u, ids)
	if err != nil {
		return nil, err
	}
	// ByIDs keeps the ids' order only by chance; the query's (newest
	// first) is what the list shows.
	at := make(map[int64]int, len(ids))
	for i, id := range ids {
		at[id] = i
	}
	out := make([]files.Node, len(nodes))
	copy(out, nodes)
	sortBy(out, func(n files.Node) int { return at[n.ID] })
	return out, nil
}

// isPDF says whether an item is a PDF, by name or type.
func isPDF(name, mime string, dir bool) bool {
	return !dir && (strings.EqualFold(path.Ext(name), ".pdf") || mime == "application/pdf")
}

// fileJob is a background analysis's payload: the file by id (its path
// may change before the job runs; the id does not).
type fileJob struct {
	Entry int64 `json:"entry"`
}

// watcher queues an analysis for every PDF written, restored or copied.
// It does nothing slow in the request that made the change: one job.
type watcher struct{ s *Service }

func (w watcher) Changed(ctx context.Context, _ files.User, _, _ string, action string, e *store.FsEntry) {
	if e == nil || !isPDF(e.Name, e.Mime, e.IsDir) {
		return
	}
	switch action {
	case "created", "changed", "copied", "restored", "restored_version":
	default:
		return
	}
	// A running job may already have read the previous version. With
	// one key per file, the edit would merge into that job and disappear
	// when it finishes. Jobs still open by id so moves are harmless, and
	// the content cache skips any version already analysed.
	key := "e" + strconv.FormatInt(e.ID, 10) + "@" + e.Etag
	if _, err := w.s.jobs.EnqueueAt(ctx, kindFile, key, fileJob{Entry: e.ID}, time.Now(), jobs.PriorityNormal); err != nil {
		w.s.log.WarnContext(ctx, "pdfneeds: analysis not queued", "entry", e.ID, "err", err)
	}
}

// runFile analyses one file unless its content was analysed already.
// Files in end-to-end encrypted folders are never read (the server holds
// no key to them).
func (s *Service) runFile(ctx context.Context, raw json.RawMessage) error {
	var j fileJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	src, e, err := s.files.OpenEntry(ctx, j.Entry)
	if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrIsDir) {
		return nil
	}
	if err != nil {
		return err
	}
	if e.Size > pdfops.MaxInput || s.files.InEndToEnd(ctx, e.StorageKey, e.Path) {
		return nil
	}
	if e.ContentHash != nil {
		if _, ok, err := s.cached(ctx, e.ContentHash); err != nil || ok {
			return err
		}
	}
	r, err := src.Open(ctx)
	if err != nil {
		return err
	}
	defer r.Close()
	d, err := s.pdf.DetectReader(ctx, r)
	if err != nil {
		var f *fault.Error
		if errors.As(err, &f) && f.Status < 500 {
			return jobs.Permanent(err) // not a PDF the engine can read: no retry
		}
		return err
	}
	_, err = s.save(ctx, d)
	return err
}

// runSweep removes analyses of content no file has any more.
func (s *Service) runSweep(ctx context.Context, _ json.RawMessage) error {
	n, err := store.New(s.pool).SweepPDFDetections(ctx)
	if err == nil && n > 0 {
		s.log.InfoContext(ctx, "pdfneeds: old analyses removed", "rows", n)
	}
	return err
}

// sortBy orders nodes by a key, stably.
func sortBy(ns []files.Node, key func(files.Node) int) {
	sort.SliceStable(ns, func(i, j int) bool { return key(ns[i]) < key(ns[j]) })
}
