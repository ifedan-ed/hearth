package index

import (
	"strconv"
	"strings"
	"time"

	"hearth/internal/vectors"
)

// The permission filter (docs/copilot-v2.md C1, "Permissions, exactly",
// layer 1): what a person may read now, from their sources' areas, as one
// value turned into SQL for the word leg and into a Qdrant filter for the
// meaning leg by the two functions below, so the legs cannot disagree.
// It narrows before anything is ranked; it is not the last word: every
// hit is checked again by its source (layer 2) before its text is read
// (layer 3).

// filter is one search's narrowing.
type filter struct {
	// whole scopes, folders of scopes (subScopes[i] with subDirs[i]), and
	// single documents ("kind:ref").
	whole     []string
	subScopes []string
	subDirs   []int64
	refs      []string
	kinds     []string
	mimes     []string
	notMimes  []string
	after     *time.Time
	before    *time.Time
	person    string
	// depth is how many parts each finder ranks before fusion: legDepth,
	// or pagedDepth for a search paged through (Query.Paged); see legs().
	depth int
}

// legs is the filter's depth: how many parts a finder ranks (legDepth
// when the filter was built without a query, as the tests' and
// Similar's are).
func (f filter) legs() int {
	if f.depth == 0 {
		return legDepth
	}
	return f.depth
}

// newFilter builds the filter from the person's areas and the query's
// narrowing.
func newFilter(areas []Area, q Query) filter {
	f := filter{whole: []string{}, subScopes: []string{}, subDirs: []int64{}, refs: []string{}, kinds: nonNilS(q.Kinds), mimes: nonNilS(q.Mimes), notMimes: nonNilS(q.NotMimes),
		person: strings.ToLower(strings.TrimSpace(q.Person))}
	for _, a := range areas {
		switch {
		case a.Ref != "":
			f.refs = append(f.refs, a.Kind+":"+a.Ref)
		case a.Dir != 0:
			f.subScopes, f.subDirs = append(f.subScopes, a.Scope), append(f.subDirs, a.Dir)
		default:
			f.whole = append(f.whole, a.Scope)
		}
	}
	if !q.After.IsZero() {
		f.after = &q.After
	}
	if !q.Before.IsZero() {
		f.before = &q.Before
	}
	f.depth = legDepth
	if q.Paged {
		f.depth = pagedDepth
	}
	return f
}

// empty: the person may read nothing (no search is needed).
func (f filter) empty() bool {
	return len(f.whole) == 0 && len(f.subScopes) == 0 && len(f.refs) == 0
}

// sql is the filter as a condition on index_docs (alias d), its
// arguments numbered from first; it returns the condition and the
// arguments in order.
func (f filter) sql(first int) (string, []any) {
	n := func(i int) string { return "$" + strconv.Itoa(first+i) }
	cond := "(d.scope = ANY(" + n(0) + "::text[]) OR (d.kind || ':' || d.ref) = ANY(" + n(1) + "::text[])" +
		" OR EXISTS (SELECT 1 FROM unnest(" + n(2) + "::text[], " + n(3) + "::bigint[]) AS a (s, dir)" +
		" WHERE d.scope = a.s AND d.dirs @> ARRAY[a.dir]))" +
		" AND (cardinality(" + n(4) + "::text[]) = 0 OR d.kind = ANY(" + n(4) + "::text[]))" +
		" AND (" + n(5) + "::timestamptz IS NULL OR d.doc_date >= " + n(5) + "::timestamptz)" +
		" AND (" + n(6) + "::timestamptz IS NULL OR d.doc_date < " + n(6) + "::timestamptz)" +
		" AND (" + n(7) + "::text = '' OR " + n(7) + "::text = ANY(d.people))" +
		" AND (cardinality(" + n(8) + "::text[]) = 0 OR d.mime = ANY(" + n(8) + "::text[]))" +
		" AND NOT d.mime = ANY(" + n(9) + "::text[])"
	return cond, []any{f.whole, f.refs, f.subScopes, f.subDirs, f.kinds, f.after, f.before, f.person, f.mimes, f.notMimes}
}

// searches are the filter as Qdrant searches, one per tenant
// (docs/copilot-v2.md, "Meaning: one collection, a graph per scope"). The
// content collection keeps a graph per scope and none across scopes, so
// a search that names several scopes at once has no graph built for it
// and Qdrant's answer is rougher (0.975 of an exact search's first ten
// against 0.998, docs/performance.md). Instead each scope the person reads in is asked
// alone, in one request: the whole scope (their home, a team folder, a
// library), or the folders of it shared with them (dirs); and the single
// files shared with them are one more search by their refs (a handful of
// points, which Qdrant reads exactly through the ref index). The caller
// merges the lists by score.
func (f filter) searches(limit int, minScore float64) []vectors.Search {
	// What every search keeps besides its place.
	var narrow []any
	if len(f.kinds) > 0 {
		narrow = append(narrow, vectors.MatchAny("kind", f.kinds))
	}
	if f.after != nil || f.before != nil {
		r := map[string]any{}
		if f.after != nil {
			r["gte"] = f.after.Unix()
		}
		if f.before != nil {
			r["lt"] = f.before.Unix()
		}
		narrow = append(narrow, map[string]any{"key": "date", "range": r})
	}
	if f.person != "" {
		narrow = append(narrow, vectors.Match("people", f.person))
	}
	search := func(place ...any) vectors.Search {
		return vectors.Search{Filter: vectors.Filter{Must: append(place, narrow...)}, Limit: limit, MinScore: minScore}
	}
	var out []vectors.Search
	whole := map[string]bool{}
	for _, sc := range f.whole {
		if !whole[sc] {
			whole[sc] = true
			out = append(out, search(vectors.Match("scope", sc)))
		}
	}
	// Shared folders, grouped by their scope (several folders of one
	// person's home are one search); a scope read whole already covers
	// its folders.
	var order []string
	dirs := map[string][]int64{}
	for i, sc := range f.subScopes {
		if whole[sc] {
			continue
		}
		if _, ok := dirs[sc]; !ok {
			order = append(order, sc)
		}
		dirs[sc] = append(dirs[sc], f.subDirs[i])
	}
	for _, sc := range order {
		out = append(out, search(vectors.Match("scope", sc), vectors.MatchAny("dirs", dirs[sc])))
	}
	if len(f.refs) > 0 {
		out = append(out, search(vectors.MatchAny("ref", f.refs)))
	}
	return out
}
