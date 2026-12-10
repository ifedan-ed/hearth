package pim

import (
	"context"
	"strings"

	"github.com/emersion/go-vcard"

	"hearth/internal/db/store"
)

// Contacts by mail address: who Mail suggests as a recipient, and whether
// a sender is in someone's contacts (the mail app, and Hearth Mail's spam
// filter through internal/mailchannel).
//
// Both ask the database for candidates by the search text stored beside
// each card (it holds the name and every address, lower case) and read
// only those cards. Reading every card of a person to find one address
// does not scale: a card with a photo is megabytes, and a mail server
// asks this for each sender it has not seen in the last minutes, so
// nothing kept in memory would be warm either. The candidates are then
// read exactly (the EMAIL lines), because the search text also holds
// notes and places, where a quoted address makes nobody a contact.

// FoldAddress is a mail address as it is compared: trimmed, and A to Z
// lower-cased, nothing else. Unicode lower-casing would make lookalikes
// equal to plain addresses (the Kelvin sign U+212A lower-cases to "k",
// the dotted I U+0130 to "i"), so a sender writing "\u212aim@example.org"
// would count as the contact kim@example.org. An address with other
// letters only ever equals itself.
func FoldAddress(s string) string {
	s = strings.TrimSpace(s)
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// AddressShaped reports whether a folded address has the least shape of
// one: something, one @, and a domain with a dot inside it. Anything
// shorter is never looked up: "a@b" would be found inside nearly every
// card's text, and each candidate is read.
func AddressShaped(e string) bool {
	local, domain, ok := strings.Cut(e, "@")
	dot := strings.LastIndexByte(domain, '.')
	return ok && local != "" && !strings.Contains(domain, "@") && dot > 0 && dot < len(domain)-1
}

// CardAddress is one address of one contact a person reads.
type CardAddress struct {
	// BookID and URI name the card (/contacts/{book}/{uri}).
	BookID int64
	URI    string
	// Name is the card's formatted name; empty when it has none.
	Name string
	// Email is the address as the card writes it.
	Email string
	// HasPhoto: the card carries a picture.
	HasPhoto bool
}

// addressBooks is the address books userID reads: their own and those
// shared with them (Readable's rule), without making anyone's first one.
func (s *Service) addressBooks(ctx context.Context, userID int64) ([]int64, error) {
	all, err := s.Readable(ctx, userID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range all {
		if r.Kind == KindAddressBook {
			ids = append(ids, r.ID)
		}
	}
	return ids, nil
}

// cardAddresses reads a stored card's addresses; a card that cannot be
// read holds none (it was checked when stored, so this is a card written
// before a rule changed, and it is skipped rather than failing the list).
func cardAddresses(book int64, uri, data string) []CardAddress {
	cards, err := ParseVCards([]byte(data))
	if err != nil || len(cards) == 0 {
		return nil
	}
	c := cards[0]
	name := strings.TrimSpace(c.PreferredValue(vcard.FieldFormattedName))
	photo := false
	for _, f := range c[vcard.FieldPhoto] {
		photo = photo || strings.TrimSpace(f.Value) != ""
	}
	var out []CardAddress
	for _, f := range c[vcard.FieldEmail] {
		if e := strings.TrimSpace(f.Value); strings.Contains(e, "@") {
			out = append(out, CardAddress{BookID: book, URI: uri, Name: name, Email: e, HasPhoto: photo})
		}
	}
	return out
}

// CardsWithAddresses finds the contacts userID reads that hold any of
// these mail addresses (compared by FoldAddress; anything not shaped as
// an address is left out), one entry per card and matching address, in
// the books' order.
func (s *Service) CardsWithAddresses(ctx context.Context, userID int64, emails []string) ([]CardAddress, error) {
	want := map[string]bool{}
	var list []string
	for _, e := range emails {
		if e = FoldAddress(e); AddressShaped(e) && !want[e] {
			want[e] = true
			list = append(list, e)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	books, err := s.addressBooks(ctx, userID)
	if err != nil || len(books) == 0 {
		return nil, err
	}
	rows, err := s.q.CardsNamingAddresses(ctx, store.CardsNamingAddressesParams{CollectionIds: books, Addresses: list})
	if err != nil {
		return nil, err
	}
	var out []CardAddress
	for _, r := range rows {
		for _, a := range cardAddresses(r.CollectionID, r.Uri, r.Data) {
			if want[FoldAddress(a.Email)] {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// suggestSpare is how many more candidates than suggestions are read:
// some match only by a note or a place and are dropped once read.
const suggestSpare = 4

// SuggestCards finds the addresses of contacts userID reads whose name
// or address holds the words typed, at most limit: those where the name,
// a word of it or the address starts with them first, then the others,
// each group by name. An address is listed once, under the first card
// that has it.
func (s *Service) SuggestCards(ctx context.Context, userID int64, typed string, limit int) ([]CardAddress, error) {
	q := strings.ToLower(strings.TrimSpace(typed))
	if q == "" || limit <= 0 {
		return nil, nil
	}
	books, err := s.addressBooks(ctx, userID)
	if err != nil || len(books) == 0 {
		return nil, err
	}
	rows, err := s.q.CardsMatchingText(ctx, store.CardsMatchingTextParams{CollectionIds: books, Query: q, Lim: int32(limit*suggestSpare + 20)})
	if err != nil {
		return nil, err
	}
	// The rows come starts-with first, then by name; the exact reading
	// keeps that order within each of its own two groups.
	var first, rest []CardAddress
	seen := map[string]bool{}
	for _, r := range rows {
		for _, a := range cardAddresses(r.CollectionID, r.Uri, r.Data) {
			e, n := strings.ToLower(a.Email), strings.ToLower(a.Name)
			if seen[e] {
				continue
			}
			switch {
			case strings.HasPrefix(e, q), strings.HasPrefix(n, q), strings.Contains(n, " "+q):
				first = append(first, a)
			case strings.Contains(e, q), strings.Contains(n, q):
				rest = append(rest, a)
			default:
				continue
			}
			seen[e] = true
		}
	}
	out := append(first, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
