package mailapp

import (
	"context"
	"slices"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Colours are the names a mailbox's colour can take (mail_accounts.colour).
// The web app turns each into a shade for light and one for dark
// (web/src/screens/mail/mail.css, --mail-c-*), so the database holds a
// name, never a value that would look wrong in the other theme. The order
// is the order new mailboxes take them in: neighbours differ in hue and
// lightness, so the first few mailboxes are easy to tell apart.
var Colours = []string{"blue", "orange", "violet", "green", "pink", "teal", "amber", "slate"}

// ErrBadColour is a colour that is not one of Colours.
var ErrBadColour = fault.New(400, "bad_colour", "Choose one of the mailbox colours")

// pickColour is the colour for a person's next mailbox: the first of
// Colours none of their mailboxes has, or, with every one taken, the one
// fewest have (the first of those), so a ninth mailbox repeats the least
// used colour rather than always blue.
func pickColour(used []string) string {
	count := make(map[string]int, len(Colours))
	for _, c := range used {
		count[c]++
	}
	best := Colours[0]
	for _, c := range Colours {
		if count[c] < count[best] {
			best = c
		}
		if count[c] == 0 {
			return c
		}
	}
	return best
}

// nextColour reads the person's mailboxes and picks the colour for a new one.
func (s *Service) nextColour(ctx context.Context, q *store.Queries, userID int64) (string, error) {
	rows, err := q.MailAccounts(ctx, userID)
	if err != nil {
		return "", err
	}
	used := make([]string, len(rows))
	for i, r := range rows {
		used[i] = r.Colour
	}
	return pickColour(used), nil
}

// SetColour changes one of the person's mailboxes' colour and tells their
// open tabs, which redraw the sidebar and lists.
func (s *Service) SetColour(ctx context.Context, u User, id int64, colour string) (MailAccount, error) {
	if !slices.Contains(Colours, colour) {
		return MailAccount{}, ErrBadColour
	}
	n, err := store.New(s.pool).SetMailColour(ctx, store.SetMailColourParams{ID: id, UserID: u.ID, Colour: colour})
	if err != nil {
		return MailAccount{}, err
	}
	if n == 0 {
		return MailAccount{}, ErrNoAccount
	}
	s.announceAccounts(ctx, u.ID)
	return s.Account(ctx, u, id)
}
