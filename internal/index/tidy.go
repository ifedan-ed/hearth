package index

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/vectors"
)

// Tidying search by meaning. A document's points are deleted with it, but
// when Qdrant is down at that moment they stay (forgetPoints), and so
// does the collection of a model no longer used. Nobody ever sees them,
// as every hit is joined to its document; they only take room. Once a
// night, and in the hour after a delete failed, this job walks the
// collection in small steps, asks Postgres which documents still exist
// and deletes the points of the others.
//
// The points of a new document are never taken for leftovers: a
// document's row is written before its first point, and each step reads
// its points first and asks for their documents after. Document ids are
// not given twice, except by a database restored from a backup, whose
// next documents get the ids of some it no longer has; points of ids not
// given out yet are therefore left (indexing the document that gets the
// id replaces them, work.go).

const (
	kindTidy = "index.tidy"
	// tidyEvery is how often the job looks whether there is something to
	// do; tidyNight how old the last walk is before a night walks again,
	// and tidyLatest before any hour does (no night window is set, or the
	// server is off at night).
	tidyEvery  = time.Hour
	tidyNight  = 20 * time.Hour
	tidyLatest = 48 * time.Hour
	// tidyFor is how long one run goes on; the next hour's goes on from
	// its place.
	tidyFor = 40 * time.Minute
	// tidyPause is the rest between two steps.
	tidyPause = 100 * time.Millisecond
)

// tidyStep is how many points one step reads (a variable for tests).
var tidyStep = 1000

// runTidy starts a walk when one is due, or goes on with the one under
// way.
func (s *Service) runTidy(ctx context.Context, _ json.RawMessage) error {
	_, vec, err := s.meaning(ctx)
	if err != nil || vec == nil {
		return err
	}
	st, err := s.q.IndexTidyState(ctx)
	if err != nil {
		return err
	}
	if st.Collection != vec.Collection() {
		now := time.Now()
		wanted := st.WantedAt != nil && (st.StartedAt == nil || st.WantedAt.After(*st.StartedAt))
		old := tidyLatest
		if s.Night.Contains(now) {
			old = tidyNight
		}
		if !wanted && st.FinishedAt != nil && now.Sub(*st.FinishedAt) < old {
			return nil
		}
		if err := s.q.StartIndexTidy(ctx, vec.Collection()); err != nil {
			return err
		}
		st.NextPoint = nil
	}
	return s.tidyWalk(ctx, vec, st.NextPoint)
}

// tidyWalk goes on from a point to the collection's end, or until the
// server is busy, the time is up or the model changed.
func (s *Service) tidyWalk(ctx context.Context, vec *vectors.Client, from *string) error {
	for until := time.Now().Add(tidyFor); time.Now().Before(until); {
		if busy, _ := s.Jobs.Busy(); busy {
			return nil
		}
		if _, now, err := s.meaning(ctx); err != nil || now == nil || now.Collection() != vec.Collection() {
			return err
		}
		next, removed, err := s.tidyOne(ctx, vec, from)
		if err != nil {
			return err
		}
		if next == nil {
			return s.tidyEnd(ctx, removed)
		}
		if err := s.q.StepIndexTidy(ctx, store.StepIndexTidyParams{NextPoint: *next, Removed: removed}); err != nil {
			return err
		}
		from = next
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(tidyPause):
		}
	}
	return nil
}

// tidyOne is one step: the points from from on, those of documents that
// are gone deleted. next is where the following step starts (nil: this
// was the last), removed how many documents had left points.
func (s *Service) tidyOne(ctx context.Context, vec *vectors.Client, from *string) (next *string, removed int64, err error) {
	last, err := s.q.LastIndexDocID(ctx)
	if err != nil {
		return nil, 0, err
	}
	hits, next, err := vec.Page(ctx, from, tidyStep, []string{"doc"})
	if err != nil {
		return nil, 0, err
	}
	var docs []int64
	for _, h := range hits {
		if id, ok := h.Payload["doc"].(float64); ok && int64(id) <= last {
			docs = append(docs, int64(id))
		}
	}
	slices.Sort(docs)
	gone, err := s.q.IndexDocsGone(ctx, slices.Compact(docs))
	if err != nil || len(gone) == 0 {
		return next, 0, err
	}
	// All of a document's points at once, wherever the walk would meet
	// them, so each document is counted once.
	return next, int64(len(gone)), vec.Delete(ctx, vectors.Filter{Must: []any{vectors.MatchAny("doc", gone)}})
}

// tidyEnd ends a whole walk: the collections of models no longer used go
// too.
func (s *Service) tidyEnd(ctx context.Context, removed int64) error {
	if err := s.dropOldCollections(ctx); err != nil {
		return err
	}
	total, err := s.q.FinishIndexTidy(ctx, removed)
	if err == nil && total > 0 {
		s.Log.InfoContext(ctx, "index: vectors of documents that are gone deleted", "docs", total)
	}
	return err
}

// dropOldCollections deletes this database's collections (its space is in
// their names) but the current model's. The model is read afresh, under
// the lock a new model's collection is made with, so one just chosen is
// not taken for an old one.
func (s *Service) dropOldCollections(ctx context.Context) error {
	s.ensureMu.Lock()
	defer s.ensureMu.Unlock()
	set, err := s.q.IndexSettings(ctx)
	if err != nil || set.EmbedModel == "" {
		return err
	}
	names, err := vectors.Collections(ctx, s.QdrantURL, s.QdrantKey)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, s.collectionFor(set.Space, "")) || name == s.collectionFor(set.Space, set.EmbedModel) {
			continue
		}
		if err := vectors.New(s.QdrantURL, s.QdrantKey, name).Drop(ctx); err != nil {
			return err
		}
		s.Log.InfoContext(ctx, "index: collection of a model no longer used deleted", "collection", name)
	}
	return nil
}
