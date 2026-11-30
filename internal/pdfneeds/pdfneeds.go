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
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfops"
)

// Service answers what PDFs need.
type Service struct {
	pool   *pgxpool.Pool
	files  *files.Service
	pdf    *pdfops.Service
	jobs   *jobs.Runner
	log    *slog.Logger
	flight singleflight.Group
}

// Deps is what the service needs.
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	PDF   *pdfops.Service
	Jobs  *jobs.Runner
	Log   *slog.Logger
}

// New makes the service.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, files: d.Files, pdf: d.PDF, jobs: d.Jobs, log: d.Log}
}

// The lane and kinds of the background work. One analysis at a time
// across all instances: each is an engine process with pages to draw,
// and nobody waits on it (opening a PDF analyses on the spot instead).
const (
	lane      = "pdf-detect"
	kindFile  = "pdf.detect"
	kindSweep = "pdf.detect.sweep"
)

// Register adds the lane, the kinds and the watcher of Files. Call once
// at start-up, before the runner runs, and only with the PDF tools on.
func (s *Service) Register() {
	s.jobs.AddLane(jobs.Lane{Name: lane, Width: 1})
	s.jobs.Register(jobs.Kind{Name: kindFile, Lane: lane, Forget: true, MaxAttempts: 2, Timeout: 10 * time.Minute, Handler: s.runFile})
	s.jobs.Register(jobs.Kind{Name: kindSweep, Every: 24 * time.Hour, Handler: s.runSweep})
	s.files.AddWatcher(watcher{s})
}

// PDFNeeds is a PDF's analysis as the screens take it.
type PDFNeeds struct {
	pdfdetect.Result
	Counts pdfdetect.DetectedCounts `json:"counts"`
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
			return v, err
		}
	}
	// Keyed by the version the person sees, so a newer upload is never
	// answered with an older analysis in flight.
	key := strconv.FormatInt(n.ID, 10) + "@" + n.ETag
	out, err, _ := s.flight.Do(key, func() (any, error) {
		d, err := s.pdf.Detect(context.WithoutCancel(ctx), u, id)
		if err != nil {
			return PDFNeeds{}, err
		}
		return s.save(ctx, d)
	})
	if err != nil {
		return PDFNeeds{}, err
	}
	return out.(PDFNeeds), nil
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
	case "created", "changed", "restored", "restored_version":
	default:
		return
	}
	if _, err := w.s.jobs.EnqueueAt(ctx, kindFile, "e"+strconv.FormatInt(e.ID, 10), fileJob{Entry: e.ID}, time.Now(), jobs.PriorityNormal); err != nil {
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
