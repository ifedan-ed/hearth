package notes

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/searchpage"
)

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

// tagWordRe is a tag asked for in a search: tag:name, tag:#name.
var tagWordRe = regexp.MustCompile(`(?i)(^|\s)tag:#?([\p{L}\p{N}_/-]+)`)

// splitTags takes the tags asked for (lower case) out of a search; the
// rest are its words.
func splitTags(q string) (tags []string, rest string) {
	for _, m := range tagWordRe.FindAllStringSubmatch(q, 5) {
		if t := strings.Trim(m[2], "/"); t != "" {
			tags = append(tags, strings.ToLower(t))
		}
	}
	if len(tags) == 0 {
		return nil, q
	}
	return tags, strings.TrimSpace(tagWordRe.ReplaceAllString(q, " "))
}

// Search finds pages u can see by their words and titles, best first:
// the first page of SearchPage.
func (s *Service) Search(ctx context.Context, u files.User, query string, limit int) ([]NotePageRef, error) {
	out, _, _, err := s.SearchPage(ctx, u, query, limit, 0)
	return out, err
}

// SearchPage is one page of a search from place at in its order: the
// pages u can see (each checked through Files, so a batch read may come
// back shorter and the next is read), where the next page starts and
// whether there is one.
func (s *Service) SearchPage(ctx context.Context, u files.User, query string, limit, at int) ([]NotePageRef, int, bool, error) {
	tags, query := splitTags(query)
	tq := tsQuery(query)
	if tq == "" && len(tags) == 0 {
		return []NotePageRef{}, 0, false, nil
	}
	keys, err := s.files.StorageKeys(ctx, u)
	if err != nil {
		return nil, 0, false, err
	}
	pattern := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(query))
	read := func(off, n int) ([]store.SearchNotePagesRow, error) {
		if len(tags) > 0 {
			rows, err := s.q().SearchNotePagesTagged(ctx, store.SearchNotePagesTaggedParams{Keys: keys, Tags: tags, Query: tq, Pattern: pattern, Off: int32(off), Lim: int32(n)})
			out := make([]store.SearchNotePagesRow, len(rows))
			for i, r := range rows {
				out[i] = store.SearchNotePagesRow(r)
			}
			return out, err
		}
		return s.q().SearchNotePages(ctx, store.SearchNotePagesParams{Keys: keys, Query: tq, Pattern: pattern, Off: int32(off), Lim: int32(n)})
	}
	return s.seenPages(ctx, u, query, limit, at, read)
}

// seenPages is one page, from place at, of the rows read answers that u can
// see; the snippets start at query's words.
func (s *Service) seenPages(ctx context.Context, u files.User, query string, limit, at int, read searchpage.Read[store.SearchNotePagesRow]) ([]NotePageRef, int, bool, error) {
	refs := map[int64]NotePageRef{}
	keep := func(batch []store.SearchNotePagesRow) ([]bool, error) {
		ids := make([]int64, len(batch))
		by := map[int64]NotePageRef{}
		for i, r := range batch {
			ids[i] = r.FileID
			by[r.FileID] = NotePageRef{ID: r.ID, Title: r.Title, Snippet: snippet(r.Snippet, query)}
		}
		seen, err := s.refs(ctx, u, ids, by)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]NotePageRef, len(seen))
		for _, r := range seen {
			byID[r.ID] = r
		}
		ok := make([]bool, len(batch))
		for i, r := range batch {
			if x, found := byID[r.ID]; found {
				ok[i], refs[r.FileID] = true, x
			}
		}
		return ok, nil
	}
	rows, next, more, err := searchpage.Page(at, limit, read, keep)
	if err != nil {
		return nil, 0, false, err
	}
	out := make([]NotePageRef, len(rows))
	for i, r := range rows {
		out[i] = refs[r.FileID]
	}
	return out, next, more, nil
}

// snippet is the start of a page's text, from the line holding the first
// word searched for when there is one.
func snippet(body, query string) string {
	words := wordRe.FindAllString(strings.ToLower(query), 3)
	lines := strings.Split(body, "\n")
	for _, w := range words {
		if i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(strings.ToLower(l), w) }); i >= 0 {
			body = strings.Join(lines[i:], "\n")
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
	out, _, _, err := s.seenPages(ctx, u, "", limit, 0, func(off, n int) ([]store.SearchNotePagesRow, error) {
		rows, err := s.q().RecentNotePages(ctx, store.RecentNotePagesParams{Keys: keys, Off: int32(off), Lim: int32(n)})
		out := make([]store.SearchNotePagesRow, len(rows))
		for i, r := range rows {
			out[i] = store.SearchNotePagesRow(r)
		}
		return out, err
	})
	return out, err
}
