package index

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/jobs"
)

// The index's background work (AGENTS.md, "Background work"): one lane,
// "index", two jobs at a time across instances. What a person just saved
// goes in at PriorityNormal and is never held back; the backlog (the
// backfill, vectors for a new model, reconciling) goes in at PriorityBulk,
// which the lane pauses while the server is busy and caps at the admin's
// rate a minute (higher in the night window).

// Lane is the index's job lane.
const Lane = "index"

// laneWidth is how many index jobs run at once on the whole system: two
// readers (an Office file or a PDF can take a processor for seconds)
// beside everything else the server does.
const laneWidth = 2

// Job kinds.
const (
	kindDoc       = "index.doc"       // one document
	kindBackfill  = "index.backfill"  // queue every source's documents
	kindReconcile = "index.reconcile" // what the change wiring missed
	kindEmbed     = "index.embed"     // vectors for documents waiting for them, batched
	kindEmbedTick = "index.embed-due" // queues index.embed when documents wait
)

// docJob is an index.doc job's payload.
type docJob struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	// Priority it was queued at: what follows from it (its embedding)
	// goes in at the same.
	Priority int `json:"priority"`
}

// reconcileEvery is how often the reconcile runs.
const reconcileEvery = 6 * time.Hour

// Register adds the lane and the job kinds, and each source's wiring.
// Call once at start-up, after AddSource, before the runner runs.
func (s *Service) Register() {
	s.Jobs.AddLane(jobs.Lane{Name: Lane, Width: laneWidth, Rate: s.rate})
	s.Jobs.Register(jobs.Kind{Name: kindDoc, Lane: Lane, Forget: true, MaxAttempts: 3, Timeout: 10 * time.Minute,
		Handler: s.runDoc, OnFail: s.docFailed})
	s.Jobs.Register(jobs.Kind{Name: kindBackfill, Handler: s.backfill})
	s.Jobs.Register(jobs.Kind{Name: kindReconcile, Every: reconcileEvery, Timeout: time.Hour, Handler: s.runReconcile})
	s.Jobs.Register(jobs.Kind{Name: kindEmbed, Lane: Lane, Forget: true, Timeout: time.Hour, Handler: s.runEmbed})
	s.Jobs.Register(jobs.Kind{Name: kindEmbedTick, Every: embedTick, Handler: s.embedDue})
	s.registerOCR()
	for _, src := range s.sources {
		src.Register(s)
	}
}

// rate is the lane's backlog rate now (jobs a minute).
func (s *Service) rate(now time.Time) int {
	set, err := s.settings(context.Background())
	if err != nil {
		return 1
	}
	if s.Night.Contains(now) {
		return int(set.RateNight)
	}
	return int(set.RateDay)
}

// Priorities a source queues with.
const (
	// Now: a person changed it (an upload, a save).
	Now = jobs.PriorityNormal
	// Later: the backlog.
	Later = jobs.PriorityBulk
)

// Ref names one document of a source.
type Ref struct{ Kind, Ref string }

// Queue asks for documents to be indexed (again): a source calls it when
// they changed. Repeats collapse into one job per document.
func (s *Service) Queue(ctx context.Context, refs []Ref, priority int) error {
	if len(refs) == 0 {
		return nil
	}
	items := make([]jobs.Batch, len(refs))
	for i, r := range refs {
		items[i] = jobs.Batch{Key: r.Kind + ":" + r.Ref, Payload: docJob{Kind: r.Kind, Ref: r.Ref, Priority: priority}}
	}
	return s.Jobs.EnqueueMany(ctx, kindDoc, priority, items)
}

func (s *Service) runDoc(ctx context.Context, raw json.RawMessage) error {
	var j docJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	return s.indexNow(ctx, j.Kind, j.Ref, j.Priority)
}

// IndexNow indexes one document in the caller's goroutine (the job's
// work; tests). A document saved again while it was being read is read
// again before this returns: the job queue merges a change into a job of
// the same key that is already running, so the running job is the one
// that must notice.
func (s *Service) IndexNow(ctx context.Context, kind, ref string) error {
	return s.indexNow(ctx, kind, ref, Now)
}

func (s *Service) indexNow(ctx context.Context, kind, ref string, prio int) error {
	src := s.byKind[kind]
	if src == nil {
		return jobs.Permanent(errors.New("index: no source for kind " + kind))
	}
	for range 3 {
		if err := s.indexDoc(ctx, kind, ref, prio); err != nil {
			return err
		}
		ld, err := src.Load(ctx, kind, ref)
		if err != nil {
			return nil // gone or not indexable now: its next change says so
		}
		row, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: ld.Doc.Kind, Ref: ref})
		if err != nil || row.Etag == ld.Doc.Etag {
			return nil
		}
	}
	return nil
}

// docFailed records a document whose job failed for good, so the admin
// view says why and the reconcile does not try it every six hours.
func (s *Service) docFailed(ctx context.Context, raw json.RawMessage, err error) {
	var j docJob
	if json.Unmarshal(raw, &j) != nil {
		return
	}
	if e := s.q.SetIndexDocState(ctx, store.SetIndexDocStateParams{Kind: j.Kind, Ref: j.Ref, State: StateFailed, Reason: shortReason(err)}); e != nil {
		s.Log.WarnContext(ctx, "index: failure not recorded", "kind", j.Kind, "ref", j.Ref, "err", e)
	}
}

// backfillJob is an index.backfill job's payload.
type backfillJob struct {
	FromStart bool `json:"fromStart"`
}

// Backfill queues the first pass over every source, or the catching up
// after a restart (serving does it once at start). The work itself is in
// the lane.
func (s *Service) Backfill(ctx context.Context) error {
	_, err := s.Jobs.Enqueue(ctx, kindBackfill, kindBackfill, backfillJob{}, time.Now())
	return err
}

// Rebuild reads everything again (an admin's choice): every document is
// queued in the backlog; unchanged content keeps its text and vectors.
func (s *Service) Rebuild(ctx context.Context) error {
	_, err := s.Jobs.Enqueue(ctx, kindBackfill, kindBackfill+":again", backfillJob{FromStart: true}, time.Now())
	return err
}

func (s *Service) backfill(ctx context.Context, raw json.RawMessage) error {
	var j backfillJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return jobs.Permanent(err)
	}
	set, err := s.settings(ctx)
	if err != nil || !set.Enabled {
		return err
	}
	for _, src := range s.sources {
		if err := src.Backfill(ctx, j.FromStart); err != nil {
			return err
		}
	}
	return s.queueCutBooks(ctx)
}

// queueCutBooks queues, at the normal priority, the PDFs whose text was
// stored cut at MaxChars before paged documents were kept whole
// (2026-12-09): each is read again, every page (indexDoc: cutBook), and
// is then no longer cut, so the backfill at the next start finds none.
func (s *Service) queueCutBooks(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `
		SELECT d.kind, d.ref FROM index_docs d JOIN index_texts t ON t.hash = d.hash
		WHERE t.cut AND t.state = 'ready' AND d.state = 'ready'
		  AND (d.mime = 'application/pdf' OR lower(d.title) LIKE '%.pdf')
		ORDER BY d.id`)
	if err != nil {
		return err
	}
	var refs []Ref
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.Kind, &r.Ref); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(refs) > 0 {
		s.Log.InfoContext(ctx, "index: PDFs stored cut are read again whole", "documents", len(refs))
	}
	return s.Queue(ctx, refs, Now)
}

// runReconcile asks each source for what its wiring missed and drops
// texts no document holds any more.
func (s *Service) runReconcile(ctx context.Context, _ json.RawMessage) error {
	for _, src := range s.sources {
		if err := src.Reconcile(ctx); err != nil {
			return err
		}
	}
	n, err := s.q.ForgetOrphanTexts(ctx)
	if err == nil && n > 0 {
		s.Log.InfoContext(ctx, "index: texts no document holds dropped", "texts", n)
	}
	return err
}

func sortStrings(v []string) []string {
	sort.Strings(v)
	return v
}
