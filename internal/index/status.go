package index

import (
	"context"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
)

// Status is the index's state for the admin view: how many documents in
// each state, what is waiting, what failed and why, and whether the
// meaning finder works.
type Status struct {
	Settings Settings `json:"settings"`
	// Models are the embedding models LiteLLM offers.
	Models []string `json:"models"`
	// Calibrated are the meaning cutoffs measured for the models Hearth
	// knows, by model (cutoff.go); the screen fills one in when its
	// model is chosen.
	Calibrated map[string]float64 `json:"calibrated"`
	// MeaningPossible: the server has a model proxy and a vector store.
	MeaningPossible bool `json:"meaningPossible"`
	// MeaningError says why the chosen model or the store does not work
	// now ("" when it does or none is chosen).
	MeaningError string `json:"meaningError,omitempty"`
	Ready        int64  `json:"ready"`
	Waiting      int64  `json:"waiting"`
	Skipped      int64  `json:"skipped"`
	Failed       int64  `json:"failed"`
	// Queued are index jobs waiting in the lane.
	Queued int64 `json:"queued"`
	// Storages still in their first pass.
	Backfilling int64 `json:"backfilling"`
	Parts       int64 `json:"parts"`
	Texts       int64 `json:"texts"`
	Chars       int64 `json:"chars"`
	// WithVectors are ready documents with vectors in the chosen model;
	// PartsToEmbed the parts still to embed (the cost of a model
	// choice).
	WithVectors  int64     `json:"withVectors"`
	PartsToEmbed int64     `json:"partsToEmbed"`
	Problems     []Problem `json:"problems"`
	// TidiedAt is when the vectors of documents that are gone were last
	// cleared away (tidy.go), Tidied of how many documents.
	TidiedAt *time.Time `json:"tidiedAt,omitempty"`
	Tidied   int64      `json:"tidied"`
	// OCRPossible: the server can recognise text (the recognition
	// helper and its models).
	OCRPossible bool `json:"ocrPossible"`
	// ToRecognise are documents waiting for text recognition, PagesRead
	// the pages of theirs read so far, Recognised the texts read by it.
	// ToReread are the pages to be read again by the small model (read
	// by ocrs before 2026-11-28, or by tiny while the server was busy).
	ToRecognise int64 `json:"toRecognise"`
	// WaitingFiles and WaitingMail are the documents whose words wait
	// for recognition, whether it is on or not, mail's attachments apart
	// from everything else: what turning either on would read.
	WaitingFiles int64 `json:"waitingFiles"`
	WaitingMail  int64 `json:"waitingMail"`
	PagesRead    int64 `json:"pagesRead"`
	Recognised   int64 `json:"recognised"`
	ToReread     int64 `json:"toReread"`
	// OCRHeld says what holds recognition back now that the server is
	// busy ("memory 86 %"); empty while it runs, waits only for its rate,
	// or has nothing to do.
	OCRHeld string `json:"ocrHeld"`
}

// Problem is a document not indexed, with the reason.
type Problem struct {
	Kind   string    `json:"kind"`
	Path   string    `json:"path"`
	State  string    `json:"state"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// Status reads the index's state.
func (s *Service) Status(ctx context.Context) (Status, error) {
	var st Status
	set, err := s.Settings(ctx)
	if err != nil {
		return st, err
	}
	st.Settings, st.MeaningPossible, st.Problems, st.Calibrated = set, s.meaningPossible(), []Problem{}, Calibrated
	if st.Models, err = s.EmbeddingModels(ctx); err != nil {
		st.Models = []string{}
		st.MeaningError = "the model proxy did not list its models: " + err.Error()
	}
	if set.EmbedModel != "" && st.MeaningPossible {
		emb, vec, err := s.meaning(ctx)
		if err == nil {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := emb.Check(cctx); err != nil {
				st.MeaningError = err.Error()
			} else if err := s.ensureCollection(cctx, emb, vec); err != nil {
				st.MeaningError = err.Error()
			}
			cancel()
		}
	}
	counts, err := s.q.IndexCounts(ctx)
	if err != nil {
		return st, err
	}
	for _, c := range counts {
		switch c.State {
		case StateReady:
			st.Ready = c.Docs
		case StateWaiting:
			st.Waiting = c.Docs
		case StateSkipped:
			st.Skipped = c.Docs
		case StateFailed:
			st.Failed = c.Docs
		}
	}
	sizes, err := s.q.IndexSizes(ctx, set.EmbedModel)
	if err != nil {
		return st, err
	}
	st.Parts, st.Texts, st.Chars, st.WithVectors = sizes.Parts, sizes.Texts, sizes.Chars, sizes.WithVectors
	if set.EmbedModel != "" {
		st.PartsToEmbed = sizes.PartsToEmbed
		tidy, err := s.q.IndexTidyState(ctx)
		if err != nil {
			return st, err
		}
		st.TidiedAt, st.Tidied = tidy.FinishedAt, tidy.Removed
	}
	if st.Backfilling, err = s.q.IndexFeedsBehind(ctx); err != nil {
		return st, err
	}
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE lane = $1`, Lane).Scan(&st.Queued); err != nil {
		return st, err
	}
	oc, err := s.q.IndexOCRCounts(ctx)
	if err != nil {
		return st, err
	}
	st.OCRPossible, st.ToRecognise, st.PagesRead, st.Recognised, st.ToReread = s.OCRPossible(), oc.DocsLeft, oc.PagesRead, oc.Recognised, oc.RereadPages
	waits, err := s.q.IndexOCRWaiting(ctx)
	if err != nil {
		return st, err
	}
	st.WaitingFiles, st.WaitingMail = waits.Others, waits.Mail
	lanes, err := s.Jobs.Lanes(ctx)
	if err != nil {
		return st, err
	}
	for _, l := range lanes {
		if why, busy := strings.CutPrefix(l.Held, jobs.HeldBusy); busy && l.Name == OCRLane && l.Waiting > 0 {
			st.OCRHeld = why
		}
	}
	rows, err := s.q.IndexProblems(ctx, 500)
	if err != nil {
		return st, err
	}
	for _, r := range rows {
		st.Problems = append(st.Problems, Problem{Kind: r.Kind, Path: r.Path, State: r.State, Reason: r.Reason, At: r.IndexedAt})
	}
	return st, nil
}

// ErrNotFound: no such document, or not one the person may see (the
// same answer either way).
var ErrNotFound = fault.New(404, "not_found", "Not found")

// Read is a document's whole text, its parts in order, after its source
// has checked the person may see it now (step S2d's read tool builds on
// it): the text the index holds, with no extraction at question time.
func (s *Service) Read(ctx context.Context, v Viewer, kind, ref string) (Shown, []Part, error) {
	src := s.byKind[kind]
	if src == nil {
		return Shown{}, nil, ErrNotFound
	}
	doc, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: kind, Ref: ref})
	if err != nil || doc.State != StateReady {
		return Shown{}, nil, ErrNotFound
	}
	shown, err := src.Check(ctx, v, []Candidate{{ID: doc.ID, Kind: kind, Ref: ref}})
	if err != nil {
		return Shown{}, nil, err
	}
	sh, ok := shown[doc.ID]
	if !ok {
		return Shown{}, nil, ErrNotFound
	}
	parts, err := s.q.IndexPartsOf(ctx, doc.Hash)
	if err != nil {
		return Shown{}, nil, err
	}
	out := make([]Part, len(parts))
	for i, p := range parts {
		out[i] = Part{N: int(p.N), Heading: p.Heading, Body: p.Body}
	}
	return sh, out, nil
}

func itoa(n int) string { return strconv.Itoa(n) }
