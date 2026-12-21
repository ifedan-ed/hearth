package references

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"hearth/internal/csl"
	"hearth/internal/db/store"
)

// Duplicates (docs/plans/references-folders.md, 2; decisions.md,
// "References: duplicates and merging").
//
// Certain: the same DOI, the same PMID, the same ISBN between two books,
// or the same folded title (12 characters or more) with the same year and
// first author, unless the two carry different DOIs or different PMIDs
// (two papers with one title: a reply, a corrected version). Imports skip
// on these only, and on an identifier only when the titles agree too
// (sameTitle): a wrong DOI or PMID in a file never files another paper.
// Where one of the two has no identifier (a thesis, a report, a chapter
// from a reference file), a title written a little differently counts
// too: close (closeTitle), with matching numbers, the same year and a
// first author's family name spelt alike (sameSurname) (alike; Maintainer,
// 2026-12-15). An identifier its source says names another paper
// (check.go, mismatch) is no key at all.
//
// Possible: the same long title (30 or more) and first author with years
// one apart (online first and print), or the same long title and year
// where one copy has no authors. Shown apart in Duplicates for a person to
// judge; never used to skip a record.

// dupKeys are what makes two records the same paper.
type dupKeys struct {
	DOI, PMID string
	// ISBN counts only between books (Book): a chapter or a conference
	// paper carries its book's ISBN.
	ISBN   []string
	Book   bool
	Title  string
	Year   int
	Author string
}

// minTitleKey: folded titles shorter than this never match by title
// ("Asthma", "Editorial"); minPossibleTitle: nor, shorter than this, as a
// possible match with another year or no authors.
const (
	minTitleKey      = 12
	minPossibleTitle = 30
	maxPossibleSet   = 50
)

func keysOf(it csl.Item) dupKeys {
	d := derive(it, nil, nil)
	k := dupKeys{DOI: deref(d.DOI), PMID: deref(d.PMID), ISBN: d.ISBN, Book: isBook(it.Type), Title: d.TitleKey, Author: d.FirstAuthor}
	if d.Year != nil {
		k.Year = int(*d.Year)
	}
	return k
}

// keysOfRow is a stored record's keys (RefDuplicateKeys); a record whose
// identifier names another paper has none.
func keysOfRow(r store.RefDuplicateKeysRow) dupKeys {
	k := dupKeys{DOI: deref(r.Doi), PMID: deref(r.Pmid), ISBN: r.Isbn, Book: isBook(r.Type), Title: r.TitleKey, Author: r.FirstAuthor}
	if r.CheckState == checkMismatch {
		k.DOI, k.PMID, k.ISBN = "", "", nil
	}
	if r.Year != nil {
		k.Year = int(*r.Year)
	}
	return k
}

// noIDs says the record has no identifier that names it (an ISBN names
// a book only).
func (k dupKeys) noIDs() bool { return k.DOI == "" && k.PMID == "" && !(k.Book && len(k.ISBN) > 0) }

// fuzzy says the record can be matched by alike: a title long enough to
// judge, a year and a first author.
func (k dupKeys) fuzzy() bool { return len(k.Title) >= minTitleKey && k.Year > 0 && k.Author != "" }

// alike says two records are one paper though their titles are not
// written alike to the letter: one of them has no identifier, neither
// identifier differs, the titles are close, the years the same and the
// first authors' family names alike.
func alike(a, b dupKeys) bool {
	return nearly(&a, &b) && (a.Title == b.Title || dice(a.Title, b.Title) >= minCloseDice)
}

// nearly is alike without the titles' letter pairs, the costly part,
// which the caller compares after (Duplicates keeps each record's pairs).
func nearly(a, b *dupKeys) bool {
	return (a.noIDs() || b.noIDs()) && a.fuzzy() && b.fuzzy() && a.Year == b.Year && !differ(*a, *b) &&
		closeLength(a.Title, b.Title) && sameSurname(a.Author, b.Author) && sameNumbers(a.Title, b.Title)
}

// block is a bucket of records alike may match: the year and one end of
// the first author's family name. A record is in two, by the name's first
// letter and by its last: two names one slip apart, or one ending the
// other, share at least one of them (two slips, one at each end, are
// missed), so only records in the same buckets are compared (a library of 10,000 had 280 records a year to
// compare each with, and Duplicates took seven times as long).
type block struct {
	year int
	end  byte // 'a' or 'z': which end of the name
	r    rune
}

// blocks are the two buckets of a record that fuzzy allows.
func (k dupKeys) blocks() [2]block {
	first, _ := utf8.DecodeRuneInString(k.Author)
	last, _ := utf8.DecodeLastRuneInString(k.Author)
	return [2]block{{k.Year, 'a', first}, {k.Year, 'z', last}}
}

// The bounds of a close title: the shorter at least minCloseLength of
// the longer, and minCloseDice of their letter pairs shared. A typing
// slip, a dropped "the" or a hyphen pass; "... through 6 months" against
// the paper it follows does not.
const (
	minCloseLength = 0.85
	minCloseDice   = 0.9
)

// closeTitle says two folded titles are one title written a little
// differently.
func closeTitle(a, b string) bool {
	if a == b {
		return a != ""
	}
	return closeLength(a, b) && sameNumbers(a, b) && dice(a, b) >= minCloseDice
}

// A change from part 1 to part 2 or from 6 to 12 months can leave almost
// all letter pairs intact. Without a shared identifier, keep these papers
// separate. Compare each run of digits in order, without allocating a list
// for every pair of candidate titles.
func sameNumbers(a, b string) bool {
	if a == b {
		return true
	}
	next := func(s string) (number, rest string) {
		start := -1
		for i, r := range s {
			if unicode.IsDigit(r) {
				if start < 0 {
					start = i
				}
			} else if start >= 0 {
				return s[start:i], s[i:]
			}
		}
		if start >= 0 {
			return s[start:], ""
		}
		return "", ""
	}
	for {
		x, restA := next(a)
		y, restB := next(b)
		if x != y {
			return false
		}
		if x == "" {
			return true
		}
		a, b = restA, restB
	}
}

// closeLength says the shorter title is at least minCloseLength of the
// longer: the cheap half of closeTitle, asked first.
func closeLength(a, b string) bool {
	la, lb := float64(len(a)), float64(len(b))
	return min(la, lb) >= minCloseLength*max(la, lb)
}

// sameSurname says two folded family names are one person's: the same,
// one ending the other ("vanderberg" and "berg"), or a slip apart (one
// letter in names of four or more, two in names of nine or more).
// Names under four letters must be the same.
func sameSurname(a, b string) bool {
	if a == b {
		return true
	}
	short := min(len(a), len(b))
	if short < 4 {
		return false
	}
	if strings.HasSuffix(a, b) || strings.HasSuffix(b, a) {
		return true
	}
	most := 1
	if short >= 9 {
		most = 2
	}
	return editsWithin(a, b, most)
}

// editsWithin says a and b are at most n single-letter edits apart
// (Levenshtein distance), stopping early once a row is past n.
func editsWithin(a, b string, n int) bool {
	if d := utf8.RuneCountInString(a) - utf8.RuneCountInString(b); d > n || -d > n {
		return false
	}
	// Names are short: the runes and the two rows live on the stack.
	var abuf, bbuf [32]rune
	var pbuf, cbuf [33]int
	ra, rb := abuf[:0], bbuf[:0]
	for _, r := range a {
		ra = append(ra, r)
	}
	for _, r := range b {
		rb = append(rb, r)
	}
	prev, cur := pbuf[:0], cbuf[:0]
	for range len(rb) + 1 {
		prev, cur = append(prev, 0), append(cur, 0)
	}
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		best := cur[0]
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			best = min(best, cur[j])
		}
		if best > n {
			return false
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)] <= n
}

// isBook: the CSL types an ISBN names the whole of.
func isBook(t string) bool { return t == "book" }

// titleSig is the key a certain title match is made on.
func (k dupKeys) titleSig() string {
	if len(k.Title) < minTitleKey {
		return ""
	}
	return k.Title + "|" + strconv.Itoa(k.Year) + "|" + k.Author
}

// differ says the two records carry different identifiers of one kind,
// so a matching title does not make them one paper.
func differ(a, b dupKeys) bool {
	return a.DOI != "" && b.DOI != "" && a.DOI != b.DOI || a.PMID != "" && b.PMID != "" && a.PMID != b.PMID
}

// possibly says two records with the same long title may be one paper
// though not certainly: years one apart with the same first author, or
// the same year where one has no authors.
func possibly(a, b dupKeys) bool {
	if len(a.Title) < minPossibleTitle || a.Title != b.Title || differ(a, b) {
		return false
	}
	switch {
	case a.Author != "" && a.Author == b.Author:
		return a.Year > 0 && b.Year > 0 && (a.Year-b.Year == 1 || b.Year-a.Year == 1)
	case (a.Author == "") != (b.Author == ""):
		return a.Year == b.Year
	}
	return false
}

// dupIndex finds which record of a library a new one duplicates
// (imports and lookups); ids may be negative for records not yet stored.
type dupIndex struct {
	byDOI, byPMID, byISBN map[string]int64
	byTitle               map[string][]int64
	// byBlock: the records alike can match, by their buckets.
	byBlock map[block][]int64
	keys    map[int64]dupKeys
}

func newDupIndex() *dupIndex {
	return &dupIndex{byDOI: map[string]int64{}, byPMID: map[string]int64{}, byISBN: map[string]int64{},
		byTitle: map[string][]int64{}, byBlock: map[block][]int64{}, keys: map[int64]dupKeys{}}
}

// dupIndexOf reads every record of the library into the index.
func dupIndexOf(ctx context.Context, q *store.Queries, lib int64) (*dupIndex, error) {
	rows, err := q.RefDuplicateKeys(ctx, lib)
	if err != nil {
		return nil, err
	}
	x := newDupIndex()
	for _, r := range rows {
		x.add(r.ID, keysOfRow(r))
	}
	return x, nil
}

// addIndex keeps the full duplicate index for multi-record imports.
// For one paper the database can discard most of the library before
// sending the keys. find still decides among all possible matches.
func addIndex(ctx context.Context, q *store.Queries, lib int64, n int, first csl.Item) (*dupIndex, error) {
	if n > 1 {
		return dupIndexOf(ctx, q, lib)
	}
	k := keysOf(first)
	arg := store.RefDuplicateCandidatesParams{LibraryID: lib, Doi: k.DOI, Pmid: k.PMID, TitleKey: k.Title}
	if k.fuzzy() {
		arg.FuzzyYear = int32(k.Year)
	}
	if k.Book {
		arg.Isbn = k.ISBN
	}
	rows, err := q.RefDuplicateCandidates(ctx, arg)
	if err != nil {
		return nil, err
	}
	x := newDupIndex()
	for _, row := range rows {
		x.add(row.ID, keysOfRow(store.RefDuplicateKeysRow(row)))
	}
	return x, nil
}

func (x *dupIndex) add(id int64, k dupKeys) {
	x.keys[id] = k
	// The first record with an identifier keeps it: a later one with the
	// same DOI and another title (added because sameTitle refused it) must
	// not take the DOI from the paper it really names.
	first := func(m map[string]int64, key string) {
		if _, ok := m[key]; key != "" && !ok {
			m[key] = id
		}
	}
	first(x.byDOI, k.DOI)
	first(x.byPMID, k.PMID)
	if k.Book {
		for _, n := range k.ISBN {
			first(x.byISBN, n)
		}
	}
	if t := k.titleSig(); t != "" {
		x.byTitle[t] = append(x.byTitle[t], id)
	}
	if k.fuzzy() {
		for _, b := range k.blocks() {
			x.byBlock[b] = append(x.byBlock[b], id)
		}
	}
}

// find is the id of a record k certainly duplicates and why ("doi",
// "pmid", "isbn", "title"), or 0. An identifier counts only when the two
// titles agree (sameTitle): a reference file with a wrong DOI or PMID
// would otherwise have its record dropped and a different paper filed in
// its place. clash is then the record whose identifier it carries (0:
// none), so the caller can say why it was added as a record of its own.
func (x *dupIndex) find(k dupKeys) (id int64, why string, clash int64) {
	byID := func(m map[string]int64, key string) int64 {
		if key == "" {
			return 0
		}
		got := m[key]
		if got != 0 && !sameTitle(k.Title, x.keys[got].Title) {
			if clash == 0 {
				clash = got
			}
			return 0
		}
		return got
	}
	if id := byID(x.byDOI, k.DOI); id != 0 {
		return id, "doi", 0
	}
	if id := byID(x.byPMID, k.PMID); id != 0 {
		return id, "pmid", 0
	}
	if k.Book {
		for _, n := range k.ISBN {
			if id := byID(x.byISBN, n); id != 0 {
				return id, "isbn", 0
			}
		}
	}
	if sig := k.titleSig(); sig != "" {
		for _, id := range x.byTitle[sig] {
			if !differ(k, x.keys[id]) {
				return id, "title", 0
			}
		}
	}
	if k.fuzzy() {
		for _, b := range k.blocks() {
			for _, id := range x.byBlock[b] {
				if alike(k, x.keys[id]) {
					return id, "title", 0
				}
			}
		}
	}
	return 0, "", clash
}

// sameTitle says two folded titles can be one paper's: either is unknown
// or too short to judge, one starts with the other (a subtitle left
// out), or most of their letter pairs are shared (a spelling, a word
// order, "The" left out). Fragile X and handheld echocardiography share
// almost none; a translated title ("[Evaluation of ...]" against the
// French) shares few too, and is then added as a copy, which Duplicates
// shows: a copy is easy to merge, a wrong paper filed silently is not.
func sameTitle(a, b string) bool {
	if len(a) < minTitleKey || len(b) < minTitleKey || strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
		return true
	}
	return dice(a, b) >= minTitleDice
}

// minTitleDice is the share of letter pairs two titles of one paper
// have at least (Dice's coefficient on folded titles).
const minTitleDice = 0.5

// dice is Dice's coefficient of the two strings' letter pairs: twice the
// pairs they share over the pairs they have.
func dice(a, b string) float64 { return diceOf(pairsOf(a), pairsOf(b)) }

// pairsOf is a string's letter pairs, each as one number, sorted: the
// form dice compares in one pass with no map or string per pair (a pass
// over a library compares thousands of titles).
func pairsOf(s string) []uint64 {
	out := make([]uint64, 0, len(s))
	prev, first := rune(0), true
	for _, r := range s {
		if !first {
			out = append(out, uint64(uint32(prev))<<32|uint64(uint32(r)))
		}
		prev, first = r, false
	}
	slices.Sort(out)
	return out
}

// diceOf is Dice's coefficient of two sorted lists of pairs (pairsOf),
// a pair counted as often as both have it.
func diceOf(pa, pb []uint64) float64 {
	if len(pa)+len(pb) == 0 {
		return 0
	}
	shared := 0
	for i, j := 0, 0; i < len(pa) && j < len(pb); {
		switch {
		case pa[i] == pb[j]:
			shared++
			i++
			j++
		case pa[i] < pb[j]:
			i++
		default:
			j++
		}
	}
	return 2 * float64(shared) / float64(len(pa)+len(pb))
}

// DuplicateGroup is a set of records of one library that are the same
// paper (or may be), oldest first, with the reason they were grouped and
// the rows to show.
type DuplicateGroup struct {
	IDs []int64 `json:"ids"`
	// Reason: the first key that joined them; "similar" for a possible
	// group.
	Reason string `json:"reason" enum:"doi,pmid,isbn,title,similar"`
	// Possible: not certainly one paper (Reason "similar").
	Possible bool  `json:"possible,omitempty"`
	Items    []Row `json:"items"`
}

// DuplicateQuery limits Duplicates to the groups with two records or more
// in these collections (none: the whole library).
type DuplicateQuery struct {
	Collections []int64
	Deep        bool
}

// unionFind joins records by their places in a slice.
type unionFind []int32

func newUnionFind(n int) unionFind {
	u := make(unionFind, n)
	for i := range u {
		u[i] = int32(i)
	}
	return u
}

func (u unionFind) root(a int32) int32 {
	for u[a] != a {
		u[a] = u[u[a]]
		a = u[a]
	}
	return a
}

// join joins a and b; the lower place stays the root, so a group's root
// is its oldest record. It says whether they were apart.
func (u unionFind) join(a, b int32) bool {
	ra, rb := u.root(a), u.root(b)
	if ra == rb {
		return false
	}
	if rb < ra {
		ra, rb = rb, ra
	}
	u[rb] = ra
	return true
}

// Duplicates lists a library's duplicate groups: certain ones first, then
// possible ones, each oldest record first.
func (s *Service) Duplicates(ctx context.Context, g Grant, dq DuplicateQuery) ([]DuplicateGroup, error) {
	rows, err := s.q.RefDuplicateKeys(ctx, g.Library)
	if err != nil {
		return nil, err
	}
	pairs, err := s.q.RefDistinctPairs(ctx, g.Library)
	if err != nil {
		return nil, err
	}
	apart := make(map[[2]int64]bool, len(pairs))
	for _, p := range pairs {
		apart[[2]int64{p.ItemA, p.ItemB}] = true
	}
	// distinct: a person said these two are different papers.
	distinct := func(i, j int32) bool {
		if len(apart) == 0 {
			return false
		}
		a, b := rows[i].ID, rows[j].ID
		if a > b {
			a, b = b, a
		}
		return apart[[2]int64{a, b}]
	}
	keys := make([]dupKeys, len(rows))
	for i, r := range rows {
		keys[i] = keysOfRow(r)
	}

	// Certain groups: each record joined to the first earlier one with
	// the same DOI, PMID, ISBN (books), or title, year and author that the
	// identifiers allow. Most records match nothing, so each map holds
	// one place per key and only titles seen twice keep a list (no slice
	// per record: allocations were most of this pass's time).
	sure := newUnionFind(len(rows))
	reason := map[int32]string{}
	joined := func(j, i int32, why string) {
		if !distinct(j, i) && sure.join(j, i) {
			if r := sure.root(i); reason[r] == "" {
				reason[r] = why
			}
		}
	}
	n := len(rows)
	firstDOI, firstPMID, firstISBN := make(map[string]int32, n), make(map[string]int32, n), map[string]int32{}
	// An identifier joins two records only when their titles agree, as
	// in imports (sameTitle): a wrong DOI on one is no reason to merge.
	link := func(first map[string]int32, why, key string, i int32) {
		if j, ok := first[key]; ok {
			if sameTitle(keys[j].Title, keys[i].Title) {
				joined(j, i, why)
			}
			return
		}
		first[key] = i
	}
	type sig struct {
		title, author string
		year          int
	}
	firstTitle := make(map[sig]int32, n)
	moreTitle := map[sig][]int32{}
	for i := range rows {
		k, at := &keys[i], int32(i)
		if k.DOI != "" {
			link(firstDOI, "doi", k.DOI, at)
		}
		if k.PMID != "" {
			link(firstPMID, "pmid", k.PMID, at)
		}
		if k.Book {
			for _, isbn := range k.ISBN {
				link(firstISBN, "isbn", isbn, at)
			}
		}
		if len(k.Title) < minTitleKey {
			continue
		}
		t := sig{k.Title, k.Author, k.Year}
		j, ok := firstTitle[t]
		if !ok {
			firstTitle[t] = at
			continue
		}
		// The first earlier record of this title the identifiers allow.
		for _, j := range append([]int32{j}, moreTitle[t]...) {
			if !differ(keys[j], *k) && !distinct(j, at) {
				joined(j, at, "title")
				break
			}
		}
		moreTitle[t] = append(moreTitle[t], at)
	}
	// Titles written a little differently (alike), where one record has
	// no identifier: each record against the earlier ones in its buckets
	// (block), a record with identifiers only against those without (two
	// with identifiers are judged by them).
	all, bare := map[block][]int32{}, map[block][]int32{}
	// Each record's title pairs, made when first compared.
	sigs := make([][]uint64, len(rows))
	pairsAt := func(i int32) []uint64 {
		if sigs[i] == nil {
			sigs[i] = pairsOf(keys[i].Title)
		}
		return sigs[i]
	}
	for i := range rows {
		k, at := &keys[i], int32(i)
		if !k.fuzzy() {
			continue
		}
		in := bare
		if k.noIDs() {
			in = all
		}
	near:
		for _, b := range k.blocks() {
			for _, j := range in[b] {
				kj := &keys[j]
				if sure.root(j) != sure.root(at) && nearly(kj, k) && (kj.Title == k.Title || diceOf(pairsAt(j), pairsAt(at)) >= minCloseDice) &&
					!distinct(j, at) {
					joined(j, at, "title")
					break near
				}
			}
		}
		for _, b := range k.blocks() {
			all[b] = append(all[b], at)
			if k.noIDs() {
				bare[b] = append(bare[b], at)
			}
		}
	}

	// Possible groups: certain groups (or lone records) joined by a
	// possible pair of their members, found through each long title.
	maybe := newUnionFind(len(rows))
	firstLong := make(map[string]int32, n)
	moreLong := map[string][]int32{}
	for i := range rows {
		if t := keys[i].Title; len(t) >= minPossibleTitle {
			if j, ok := firstLong[t]; !ok {
				firstLong[t] = int32(i)
			} else if len(moreLong[t]) == 0 {
				moreLong[t] = []int32{j, int32(i)}
			} else {
				moreLong[t] = append(moreLong[t], int32(i))
			}
		}
	}
	for _, list := range moreLong {
		// Pairs within one title; a title shared by very many records
		// (a series' "Annual report of ...") is looked at in its first
		// maxPossibleSet only, so the pass stays linear in practice.
		list = list[:min(len(list), maxPossibleSet)]
		for x := 1; x < len(list); x++ {
			for y := 0; y < x; y++ {
				a, b := list[y], list[x]
				if sure.root(a) != sure.root(b) && possibly(keys[a], keys[b]) && !distinct(a, b) {
					maybe.join(sure.root(a), sure.root(b))
				}
			}
		}
	}

	inScope, err := s.dupScope(ctx, g, dq)
	if err != nil {
		return nil, err
	}

	// The groups, in the order of their oldest records: sizes counted
	// first, so only groups of two or more are gathered.
	sureSize := make([]int32, len(rows))
	maybeSize := make([]int32, len(rows))
	for i := range rows {
		r := sure.root(int32(i))
		sureSize[r]++
		maybeSize[maybe.root(r)]++
	}
	certain := map[int32][]int64{}
	possible := map[int32][]int64{}
	var sureRoots, maybeRoots []int32
	for i := range rows {
		r := sure.root(int32(i))
		if sureSize[r] > 1 {
			if len(certain[r]) == 0 {
				sureRoots = append(sureRoots, r)
			}
			certain[r] = append(certain[r], rows[i].ID)
		}
		// A possible group joins two certain groups (or lone records) or
		// more, so it is larger than the certain group at its root.
		if m := maybe.root(r); maybeSize[m] > sureSize[m] {
			if len(possible[m]) == 0 {
				maybeRoots = append(maybeRoots, m)
			}
			possible[m] = append(possible[m], rows[i].ID)
		}
	}
	out := []DuplicateGroup{}
	for _, r := range sureRoots {
		if ids := certain[r]; inScope(ids) {
			out = append(out, DuplicateGroup{IDs: ids, Reason: reason[r]})
		}
	}
	for _, m := range maybeRoots {
		if ids := possible[m]; inScope(ids) {
			out = append(out, DuplicateGroup{IDs: ids, Reason: "similar", Possible: true})
		}
	}
	return out, s.groupRows(ctx, g, out)
}

// dupScope says whether a group counts in the collections asked for: two
// of its records or more are in them. Everything counts when none were
// asked for.
func (s *Service) dupScope(ctx context.Context, g Grant, dq DuplicateQuery) (func([]int64) bool, error) {
	if len(dq.Collections) == 0 {
		return func([]int64) bool { return true }, nil
	}
	colls, err := s.scope(ctx, g, dq.Collections, dq.Deep)
	if err != nil {
		return nil, err
	}
	ids, err := s.q.RefItemsInCollections(ctx, colls)
	if err != nil {
		return nil, err
	}
	in := make(map[int64]bool, len(ids))
	for _, id := range ids {
		in[id] = true
	}
	return func(group []int64) bool {
		n := 0
		for _, id := range group {
			if in[id] {
				n++
			}
		}
		return n >= 2
	}, nil
}

// groupRows fills each group's rows, read in one statement (the screen
// then needs no copy of the whole library).
func (s *Service) groupRows(ctx context.Context, g Grant, groups []DuplicateGroup) error {
	var ids []int64
	for _, gr := range groups {
		ids = append(ids, gr.IDs...)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.Rows(ctx, g, ids)
	if err != nil {
		return err
	}
	byID := make(map[int64]Row, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	for i := range groups {
		groups[i].Items = make([]Row, 0, len(groups[i].IDs))
		for _, id := range groups[i].IDs {
			if r, ok := byID[id]; ok {
				groups[i].Items = append(groups[i].Items, r)
			}
		}
	}
	return nil
}

// MarkDistinct records that the records are different papers, so no
// group joins them again; undo takes that back.
func (s *Service) MarkDistinct(ctx context.Context, g Grant, ids []int64, undo bool) error {
	if undo {
		return s.q.RefUnmarkDistinct(ctx, store.RefUnmarkDistinctParams{LibraryID: g.Library, Ids: ids})
	}
	return s.q.RefMarkDistinct(ctx, store.RefMarkDistinctParams{LibraryID: g.Library, Ids: ids})
}
