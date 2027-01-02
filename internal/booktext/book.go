// Package booktext matches words in a run of a book's pages: what the
// Copilot's find_in_book uses on the pages the content index holds (their
// text read from the index) and on those it reads from the file.
//
// Words are matched folded (fold.go): case, accents and ligatures do not
// count, nor a word broken at a line's end by a hyphen ("for-" / "tified"
// on the next line, which PDFium gives as "for\x02tified"; 17,145 words of
// a 4,534-page textbook's indexed text, run 1579), nor how a phrase's
// words are spaced or broken across lines. Pages are ranked by how many
// of the words they hold, then by BM25 over the pages searched, so the
// best pages come first, with their page numbers.
package booktext

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Book is a run of a PDF's pages: their text as read, and the folded
// text searched.
type Book struct {
	// first is the number of the first page; pages[i] is page first+i's
	// text ("" for a page without text).
	first int
	pages []string
	// folded is every page folded (fold.go), each page ended by '\n', so
	// no match runs from one page into the next.
	folded string
	// starts[i] is where pages[i] begins in folded; starts[len(pages)]
	// is len(folded).
	starts []int32
	// soft marks the places in folded where a word may start although
	// no space comes before them: after a hyphen joined ("iron-fortified"
	// is folded to "ironfortified", and "fortified" is found in it).
	soft []uint64
	// Size is about what the book holds in memory (a cache's budget).
	Size int64
}

// NewBook folds a run of a book's pages, the first numbered first.
func NewBook(first int, pages []string) *Book {
	b := &Book{first: max(first, 1), pages: pages, starts: make([]int32, 0, len(pages)+1)}
	f := folder{}
	total := 0
	for _, p := range pages {
		total += len(p)
	}
	f.out = make([]byte, 0, total+len(pages))
	for _, p := range pages {
		b.starts = append(b.starts, int32(len(f.out)))
		f.page(p)
	}
	b.starts = append(b.starts, int32(len(f.out)))
	b.folded = string(f.out)
	b.soft = make([]uint64, (len(f.out)+63)/64)
	for _, at := range f.soft {
		b.soft[at/64] |= 1 << (uint(at) % 64)
	}
	b.Size = int64(total + len(b.folded) + 8*len(b.soft) + 4*len(b.starts) + 16*len(pages))
	return b
}

// First and Last are the numbers of the run's first and last pages
// (Last < First: none).
func (b *Book) First() int { return b.first }
func (b *Book) Last() int  { return b.first + len(b.pages) - 1 }

// Hit is one page a search found.
type Hit struct {
	Page int
	// Has is how many of the search's terms the page holds; Missing
	// names those it does not.
	Has     int
	Missing []string
	// Score ranks pages holding as many terms (BM25 over pages).
	Score float64
	// Text is the words around the page's best match (Find fills it for
	// the first hits only).
	Text string
	// at is where that match is in the book's folded text.
	at int
}

// Found is what a search found.
type Found struct {
	// Terms are the search's terms as asked (a quoted phrase is one).
	Terms []string
	// Hits are the pages holding any term, best first: those holding
	// every term, then those holding the most, each group by score.
	Hits []Hit
	// All is how many pages hold every term (the first All hits).
	All int
}

// Merge is the hits of two runs of one book searched for the same words
// (the pages the index holds, those read from the file) as one list,
// best first.
func Merge(a, b Found) Found {
	out := Found{Terms: a.Terms, Hits: append(append([]Hit{}, a.Hits...), b.Hits...), All: a.All + b.All}
	if len(out.Terms) == 0 {
		out.Terms = b.Terms
	}
	sortHits(out.Hits)
	return out
}

// sortHits orders hits best first: more terms, then a higher score, then
// the earlier page.
func sortHits(hs []Hit) {
	sort.SliceStable(hs, func(i, j int) bool {
		a, c := hs[i], hs[j]
		if a.Has != c.Has {
			return a.Has > c.Has
		}
		if a.Score != c.Score {
			return a.Score > c.Score
		}
		return a.Page < c.Page
	})
}

// BM25's constants, as usual.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// passageBefore and passageAfter: the words shown around a match, in
// bytes of the page's text.
const (
	passageBefore = 200
	passageAfter  = 300
)

// Find searches every page for q: words, and phrases in quotes. Every
// page is searched; texts says how many of the best hits get their words
// around the match (the rest are pages to name).
func (b *Book) Find(q string, texts int) Found {
	terms := parse(q)
	out := Found{Terms: make([]string, len(terms)), Hits: []Hit{}}
	for i, t := range terms {
		out.Terms[i] = t.label
	}
	if len(terms) == 0 || len(b.pages) == 0 {
		return out
	}
	n := len(b.pages)
	// For each term: how often it is on each page, and its first place
	// there.
	counts := make([][]int32, len(terms))
	first := make([][]int32, len(terms))
	df := make([]int, len(terms))
	for ti, t := range terms {
		c := make([]int32, n)
		at := make([]int32, n)
		for i := range at {
			at[i] = -1
		}
		for _, a := range t.alts {
			b.each(a, func(page, pos int) {
				c[page]++
				if at[page] < 0 || int32(pos) < at[page] {
					at[page] = int32(pos)
				}
			})
		}
		for _, v := range c {
			if v > 0 {
				df[ti]++
			}
		}
		counts[ti], first[ti] = c, at
	}
	idf := make([]float64, len(terms))
	for ti := range terms {
		idf[ti] = math.Log(1 + (float64(n)-float64(df[ti])+0.5)/(float64(df[ti])+0.5))
	}
	avg := float64(len(b.folded)) / float64(n)
	for p := range n {
		h := Hit{Page: b.first + p, at: -1}
		dl := float64(b.starts[p+1] - b.starts[p])
		best := -1.0
		for ti := range terms {
			tf := float64(counts[ti][p])
			if tf == 0 {
				h.Missing = append(h.Missing, terms[ti].label)
				continue
			}
			h.Has++
			h.Score += idf[ti] * tf * (bm25K1 + 1) / (tf + bm25K1*(1-bm25B+bm25B*dl/avg))
			// The passage shown is around the rarest term's first place.
			if idf[ti] > best {
				best, h.at = idf[ti], int(first[ti][p])
			}
		}
		if h.Has > 0 {
			out.Hits = append(out.Hits, h)
			if h.Has == len(terms) {
				out.All++
			}
		}
	}
	sortHits(out.Hits)
	for i := range out.Hits[:min(texts, len(out.Hits))] {
		out.Hits[i].Text = b.around(out.Hits[i].Page, out.Hits[i].at)
	}
	return out
}

// each calls fn with the page (0-based) and place of every match of a
// folded term: starting where a word starts, and, for a number or a
// short word, ending where a word ends (a plural's s allowed), so "4"
// does not find "40" nor "iv" "ivy".
func (b *Book) each(a string, fn func(page, pos int)) {
	whole := len(a) <= 3 || isDigit(a[len(a)-1])
	page := 0
	for from := 0; from < len(b.folded); {
		i := strings.Index(b.folded[from:], a)
		if i < 0 {
			return
		}
		i += from
		from = i + 1
		if !b.wordStart(i) || whole && !wordEnd(b.folded, i+len(a)) {
			continue
		}
		for int(b.starts[page+1]) <= i {
			page++
		}
		fn(page, i)
	}
}

// wordStart says whether a word may start at i of the folded text.
func (b *Book) wordStart(i int) bool {
	if i == 0 {
		return true
	}
	if c := b.folded[i-1]; c == ' ' || c == '\n' {
		return true
	}
	return b.soft[i/64]&(1<<(uint(i)%64)) != 0
}

// wordEnd says whether a word ends at i of folded text (or goes on by a
// plural's s alone).
func wordEnd(s string, i int) bool {
	if i < len(s) && s[i] == 's' {
		i++
	}
	return i >= len(s) || s[i] == ' ' || s[i] == '\n'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// around is the words of page p's text around the place at of the folded
// book: the page is folded again with each byte's origin kept, which
// turns the place into one in the page's own text.
func (b *Book) around(p, at int) string {
	i := p - b.first
	text := b.pages[i]
	f := folder{at: []int32{}}
	f.page(text)
	local := at - int(b.starts[i])
	src := 0
	if at >= 0 && local >= 0 && local < len(f.at) {
		src = int(f.at[local])
	}
	start := max(src-passageBefore, 0)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := min(src+passageAfter, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	// Whole words: from after the first space, to before the last.
	if start > 0 {
		if i := strings.IndexFunc(text[start:src], unicode.IsSpace); i >= 0 {
			start += i
		}
	}
	if end < len(text) {
		if i := strings.LastIndexFunc(text[src:end], unicode.IsSpace); i > 0 {
			end = src + i
		}
	}
	return Clean(text[start:end])
}

// Clean is a page's words as shown: a hyphen PDFium joined at a line's
// end (\x02) and soft hyphens dropped, runs of white space made one.
func Clean(s string) string {
	var sb strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == 0x02 || r == 0xAD:
			continue
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = sb.Len() > 0
			continue
		}
		if space {
			sb.WriteByte(' ')
			space = false
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// term is one thing a page must hold: a word, or a phrase.
type term struct {
	// label is the term as asked, for "missing" notes.
	label string
	// alts are its folded forms; a page holds the term when it holds any
	// ("iron-fortified": "ironfortified" or "iron fortified").
	alts []string
}

// stop are words that say nothing about a page: left out of a search
// made of other words too (never out of a phrase in quotes).
var stop = map[string]bool{"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true, "by": true,
	"for": true, "from": true, "in": true, "is": true, "it": true, "of": true, "on": true, "or": true, "per": true,
	"the": true, "to": true, "with": true, "what": true, "how": true, "does": true, "do": true, "which": true}

// parse turns a search into terms: each phrase in quotes is one term,
// each other word is one (a word joined by punctuation, as "kcal/kg/day"
// or "0-6", is one term of its parts, in order). Repeats are dropped,
// and words that say nothing when others do.
func parse(q string) []term {
	var phrases, words []term
	for i, part := range strings.Split(q, `"`) {
		if i%2 == 1 {
			if t, ok := makeTerm(part, part, false); ok {
				phrases = append(phrases, t)
			}
			continue
		}
		for _, w := range strings.Fields(part) {
			w = strings.TrimFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
			if t, ok := makeTerm(w, w, true); ok {
				words = append(words, t)
			}
		}
	}
	// Words that say nothing go when other words or phrases are there.
	kept := words[:0:0]
	for _, t := range words {
		if !stop[t.alts[0]] {
			kept = append(kept, t)
		}
	}
	if len(kept) > 0 || len(phrases) > 0 {
		words = kept
	}
	var out []term
	seen := map[string]bool{}
	for _, t := range append(phrases, words...) {
		if !seen[t.alts[0]] {
			seen[t.alts[0]] = true
			out = append(out, t)
		}
	}
	return out
}

// maxJoined is the longest phrase, in words, also looked for with two of
// its words run together.
const maxJoined = 12

// makeTerm folds a word or phrase into its forms: as written (hyphens
// joined), with its hyphens as spaces, and for a single long word ending
// in a plural's s, without it ("requirements" finds "requirement").
func makeTerm(label, text string, word bool) (term, bool) {
	t := term{label: strings.Join(strings.Fields(label), " ")}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(t.alts, s) {
			t.alts = append(t.alts, s)
		}
	}
	add(foldString(text))
	spaced := foldString(strings.Map(func(r rune) rune {
		if isHyphen(r) {
			return ' '
		}
		return r
	}, text))
	add(spaced)
	// Two words run together at one place: a page's "iron-fortified"
	// (or "iron-" ending a line) is folded to "ironfortified", which
	// "iron fortified" finds this way. A long quotation is searched as it
	// is: each form is a copy of it and a search of the whole book.
	if strings.Count(spaced, " ") < maxJoined {
		for i := 0; i < len(spaced); i++ {
			if spaced[i] == ' ' {
				add(spaced[:i] + spaced[i+1:])
			}
		}
	}
	if word {
		for i, a := range t.alts {
			if !strings.Contains(a, " ") && len(a) >= 5 && strings.HasSuffix(a, "s") &&
				!strings.HasSuffix(a, "ss") && !strings.HasSuffix(a, "us") && !strings.HasSuffix(a, "is") {
				t.alts[i] = strings.TrimSuffix(a, "s")
			}
		}
	}
	return t, len(t.alts) > 0
}

// foldString is a search's words folded as a page is.
func foldString(s string) string {
	f := folder{}
	f.add(s)
	return strings.TrimSpace(string(f.out))
}
