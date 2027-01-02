package references

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"hearth/internal/csl"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Merging duplicates (docs/plans/references-folders.md, 2): the records
// of a group become one, keeping the best of each field. The screen first
// asks for a MergePlan (the records, the one to keep, and for each field
// where they differ the values with the best one picked), shows the
// choices, and sends Merge with the person's picks. The others go to the
// trash whole, and their keys name the kept record from then on
// (ref_item_aliases), so citations in documents still find it.

// maxMerge bounds a merge: a duplicate group is a handful of records.
const maxMerge = 50

// MergeOption is one record's value of a field.
type MergeOption struct {
	From int64 `json:"from"`
	// Value is the value as a person reads it (names listed, a date as
	// year-month-day, long text cut).
	Value string `json:"value"`
}

// MergeField is a field the records disagree on, with each distinct
// value (the first record holding it named) and the one picked.
type MergeField struct {
	Field   string        `json:"field"`
	Options []MergeOption `json:"options"`
	Pick    int64         `json:"pick"`
}

// MergePlan is what merging these records would do.
type MergePlan struct {
	Records []Record `json:"records"`
	// Keep is the record that stays (the fullest, then the oldest).
	Keep int64 `json:"keep"`
	// Fields the records disagree on, with the best value picked.
	Fields []MergeField `json:"fields"`
	// Filled: fields only the others have, taken as they are.
	Filled []string `json:"filled"`
}

// MergeRequest merges records: Keep stays, the others go to the trash.
type MergeRequest struct {
	IDs  []int64 `json:"ids" minItems:"2" maxItems:"50"`
	Keep int64   `json:"keep"`
	// Picks: for a field, the record whose value is kept (from the
	// plan's options); a field not named takes the plan's pick.
	Picks map[string]int64 `json:"picks,omitempty"`
}

// mergeSet is the records of a merge, read and checked.
type mergeSet struct {
	recs   []Record
	fields []map[string]json.RawMessage // each record's CSL, by variable
}

// readMerge reads the records with get (all of the library, none in the
// trash).
func readMerge(ids []int64, get func(id int64) (Record, error)) (mergeSet, error) {
	ids = uniq(ids)
	if len(ids) < 2 || len(ids) > maxMerge {
		return mergeSet{}, fault.Invalid("references_merge", fmt.Sprintf("Merge 2 to %d references", maxMerge))
	}
	var m mergeSet
	for _, id := range ids {
		r, err := get(id)
		if err != nil {
			return mergeSet{}, err
		}
		if r.Trashed {
			return mergeSet{}, fault.Invalid("references_merge", "A reference in the trash cannot be merged")
		}
		raw, err := json.Marshal(r.CSL)
		if err != nil {
			return mergeSet{}, err
		}
		var f map[string]json.RawMessage
		if err := json.Unmarshal(raw, &f); err != nil {
			return mergeSet{}, err
		}
		delete(f, "id")
		m.recs = append(m.recs, r)
		m.fields = append(m.fields, f)
	}
	return m, nil
}

// PlanMerge says what merging the records would do, keeping keep (0:
// the fullest record).
func (s *Service) PlanMerge(ctx context.Context, a Actor, g Grant, ids []int64, keepID int64) (MergePlan, error) {
	m, err := readMerge(ids, func(id int64) (Record, error) { return s.Get(ctx, a, g, id) })
	if err != nil {
		return MergePlan{}, err
	}
	keep := m.fullest()
	if keepID != 0 {
		if keep = slices.IndexFunc(m.recs, func(r Record) bool { return r.ID == keepID }); keep < 0 {
			return MergePlan{}, fault.Invalid("references_merge", "The reference to keep is not among those merged")
		}
	}
	fields, filled := m.plan(keep)
	return MergePlan{Records: m.recs, Keep: m.recs[keep].ID, Fields: fields, Filled: filled}, nil
}

// fullest is the place of the record to keep: the most variables filled,
// then the most said in them (full names, an abstract), then the oldest.
func (m mergeSet) fullest() int {
	size := func(i int) int {
		n := 0
		for _, v := range m.fields[i] {
			n += len(v)
		}
		return n
	}
	best := 0
	for i := range m.recs {
		n, b := len(m.fields[i]), len(m.fields[best])
		switch {
		case n != b:
			if n > b {
				best = i
			}
		case size(i) != size(best):
			if size(i) > size(best) {
				best = i
			}
		case m.recs[i].Created.Before(m.recs[best].Created):
			best = i
		}
	}
	return best
}

// plan works out, with record keep kept, each field the records disagree
// on (distinct values, best picked) and the fields only others fill.
func (m mergeSet) plan(keep int) ([]MergeField, []string) {
	// Empty lists, never nil: the screen reads both as lists.
	fields := []MergeField{}
	filled := []string{}
	for _, name := range m.names() {
		var opts []MergeOption
		var places []int
		for i, f := range m.fields {
			v, ok := f[name]
			if !ok || empty(v) || slices.ContainsFunc(places, func(j int) bool { return sameValue(m.fields[j][name], v) }) {
				continue
			}
			opts = append(opts, MergeOption{From: m.recs[i].ID, Value: shown(name, v)})
			places = append(places, i)
		}
		switch {
		case len(opts) == 0:
		case len(opts) == 1:
			if !m.holds(keep, name) {
				filled = append(filled, name)
			}
		default:
			pick := best(name, m.fields, places, keep)
			fields = append(fields, MergeField{Field: name, Options: opts, Pick: m.recs[pick].ID})
		}
	}
	return fields, filled
}

// holds says record i has a value for the field.
func (m mergeSet) holds(i int, name string) bool {
	v, ok := m.fields[i][name]
	return ok && !empty(v)
}

// names is every variable any of the records has, the type first and the
// rest in CSL's order of importance for a citation, then by name.
func (m mergeSet) names() []string {
	set := map[string]bool{}
	for _, f := range m.fields {
		for k := range f {
			set[k] = true
		}
	}
	order := []string{"type", "title", "author", "editor", "container-title", "container-title-short", "issued", "volume", "issue",
		"page", "DOI", "PMID", "PMCID", "ISBN", "ISSN", "URL", "publisher", "publisher-place", "edition", "abstract"}
	var out []string
	for _, k := range order {
		if set[k] {
			out = append(out, k)
			delete(set, k)
		}
	}
	var rest []string
	for k := range set {
		rest = append(rest, k)
	}
	slices.Sort(rest)
	return append(out, rest...)
}

// best is the place of the record whose value of the field to keep,
// among places (the records with distinct values): the fuller author
// list, the fuller date when the years agree, the longer abstract and
// journal title; otherwise the kept record's, or the first.
func best(name string, fields []map[string]json.RawMessage, places []int, keep int) int {
	pick := places[0]
	if slices.Contains(places, keep) {
		pick = keep
	}
	better := func(score func(json.RawMessage) int) int {
		b, bs := pick, score(fields[pick][name])
		for _, i := range places {
			if s := score(fields[i][name]); s > bs {
				b, bs = i, s
			}
		}
		return b
	}
	switch name {
	case "author", "editor":
		// More names first (a list cut at "et al." loses), then fuller
		// given names (Jane over J).
		return better(func(v json.RawMessage) int {
			var ns []csl.Name
			_ = json.Unmarshal(v, &ns)
			given := 0
			for _, n := range ns {
				given += min(utf8.RuneCountInString(n.Given), 20)
			}
			return len(ns)*1000 + given
		})
	case "issued":
		// Day over month over year, when the years agree with the kept
		// record's; another year is a person's choice.
		year := dateOf(fields[pick][name]).Year()
		return better(func(v json.RawMessage) int {
			d := dateOf(v)
			if d.Year() != year || len(d.DateParts) == 0 {
				return 0
			}
			return len(d.DateParts[0])
		})
	case "abstract", "container-title":
		return better(func(v json.RawMessage) int { return utf8.RuneCount(v) })
	}
	return pick
}

func dateOf(v json.RawMessage) *csl.Date {
	var d csl.Date
	_ = json.Unmarshal(v, &d)
	return &d
}

// empty says a value holds nothing ("", [], {}, null).
func empty(v json.RawMessage) bool {
	t := bytes.TrimSpace(v)
	return len(t) == 0 || string(t) == `""` || string(t) == "[]" || string(t) == "{}" || string(t) == "null"
}

// sameValue compares two values as JSON, ignoring case and spacing of
// plain text ("Lancet" and "lancet" are one value).
func sameValue(a, b json.RawMessage) bool {
	var sa, sb string
	if json.Unmarshal(a, &sa) == nil && json.Unmarshal(b, &sb) == nil {
		return strings.EqualFold(strings.Join(strings.Fields(sa), " "), strings.Join(strings.Fields(sb), " "))
	}
	return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
}

// shown is a value as a person reads it in the merge's choices.
func shown(name string, v json.RawMessage) string {
	switch name {
	case "author", "editor":
		var ns []csl.Name
		if json.Unmarshal(v, &ns) == nil {
			parts := make([]string, 0, min(len(ns), 6))
			for _, n := range ns[:min(len(ns), 6)] {
				parts = append(parts, n.String())
			}
			s := strings.Join(parts, ", ")
			if len(ns) > 6 {
				s += fmt.Sprintf(" and %d more", len(ns)-6)
			}
			return s
		}
	case "issued", "accessed":
		d := dateOf(v)
		if len(d.DateParts) > 0 {
			var parts []string
			for _, p := range d.DateParts[0] {
				parts = append(parts, fmt.Sprint(p))
			}
			return strings.Join(parts, "-")
		}
		return strings.TrimSpace(d.Raw + " " + d.Literal)
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		s = string(v)
	}
	if r := []rune(s); len(r) > 400 {
		s = string(r[:400]) + "…"
	}
	return s
}

// Merge merges the records into req.Keep: each field from the record
// picked (req.Picks, else the plan's), the fields only others have,
// every tag, extra field, collection, note and linked file; the others
// go to the trash and their keys name the kept record.
func (s *Service) Merge(ctx context.Context, a Actor, g Grant, req MergeRequest) (Record, error) {
	err := s.tx(ctx, func(q *store.Queries) error { return s.merge(ctx, q, g, req) })
	if err != nil {
		return Record{}, err
	}
	return s.Get(ctx, a, g, req.Keep)
}

// merge is Merge's transaction.
func (s *Service) merge(ctx context.Context, q *store.Queries, g Grant, req MergeRequest) error {
	// The records are held while they are read and written: an edit made
	// meanwhile is in the merge or comes after it, and of two merges of the
	// same records at once the second finds one in the trash.
	if err := q.LockRefItems(ctx, store.LockRefItemsParams{Ids: req.IDs, LibraryID: g.Library}); err != nil {
		return err
	}
	m, err := readMerge(req.IDs, func(id int64) (Record, error) { return s.stored(ctx, q, g, id) })
	if err != nil {
		return err
	}
	keep := slices.IndexFunc(m.recs, func(r Record) bool { return r.ID == req.Keep })
	if keep < 0 {
		return fault.Invalid("references_merge", "The reference to keep is not among those merged")
	}
	fields, _ := m.plan(keep)
	at := map[int64]int{}
	for i, r := range m.recs {
		at[r.ID] = i
	}
	merged := map[string]json.RawMessage{}
	for k, v := range m.fields[keep] {
		merged[k] = v
	}
	// Fields only others have.
	for _, name := range m.names() {
		if _, ok := merged[name]; ok && !empty(merged[name]) {
			continue
		}
		for _, f := range m.fields {
			if v, ok := f[name]; ok && !empty(v) {
				merged[name] = v
				break
			}
		}
	}
	// Fields they disagree on: the person's pick, else the plan's.
	for _, f := range fields {
		from := f.Pick
		if p, ok := req.Picks[f.Field]; ok {
			if !slices.ContainsFunc(f.Options, func(o MergeOption) bool { return o.From == p }) {
				return fault.Invalid("references_merge", "Pick "+f.Field+" from one of the references' values")
			}
			from = p
		}
		merged[f.Field] = m.fields[at[from]][f.Field]
	}
	shortTitle(merged, m.fields)
	raw, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	var it csl.Item
	if err := json.Unmarshal(raw, &it); err != nil {
		return err
	}
	if err := checkItem(&it); err != nil {
		return err
	}
	it.ID = m.recs[keep].Key
	var tags []string
	extra := map[string]string{}
	var others []int64
	for i, r := range m.recs {
		tags = append(tags, r.Tags...)
		for k, v := range r.Extra {
			if _, ok := extra[k]; !ok || i == keep {
				extra[k] = v
			}
		}
		if i != keep {
			others = append(others, r.ID)
		}
	}
	extra = cleanExtra(extra)
	extraJSON, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	id := m.recs[keep].ID
	if err := q.RefMergeCollections(ctx, store.RefMergeCollectionsParams{Keep: id, Others: others}); err != nil {
		return err
	}
	if err := q.RefMergeNotes(ctx, store.RefMergeNotesParams{Keep: id, Others: others}); err != nil {
		return err
	}
	if err := q.RefMergeFiles(ctx, store.RefMergeFilesParams{Keep: id, Others: others}); err != nil {
		return err
	}
	if err := q.RefMergeAliases(ctx, store.RefMergeAliasesParams{Keep: id, Others: others}); err != nil {
		return err
	}
	if err := q.RefTrashItems(ctx, store.RefTrashItemsParams{Ids: others, LibraryID: g.Library}); err != nil {
		return err
	}
	// Written last: the copied notes feed its search text.
	if err := s.rewrite(ctx, q, id, it, extraJSON, cleanTags(tags)); err != nil {
		return err
	}
	// What the person picked stands, as an edit does (Update).
	return q.RefCheckEdited(ctx, store.RefCheckEditedParams{ID: id, Reset: identOf(m.recs[keep].CSL, m.recs[keep].Extra) != identOf(it, extra)})
}

// shortTitle keeps a journal's abbreviation as the short title when the
// full title was kept and the abbreviation was another record's title
// (PubMed's "N Engl J Med" beside Crossref's "New England Journal of
// Medicine").
func shortTitle(merged map[string]json.RawMessage, fields []map[string]json.RawMessage) {
	if v, ok := merged["container-title-short"]; ok && !empty(v) {
		return
	}
	var kept string
	if json.Unmarshal(merged["container-title"], &kept) != nil || kept == "" {
		return
	}
	for _, f := range fields {
		var t string
		if json.Unmarshal(f["container-title"], &t) == nil && t != "" && len(t) < len(kept) {
			merged["container-title-short"] = f["container-title"]
			return
		}
	}
}

// uniq is the ids each once, in order.
func uniq(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
