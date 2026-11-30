package index

import (
	"context"
	"sort"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/signals"
)

// Personal ranking (docs/plans/one-index.md, step d): after the finders'
// orders are fused, what the person works with rises among near-equals.
//
// A candidate's fused score is multiplied by
//
//	1 + ownGain * s/(s + ownHalf) + peopleGain * p/(p + peopleHalf)
//
// where s is the person's faded count on the document itself (opened,
// edited, shared: internal/signals) and p the highest faded count among
// the people the document names (its owner, a mail's correspondents, a
// meeting's attendees).
//
// Why this shape:
//   - Both terms saturate, so the most a document can gain is 14 %
//     however much it is used. Reciprocal-rank scores of neighbours
//     differ by one or two per cent (1/61 against 1/62), so a document
//     the person edited last week overtakes its namesakes; and a
//     document found by one finder only can never be lifted over one
//     that both sides (words, meaning) ranked in their first forty, since being found
//     by both doubles the score and 14 % does not (TestBoostIsCapped).
//   - It multiplies and never adds: something the search did not find
//     gains nothing.
//   - With no signals every factor is exactly 1 and the order is the
//     fused order, bit for bit (TestNoSignalsSameOrder): the evaluation's
//     scores cannot move by it.
//
// Cost: one statement on the candidates (at most a few hundred ids)
// reading the person's own rows by primary key. A failure is logged and
// the fused order stands: ranking help must never fail a search.
const (
	ownGain    = 0.10
	ownHalf    = 2.0
	peopleGain = 0.04
	peopleHalf = 3.0
)

// boost is the factor a document's score is multiplied by.
func boost(own, people float64) float64 {
	return 1 + ownGain*own/(own+ownHalf) + peopleGain*people/(people+peopleHalf)
}

// SignalsOn says whether personal ranking is on: the content index is
// on and the admins did not switch personal ranking off. The recorder
// (internal/signals) asks it before every write and read.
func (s *Service) SignalsOn(ctx context.Context) bool {
	if s == nil {
		return false
	}
	set, err := s.settings(ctx)
	return err == nil && set.Enabled && set.Signals
}

// personal reorders the fused candidates by the person's signals.
func (s *Service) personal(ctx context.Context, userID int64, order []fused) []fused {
	if len(order) == 0 || !s.SignalsOn(ctx) {
		return order
	}
	ids := make([]int64, len(order))
	for i, c := range order {
		ids[i] = c.doc
	}
	rows, err := s.q.IndexSignals(ctx, store.IndexSignalsParams{UserID: userID, Ids: ids, Now: time.Now(), HalfLife: signals.HalfLife.Seconds()})
	if err != nil {
		s.Log.WarnContext(ctx, "index: personal ranking unavailable; the fused order stands", "err", err)
		return order
	}
	if len(rows) == 0 {
		return order
	}
	factor := make(map[int64]float64, len(rows))
	for _, r := range rows {
		factor[r.ID] = boost(r.Own, r.People)
	}
	return rerank(order, factor)
}

// rerank multiplies the scores by their factors (1 when a document has
// none) and sorts again, equal scores keeping their fused order.
func rerank(order []fused, factor map[int64]float64) []fused {
	for i := range order {
		if f, ok := factor[order[i].doc]; ok {
			order[i].score *= f
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].score > order[j].score })
	return order
}
