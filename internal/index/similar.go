package index

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/vectors"
)

// Meaning alone, with similarities: what a module's own screen needs
// when it does its own fusing (the Mail screen fuses its server's word
// search with these, and cuts the weak tail by how far a hit lies under
// the best one), and "more like this one" for any document.
//
// These are the two places a similarity leaves the package. Both give a
// person the scores of documents they may read now and nothing else:
// the filter is their areas, and every document is checked by its source
// before it is returned, exactly as in Search.

// Scored is a document found by meaning and how similar it is (the
// cosine similarity of its nearest part, on the model's own scale).
type Scored struct {
	Kind  string
	Ref   string
	Score float64
}

// ErrMeaningOff: search by meaning is not set up on this server (no
// embedding model chosen, or no model proxy or vector store).
var ErrMeaningOff = fault.New(409, "semantic_off", "Search by meaning is not set up on this server")

// ErrNotIndexed: Similar was asked about a document with no vectors yet.
var ErrNotIndexed = fault.New(409, "not_indexed", "This is not indexed yet")

// Meaning runs a query's meaning finder alone, as the person: documents
// best first, one entry each, at most q.Limit. ErrMeaningOff when the
// server has no meaning leg; any other error is the model or the vector
// store not answering.
func (s *Service) Meaning(ctx context.Context, v Viewer, q Query) ([]Scored, error) {
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" {
		return nil, ErrEmptyQuery
	}
	f, ok, err := s.narrowed(ctx, v, &q)
	if err != nil || !ok {
		return []Scored{}, err
	}
	parts, scores, err := s.meaningOf(ctx, f, q.Text, nil)
	return s.scored(ctx, v, parts, scores, 0, q.Limit, err)
}

// Similar finds the documents nearest in meaning to one of the person's
// own (kind and ref), that document left out: its parts' vectors
// averaged, so a long document is matched on all of it, searched within
// the person's areas as q narrows them (its Text is not used).
func (s *Service) Similar(ctx context.Context, v Viewer, kind, ref string, q Query) ([]Scored, error) {
	_, vec, err := s.meaning(ctx)
	if err != nil {
		return nil, err
	}
	if vec == nil || !s.Enabled(ctx) {
		return nil, ErrMeaningOff
	}
	doc, err := s.q.IndexDoc(ctx, store.IndexDocParams{Kind: kind, Ref: ref})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotIndexed
	}
	if err != nil {
		return nil, err
	}
	// The document itself must be the person's to read: otherwise its
	// neighbours would say something about a document they cannot see.
	shown, err := s.check(ctx, v, []fused{{doc: doc.ID, kind: kind, ref: ref}})
	if err != nil {
		return nil, err
	}
	if _, ok := shown[doc.ID]; !ok || doc.VecModel == "" {
		return nil, ErrNotIndexed
	}
	points, err := vec.Scroll(ctx, vectors.Filter{Must: []any{vectors.Match("doc", doc.ID)}}, MaxChars/partTarget+64, true)
	if err != nil {
		return nil, err
	}
	mean := average(points)
	if mean == nil {
		return nil, ErrNotIndexed
	}
	f, ok, err := s.narrowed(ctx, v, &q)
	if err != nil || !ok {
		return []Scored{}, err
	}
	parts, scores, err := s.meaningOf(ctx, f, "", mean)
	return s.scored(ctx, v, parts, scores, doc.ID, q.Limit, err)
}

// narrowed is a query's filter from the person's areas, with the limit
// put in bounds; ok is false when there is nothing they may search.
func (s *Service) narrowed(ctx context.Context, v Viewer, q *Query) (filter, bool, error) {
	if q.Limit <= 0 {
		q.Limit = 10
	}
	q.Limit = min(q.Limit, legDepth)
	if !s.Enabled(ctx) {
		return filter{}, false, nil
	}
	areas, err := s.areas(ctx, v, *q)
	if err != nil {
		return filter{}, false, err
	}
	f := newFilter(areas, *q)
	return f, !f.empty(), nil
}

// scored turns the meaning leg's parts into documents (each once, by
// its best part), drops the one named by except, keeps those their
// source lets the person see, and cuts to limit.
func (s *Service) scored(ctx context.Context, v Viewer, parts []rankedPart, scores []float64, except int64, limit int, err error) ([]Scored, error) {
	if errors.Is(err, errMeaningOff) {
		return nil, ErrMeaningOff
	}
	if err != nil {
		return nil, err
	}
	var cands []fused
	best := map[int64]float64{}
	for i, p := range parts {
		if _, seen := best[p.doc]; seen || p.doc == except {
			continue
		}
		best[p.doc] = scores[i]
		cands = append(cands, fused{doc: p.doc, kind: p.kind, ref: p.ref})
	}
	shown, err := s.check(ctx, v, cands)
	if err != nil {
		return nil, err
	}
	out := []Scored{}
	for _, c := range cands {
		if _, ok := shown[c.doc]; ok && len(out) < limit {
			out = append(out, Scored{Kind: c.kind, Ref: c.ref, Score: best[c.doc]})
		}
	}
	return out, nil
}

// average is the mean of the points' vectors, or nil when there are
// none.
func average(points []vectors.Hit) []float32 {
	var mean []float32
	n := 0
	for _, p := range points {
		if len(p.Vector) == 0 {
			continue
		}
		if mean == nil {
			mean = make([]float32, len(p.Vector))
		}
		if len(p.Vector) != len(mean) {
			continue
		}
		for i, x := range p.Vector {
			mean[i] += x
		}
		n++
	}
	for i := range mean {
		mean[i] /= float32(n)
	}
	return mean
}

// Health is whether search by meaning works now, for a module's own
// settings screen (Mail's).
type Health struct {
	// Model is the admin's embedding model ("" when none is chosen).
	Model string
	// ModelOK and VectorsOK: the last call to each went well (true
	// before any call).
	ModelOK, VectorsOK bool
	// Problem says in words what does not work; "" when all is well.
	Problem string
}

// MeaningHealth reports the meaning leg's state from its clients' last
// calls: no probe is sent, so a settings page polling it costs nothing.
func (s *Service) MeaningHealth(ctx context.Context) Health {
	emb, vec, err := s.meaning(ctx)
	switch {
	case err != nil:
		return Health{Problem: "The search settings could not be read."}
	case vec == nil:
		return Health{Problem: "Search by meaning is not set up on this server."}
	}
	h := Health{Model: emb.Model(), ModelOK: emb.Healthy(), VectorsOK: vec.Healthy()}
	switch {
	case !h.ModelOK:
		h.Problem = "The embedding model is not answering."
	case !h.VectorsOK:
		h.Problem = "The vector store is not answering."
	}
	return h
}
