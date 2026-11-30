package mailapp

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-vcard"

	"hearth/internal/fault"
	"hearth/internal/pim"
)

// Mail and Hearth Contacts are one contact book: recipients come from
// it, senders are looked up in it, and a sender's signature can fill a
// card in it (after the person checked what was found).

// ContactHit is one address of one contact.
type ContactHit struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type contactRef struct {
	book  int64
	uri   string
	name  string
	email string
}

type contactCache struct {
	at   time.Time
	refs []contactRef
}

var (
	contactsMu sync.Mutex
	contactsBy = map[int64]contactCache{}
)

// contactTTL: the address index is kept this long per person; edits in
// Contacts show in mail suggestions after at most this.
const contactTTL = 30 * time.Second

// addressIndex is every address of every contact the person sees, read
// once and kept briefly: autocomplete asks on each keystroke.
func (s *Service) addressIndex(ctx context.Context, u User) ([]contactRef, error) {
	contactsMu.Lock()
	if c, ok := contactsBy[u.ID]; ok && time.Since(c.at) < contactTTL {
		contactsMu.Unlock()
		return c.refs, nil
	}
	contactsMu.Unlock()
	books, err := s.pim.Collections(ctx, u.pim(), pim.KindAddressBook)
	if err != nil {
		return nil, err
	}
	var refs []contactRef
	for _, b := range books {
		objs, err := s.pim.Objects(ctx, u.pim(), b)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			cards, err := pim.ParseVCards([]byte(o.Data))
			if err != nil || len(cards) == 0 {
				continue
			}
			card := cards[0]
			name := card.PreferredValue(vcard.FieldFormattedName)
			for _, f := range card[vcard.FieldEmail] {
				if e := strings.TrimSpace(f.Value); strings.Contains(e, "@") {
					refs = append(refs, contactRef{book: b.ID, uri: o.URI, name: name, email: e})
				}
			}
		}
	}
	contactsMu.Lock()
	contactsBy[u.ID] = contactCache{at: time.Now(), refs: refs}
	contactsMu.Unlock()
	return refs, nil
}

// forgetContacts drops the index after this package changed a card.
func forgetContacts(userID int64) {
	contactsMu.Lock()
	delete(contactsBy, userID)
	contactsMu.Unlock()
}

// SearchContacts suggests recipients: names or addresses starting with
// the words typed rank first, then those merely containing them.
func (s *Service) SearchContacts(ctx context.Context, u User, q string, limit int) ([]ContactHit, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	out := []ContactHit{}
	if q == "" {
		return out, nil
	}
	refs, err := s.addressIndex(ctx, u)
	if err != nil {
		return nil, err
	}
	type scored struct {
		h     ContactHit
		score int
	}
	var hits []scored
	seen := map[string]bool{}
	for _, r := range refs {
		e, n := strings.ToLower(r.email), strings.ToLower(r.name)
		score := 0
		switch {
		case strings.HasPrefix(e, q), strings.HasPrefix(n, q):
			score = 2
		case strings.Contains(n, " "+q):
			score = 2
		case strings.Contains(e, q), strings.Contains(n, q):
			score = 1
		}
		if score == 0 || seen[e] {
			continue
		}
		seen[e] = true
		hits = append(hits, scored{ContactHit{Name: r.name, Email: r.email}, score})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return strings.ToLower(hits[i].h.Name) < strings.ToLower(hits[j].h.Name)
	})
	for i := 0; i < len(hits) && i < limit; i++ {
		out = append(out, hits[i].h)
	}
	return out, nil
}

// KnownSenders says which addresses are in the person's contacts.
func (s *Service) KnownSenders(ctx context.Context, u User, emails []string) (map[string]bool, error) {
	refs, err := s.addressIndex(ctx, u)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, r := range refs {
		have[strings.ToLower(r.email)] = true
	}
	out := map[string]bool{}
	for _, e := range emails {
		e = strings.ToLower(strings.TrimSpace(e))
		out[e] = have[e]
	}
	return out, nil
}

// ContactDetails are what a signature offered and the person confirmed.
type ContactDetails struct {
	Name    string `json:"name" maxLength:"200"`
	Email   string `json:"email" maxLength:"254"`
	Phone   string `json:"phone,omitempty" maxLength:"64"`
	Org     string `json:"org,omitempty" maxLength:"200"`
	Title   string `json:"title,omitempty" maxLength:"200"`
	Address string `json:"address,omitempty" maxLength:"500"`
	URL     string `json:"url,omitempty" maxLength:"500"`
}

// SaveContact adds a sender to the default address book, or fills in the
// card that already has their address: a new phone number goes next to
// the old ones, empty fields are filled, nothing is overwritten.
// It returns "created" or "updated".
func (s *Service) SaveContact(ctx context.Context, u User, d ContactDetails) (string, error) {
	d.Email = strings.TrimSpace(d.Email)
	if !strings.Contains(d.Email, "@") {
		return "", fault.New(400, "bad_email", "The contact needs an email address")
	}
	defer forgetContacts(u.ID)
	refs, err := s.addressIndex(ctx, u)
	if err != nil {
		return "", err
	}
	for _, r := range refs {
		if !strings.EqualFold(r.email, d.Email) {
			continue
		}
		book, err := s.pim.Collection(ctx, u.pim(), r.book)
		if err != nil || book.Access < pim.AccessWrite {
			continue
		}
		c, err := s.pim.Contact(ctx, u.pim(), book, r.uri)
		if err != nil {
			return "", err
		}
		fill(&c, d)
		_, err = s.pim.UpdateContact(ctx, u.pim(), book, r.uri, c.ETag, c)
		return "updated", err
	}
	book, err := s.defaultBook(ctx, u)
	if err != nil {
		return "", err
	}
	c := pim.Contact{FN: strings.TrimSpace(d.Name), Emails: []pim.Typed{{Type: "work", Value: d.Email}}}
	if c.FN == "" {
		c.FN = d.Email
	}
	given, family, _ := strings.Cut(c.FN, " ")
	if !strings.Contains(c.FN, "@") {
		c.Name = pim.ContactName{Given: given, Family: family}
	}
	fill(&c, d)
	_, err = s.pim.CreateContact(ctx, u.pim(), book, c)
	return "created", err
}

// fill adds what the card lacks.
func fill(c *pim.Contact, d ContactDetails) {
	if p := strings.TrimSpace(d.Phone); p != "" && !slices.ContainsFunc(c.Phones, func(t pim.Typed) bool { return digits(t.Value) == digits(p) }) {
		c.Phones = append(c.Phones, pim.Typed{Type: "work", Value: p})
	}
	if c.Org == "" {
		c.Org = strings.TrimSpace(d.Org)
	}
	if c.Title == "" {
		c.Title = strings.TrimSpace(d.Title)
	}
	if u := strings.TrimSpace(d.URL); u != "" && !slices.ContainsFunc(c.URLs, func(t pim.Typed) bool { return strings.EqualFold(t.Value, u) }) {
		c.URLs = append(c.URLs, pim.Typed{Type: "work", Value: u})
	}
	if a := strings.TrimSpace(d.Address); a != "" && len(c.Addresses) == 0 {
		c.Addresses = append(c.Addresses, pim.ContactAddress{Type: "work", Street: a})
	}
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// defaultBook is the person's own first writable address book.
func (s *Service) defaultBook(ctx context.Context, u User) (pim.Collection, error) {
	books, err := s.pim.Collections(ctx, u.pim(), pim.KindAddressBook)
	if err != nil {
		return pim.Collection{}, err
	}
	for _, b := range books {
		if b.OwnerID == u.ID && b.Access >= pim.AccessWrite {
			return b, nil
		}
	}
	return pim.Collection{}, fault.New(409, "no_address_book", "You have no address book to save to")
}
