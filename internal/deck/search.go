package deck

import (
	"context"
	"regexp"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/searchpage"
)

// Found is what a search found: boards by title, cards by their words.
type Found struct {
	Boards []Board     `json:"boards"`
	Cards  []FoundCard `json:"cards"`
}

// FoundCard is a card a search found.
type FoundCard struct {
	ID      int64      `json:"id"`
	BoardID int64      `json:"boardId"`
	Title   string     `json:"title"`
	Snippet string     `json:"snippet,omitempty"`
	Board   string     `json:"board"`
	Stack   string     `json:"stack"`
	DueAt   *time.Time `json:"dueAt,omitempty"`
}

var reWord = regexp.MustCompile(`[\p{L}\p{N}]+`)

// tsQuery makes typed words into a Postgres text query matching cards
// holding every word, the last also as a beginning (search while typing).
func tsQuery(q string) string {
	words := reWord.FindAllString(strings.ToLower(q), 12)
	for i, w := range words {
		words[i] = w + ":*"
	}
	return strings.Join(words, " & ")
}

// Search finds the boards and cards a person may read matching words:
// live boards by title, cards (not deleted) by title and description.
// The first page of SearchPage.
func (s *Service) Search(ctx context.Context, a Actor, query string, limit int32) (Found, error) {
	f, _, _, err := s.SearchPage(ctx, a, query, int(limit), 0)
	return f, err
}

// SearchPage is one page of a search from place at in the cards' order:
// the cards (paged in SQL, which also judges who may read them), and on
// the first page the boards whose titles match (one's own boards, a
// short list read whole). It answers where the next page starts and
// whether there is one.
func (s *Service) SearchPage(ctx context.Context, a Actor, query string, limit, at int) (Found, int, bool, error) {
	out := Found{Boards: []Board{}, Cards: []FoundCard{}}
	tq := tsQuery(query)
	if tq == "" {
		return out, 0, false, nil
	}
	if at == 0 {
		needle := strings.ToLower(strings.TrimSpace(query))
		boards, err := s.Boards(ctx, a)
		if err != nil {
			return out, 0, false, err
		}
		for _, b := range boards {
			if b.DeletedAt == nil && strings.Contains(strings.ToLower(b.Title), needle) && len(out.Boards) < limit {
				out.Boards = append(out.Boards, b)
			}
		}
	}
	pattern := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(query))
	rows, next, more, err := searchpage.Page(at, limit, func(off, n int) ([]store.SearchDeckCardsRow, error) {
		return s.q.SearchDeckCards(ctx, store.SearchDeckCardsParams{Query: tq, Pattern: pattern, UserID: a.ID, Off: int32(off), Lim: int32(n)})
	}, nil)
	if err != nil {
		return out, 0, false, err
	}
	for _, r := range rows {
		out.Cards = append(out.Cards, FoundCard{ID: r.ID, BoardID: r.BoardID, Title: r.Title, Snippet: strings.Join(strings.Fields(r.Snippet), " "),
			Board: r.BoardTitle, Stack: r.StackTitle, DueAt: r.DueAt})
	}
	return out, next, more, nil
}
