// Package searchpage is the paging every search provider shares: the
// opaque cursor a search hands back for its next page, read back on the
// next request.
//
// The header's search lists a few results per group; opening one group
// (/search?group=files) pages through all of it. Each provider pages its
// own way, in its own SQL (docs/decisions.md, 2026-12-02, "Search: one
// group, page by page"): a keyset where the order has a unique key (Files
// by name: exact match, time, id), an offset where the order is a rank
// over the whole match (Notes, Deck, References, the people, and the
// fused orders of the content index and Mail). The cursor's fields are
// the provider's own; this package only packs them, so a client can only
// hand a token back, never build or read one.
package searchpage

import (
	"encoding/base64"
	"encoding/json"

	"hearth/internal/fault"
)

// ErrCursor is a token this server did not make (or a cut-off one).
var ErrCursor = fault.Invalid("bad_cursor", "Start the search again")

// Offset is the cursor of an order ranked as a whole: the place in it
// the next page starts at.
type Offset struct {
	At int `json:"o"`
}

// MaxOffset bounds an offset cursor: no group lists past it (a ranked
// order deeper than this is noise), and a token cannot make a provider
// skip an unbounded number of rows.
const MaxOffset = 2000

// Encode packs a provider's cursor into a token: base64url of its JSON.
// An empty value is the empty token (there is no next page).
func Encode(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		// Cursors are plain structs of numbers, times and strings.
		panic("searchpage: cursor does not encode: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Decode reads a token Encode made into v. An empty token leaves v as it
// is (the first page) and answers false; a token that does not read is
// ErrCursor.
func Decode(token string, v any) (bool, error) {
	if token == "" {
		return false, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return false, ErrCursor
	}
	return true, nil
}

// At reads an offset token: 0 for the first page, ErrCursor for a token
// that does not read or lies outside [0, MaxOffset].
func At(token string) (int, error) {
	var o Offset
	if _, err := Decode(token, &o); err != nil {
		return 0, err
	}
	if o.At < 0 || o.At > MaxOffset {
		return 0, ErrCursor
	}
	return o.At, nil
}

// Next is the token for an offset page that ends at end: empty when
// there is nothing after it (more is false) or the order is too deep to
// go on (MaxOffset).
func Next(end int, more bool) string {
	if !more || end > MaxOffset {
		return ""
	}
	return Encode(Offset{At: end})
}

// maxRounds is how many statements one page may take when a check after
// the statement drops rows (Notes' pages are checked through Files): the
// page then ends early with a next cursor, never with a gap.
const maxRounds = 4

// Read reads n rows of an order from offset off (LIMIT n OFFSET off in
// the provider's own SQL, its order ending in a unique key).
type Read[T any] func(off, n int) ([]T, error)

// Keep says which rows of a batch the person may see (nil: all of them).
type Keep[T any] func(batch []T) ([]bool, error)

// Page reads one page of an offset-paged order from at: it reads a batch,
// keeps what keep allows, and goes on until it holds limit rows and knows
// whether another follows. It answers the page's rows and the offset of
// the next page; more is false when the order has nothing after them.
// Rows are counted by their place in the order, not by what was kept, so
// the next page starts right after the last row read for this one and
// two pages never repeat or skip a row.
func Page[T any](at, limit int, read Read[T], keep Keep[T]) (rows []T, next int, more bool, err error) {
	n := limit + 1
	for round := 0; round < maxRounds; round++ {
		batch, err := read(at, n)
		if err != nil {
			return nil, 0, false, err
		}
		var ok []bool
		if keep != nil && len(batch) > 0 {
			if ok, err = keep(batch); err != nil {
				return nil, 0, false, err
			}
		}
		for i, r := range batch {
			if ok != nil && !ok[i] {
				continue
			}
			if len(rows) == limit {
				// A kept row past the page: there is more, from here.
				return rows, at + i, true, nil
			}
			rows = append(rows, r)
		}
		at += len(batch)
		if len(batch) < n {
			return rows, at, false, nil
		}
		// Rows were dropped: read further, more at a time.
		n *= 2
	}
	return rows, at, true, nil
}
