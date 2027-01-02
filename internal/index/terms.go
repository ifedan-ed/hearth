package index

import (
	"context"
	"math"
	"sync"
	"time"
)

// The word finder's words and their weights.
//
// A part is ranked by the rarity of the query's words it holds (each word
// weighs ln(1 + 1/f), f the share of parts holding it: BM25's inverse
// document frequency), then, among parts of equal weight, by Postgres's
// ts_rank (how often, for its length). On the evaluation corpus this
// ranked as well as Qdrant's BM25 and best of the Postgres rankings tried
// (docs/performance.md, "Content index: word finders compared"): a rare
// word (a code, a name) outweighs any number of common ones.
//
// The shares come free from Postgres's own statistics of the column
// (pg_stats.most_common_elems, which ANALYZE keeps for a tsvector): the
// common words with their shares; a word not listed is rarer than the
// rarest listed. So weighing costs no counting at search time, only one
// read of the statistics every few minutes. Before the first ANALYZE
// (a new, small index) every word weighs the same.
//
// For speed, once the index is large a word in more than a tenth of the
// parts is left out of the query (unless every word is that common): it
// would match most of the index, and ranking tens of thousands of parts
// is what made a search slow (400 ms on 10 000 parts of the speed test,
// against a 300 ms budget at 100 000), while its weight is near nothing.
//
// The statistics are the server's (every person's parts), used only to
// weigh words; no share or weight reaches anyone.

const (
	// pruneFrom: below this many parts every word is kept.
	pruneFrom = 5000
	// commonShare: a word in more than this share of parts is common.
	commonShare = 0.10
	// termsTTL: how long the statistics are reused.
	termsTTL = 5 * time.Minute
)

// termStats caches the column's statistics.
type termStats struct {
	mu sync.Mutex
	at time.Time
	termShares
}

// termShares are the statistics, read whole and then left as they are.
type termShares struct {
	total int64
	share map[string]float64
	// rarest is the share of the rarest listed word: a word not listed
	// is taken as half of it.
	rarest float64
}

// term is one of the query's lexemes and its weight.
type term struct {
	lexeme string
	weight float64
}

// wordTerms are the query's words as the word finder uses them: its
// lexemes (stemmed, stop words out) with their weights, the common ones
// left out once the index is large.
func (s *Service) wordTerms(ctx context.Context, text string) ([]term, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT unnest(tsvector_to_array(to_tsvector('english', $1)))`, text)
	if err != nil {
		return nil, err
	}
	var lexemes []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			rows.Close()
			return nil, err
		}
		lexemes = append(lexemes, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(lexemes) == 0 {
		return nil, err
	}
	st, err := s.termStats(ctx)
	if err != nil {
		return nil, err
	}
	all, rare := make([]term, 0, len(lexemes)), []term{}
	for _, l := range lexemes {
		share, listed := st.share[l]
		if !listed {
			share = st.rarest / 2
		}
		t := term{lexeme: l, weight: 1}
		if share > 0 {
			t.weight = math.Log(1 + 1/share)
		}
		all = append(all, t)
		if st.total < pruneFrom || share <= commonShare {
			rare = append(rare, t)
		}
	}
	if len(rare) == 0 {
		return all, nil
	}
	return rare, nil
}

// termStats reads the parts' word statistics, cached.
func (s *Service) termStats(ctx context.Context) (termShares, error) {
	s.terms.mu.Lock()
	defer s.terms.mu.Unlock()
	if time.Since(s.terms.at) < termsTTL {
		return s.terms.termShares, nil
	}
	var total float64
	if err := s.Pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'index_parts'`).Scan(&total); err != nil {
		return termShares{}, err
	}
	share := map[string]float64{}
	var elems []string
	var freqs []float32
	err := s.Pool.QueryRow(ctx, `SELECT most_common_elems::text::text[], most_common_elem_freqs FROM pg_stats
		WHERE tablename = 'index_parts' AND attname = 'tsv'`).Scan(&elems, &freqs)
	rarest := 0.0
	if err == nil && len(freqs) >= len(elems)+2 {
		for i, e := range elems {
			share[e] = float64(freqs[i])
		}
		// After the words' own shares come the lowest and highest share.
		rarest = float64(freqs[len(elems)])
	}
	s.terms.at, s.terms.termShares = time.Now(), termShares{total: int64(max(total, 0)), share: share, rarest: rarest}
	return s.terms.termShares, nil
}
