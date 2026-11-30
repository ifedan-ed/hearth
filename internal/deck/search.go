package deck

import (
	"context"
	"regexp"
	"strings"
	"time"

	"hearth/internal/db/store"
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
func (s *Service) Search(ctx context.Context, a Actor, query string, limit int32) (Found, error) {
	out := Found{Boards: []Board{}, Cards: []FoundCard{}}
	tq := tsQuery(query)
	if tq == "" {
		return out, nil
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	boards, err := s.Boards(ctx, a)
	if err != nil {
		return out, err
	}
	for _, b := range boards {
		if b.DeletedAt == nil && strings.Contains(strings.ToLower(b.Title), needle) && int32(len(out.Boards)) < limit {
			out.Boards = append(out.Boards, b)
		}
	}
	pattern := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(query))
	rows, err := s.q.SearchDeckCards(ctx, store.SearchDeckCardsParams{Query: tq, Pattern: pattern, UserID: a.ID, Lim: limit})
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Cards = append(out.Cards, FoundCard{ID: r.ID, BoardID: r.BoardID, Title: r.Title, Snippet: strings.Join(strings.Fields(r.Snippet), " "),
			Board: r.BoardTitle, Stack: r.StackTitle, DueAt: r.DueAt})
	}
	return out, nil
}
