package notes

import (
	"context"
	"regexp"
	"strings"
	"unicode"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// searchLimit is how many candidates search reads before checking which
// the person may see.
const searchLimit = 200

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

// tsQuery makes the words someone typed into a Postgres text query that
// matches pages holding every word, the last one also as a beginning
// (search while typing).
func tsQuery(q string) string {
	words := wordRe.FindAllString(strings.ToLower(q), 12)
	for i, w := range words {
		words[i] = w + ":*"
	}
	return strings.Join(words, " & ")
}

// Search finds pages u can see by their words and titles, best first.
func (s *Service) Search(ctx context.Context, u files.User, query string, limit int) ([]NotePageRef, error) {
	tq := tsQuery(query)
	if tq == "" {
		return []NotePageRef{}, nil
	}
	keys, err := s.files.StorageKeys(ctx, u)
	if err != nil {
		return nil, err
	}
	pattern := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(query))
	rows, err := s.q().SearchNotePages(ctx, store.SearchNotePagesParams{Keys: keys, Query: tq, Pattern: pattern, Lim: searchLimit})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	by := map[int64]NotePageRef{}
	for _, r := range rows {
		ids = append(ids, r.FileID)
		by[r.FileID] = NotePageRef{ID: r.ID, Title: r.Title, Snippet: snippet(r.Snippet, query)}
	}
	out, err := s.refs(ctx, u, ids, by)
	if err != nil {
		return nil, err
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// snippet is the start of a page's text, from the line holding the first
// word searched for when there is one.
func snippet(body, query string) string {
	words := wordRe.FindAllString(strings.ToLower(query), 3)
	lower := strings.ToLower(body)
	for _, w := range words {
		if i := strings.Index(lower, w); i > 0 {
			start := strings.LastIndexByte(body[:i], '\n') + 1
			body = body[start:]
			break
		}
	}
	body = strings.Join(strings.FieldsFunc(body, func(r rune) bool { return r == '\n' || r == '\r' }), " · ")
	if r := []rune(body); len(r) > 160 {
		body = strings.TrimRightFunc(string(r[:160]), unicode.IsSpace) + "…"
	}
	return body
}

// Recent are the pages changed last that u can see (the dashboard).
func (s *Service) Recent(ctx context.Context, u files.User, limit int) ([]NotePageRef, error) {
	keys, err := s.files.StorageKeys(ctx, u)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().RecentNotePages(ctx, store.RecentNotePagesParams{Keys: keys, Lim: int32(limit * 3)})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	by := map[int64]NotePageRef{}
	for _, r := range rows {
		ids = append(ids, r.FileID)
		by[r.FileID] = NotePageRef{ID: r.ID, Title: r.Title, Snippet: snippet(r.Snippet, "")}
	}
	out, err := s.refs(ctx, u, ids, by)
	if err != nil {
		return nil, err
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
