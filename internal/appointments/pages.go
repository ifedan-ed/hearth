package appointments

// Booking pages as their owner manages them.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/text/unicode/norm"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/quota"
)

// Page is a booking page as its owner sees it.
type Page struct {
	ID    int64  `json:"id"`
	Slug  string `json:"slug"`
	URL   string `json:"url"`
	Title string `json:"title"`
	// Active: the page takes bookings.
	Active bool `json:"active"`
	// CalendarID is where bookings go; 0 when that calendar was deleted or
	// is no longer shared with them
	// (the page takes no bookings until another is chosen).
	CalendarID int64 `json:"calendarId"`
	Rules      Rules `json:"rules"`
	// Unavailable names the meeting services the page offers that are
	// switched off or no longer connected: bookers are not offered them.
	// Closed: nothing else is left, so the page takes no bookings.
	Unavailable []string `json:"unavailable,omitempty"`
	Closed      bool     `json:"closed,omitempty"`
}

// PageInput is a new page or a change to one.
type PageInput struct {
	// Slug is the page's address; made from the title when empty.
	Slug       string `json:"slug,omitempty" maxLength:"63"`
	Title      string `json:"title" minLength:"1" maxLength:"200"`
	Active     bool   `json:"active"`
	CalendarID int64  `json:"calendarId"`
	Rules      Rules  `json:"rules"`
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,62}$`)

// slugFrom makes an address from a title: lower case letters and digits
// joined by dashes, accents dropped, and four random characters so two
// pages called "Office hours" do not collide.
func slugFrom(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFKD.String(strings.ToLower(title)) {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case unicode.Is(unicode.Mn, r):
			// an accent, dropped
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "meet"
	}
	return base + "-" + randomHex(2)
}

func (s *Service) pageOf(r store.ApptPage) (Page, error) {
	var rules Rules
	if err := json.Unmarshal(r.Rules, &rules); err != nil {
		return Page{}, err
	}
	p := Page{ID: r.ID, Slug: r.Slug, URL: s.origin + "/p/book/" + r.Slug, Title: r.Title, Active: r.Active, Rules: rules}
	if r.CalendarID != nil {
		p.CalendarID = *r.CalendarID
	}
	return p, nil
}

// Pages lists a person's booking pages.
func (s *Service) Pages(ctx context.Context, u pim.User) ([]Page, error) {
	rows, err := s.q.ApptPages(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Page, 0, len(rows))
	for _, r := range rows {
		if r.CalendarID, err = s.pageCalendar(ctx, u, r); err != nil {
			return nil, err
		}
		p, err := s.pageOf(r)
		if err != nil {
			return nil, err
		}
		o := offer{page: r, rules: p.Rules, owner: u}
		open, _, ok := s.openWays(ctx, o)
		for _, w := range p.Rules.Ways() {
			if !slices.ContainsFunc(open, func(x Way) bool { return x.key() == w.key() }) {
				p.Unavailable = append(p.Unavailable, w.name())
			}
		}
		p.Closed = !ok
		out = append(out, p)
	}
	return out, nil
}

// check validates a page's input as its owner: the rules, the address,
// and calendars they may write (bookings) and read (busy time).
func (s *Service) check(ctx context.Context, u pim.User, id int64, in *PageInput) error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return fault.Invalid("title", "Give the page a name")
	}
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if in.Slug == "" {
		in.Slug = slugFrom(in.Title)
	}
	if !slugRe.MatchString(in.Slug) {
		return fault.Invalid("slug", "The address is 3 to 63 letters, digits and dashes")
	}
	if err := in.Rules.Check(); err != nil {
		return err
	}
	if err := s.pinConference(ctx, u.ID, id, in); err != nil {
		return err
	}
	if in.Active && in.Rules.PlugNmeet && !s.PlugNmeetOn() {
		return fault.Invalid("rules_plugNmeet", "plugNmeet is unavailable. Choose another appointment type.")
	}
	if in.Active && in.Rules.TalkMeeting && !s.TalkMeetingsOn() {
		return fault.Invalid("rules_talkMeeting", "Talk calls are unavailable. Choose another appointment type.")
	}
	// A length no way to meet of the page can take would never be offered.
	if ways := in.Rules.Ways(); in.Active && slices.ContainsFunc(ways, Way.made) {
		longest, err := quota.LongestMeeting(ctx, s.q, u.ID)
		if err != nil {
			return err
		}
		if len(in.Rules.lengths(ways, longest)) < len(in.Rules.Durations) {
			return quota.TooLong(longest)
		}
	}
	if err := s.writableCalendar(ctx, u, in.CalendarID); err != nil {
		return err
	}
	// A calendar deleted, or no longer shared with them, goes from the page:
	// the form cannot show it, and looking for free times passes over it.
	kept := []int64{}
	for _, id := range in.Rules.BusyCalendars {
		_, err := s.pim.Collection(ctx, u, id)
		if errors.Is(err, pim.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		kept = append(kept, id)
	}
	in.Rules.BusyCalendars = kept
	return nil
}

// writableCalendar refuses a calendar the owner cannot write events to.
func (s *Service) writableCalendar(ctx context.Context, u pim.User, id int64) error {
	c, err := s.pim.Collection(ctx, u, id)
	if err != nil || !c.Writable || c.Kind != pim.KindCalendar || !c.Has(pim.CompEvent) {
		return fault.Invalid("calendarId", "Choose a calendar of yours for the bookings")
	}
	return nil
}

func slugTaken(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrSlugTaken
	}
	return err
}

// CreatePage makes a booking page.
func (s *Service) CreatePage(ctx context.Context, u pim.User, in PageInput) (Page, error) {
	if err := s.check(ctx, u, 0, &in); err != nil {
		return Page{}, err
	}
	raw, err := json.Marshal(in.Rules)
	if err != nil {
		return Page{}, err
	}
	r, err := s.q.ApptCreatePage(ctx, store.ApptCreatePageParams{OwnerID: u.ID, Slug: in.Slug, Title: in.Title, Active: in.Active,
		CalendarID: &in.CalendarID, Rules: raw})
	if err != nil {
		return Page{}, slugTaken(err)
	}
	return s.pageOf(r)
}

// UpdatePage changes a booking page. Bookings already made keep their
// times; new rules apply to new bookings.
func (s *Service) UpdatePage(ctx context.Context, u pim.User, id int64, in PageInput) (Page, error) {
	if err := s.check(ctx, u, id, &in); err != nil {
		return Page{}, err
	}
	raw, err := json.Marshal(in.Rules)
	if err != nil {
		return Page{}, err
	}
	r, err := s.q.ApptUpdatePage(ctx, store.ApptUpdatePageParams{ID: id, OwnerID: u.ID, Slug: in.Slug, Title: in.Title, Active: in.Active,
		CalendarID: &in.CalendarID, Rules: raw})
	if err != nil {
		return Page{}, slugTaken(notFound(err))
	}
	return s.pageOf(r)
}

// DeletePage removes a booking page. Its bookings stay, with their
// events, their bookers' cancel links and where they are held: a booking
// from before each kept its own place takes the page's now.
func (s *Service) DeletePage(ctx context.Context, u pim.User, id int64) error {
	return s.tx(ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(ctx, u.ID); err != nil {
			return err
		}
		r, err := q.ApptPage(ctx, store.ApptPageParams{ID: id, OwnerID: u.ID})
		if err != nil {
			return notFound(err)
		}
		var rules Rules
		if err := json.Unmarshal(r.Rules, &rules); err != nil {
			return err
		}
		if err := q.ApptKeepPlace(ctx, store.ApptKeepPlaceParams{Location: rules.Location, Link: rules.Link, PageID: id, OwnerID: u.ID}); err != nil {
			return err
		}
		n, err := q.ApptDeletePage(ctx, store.ApptDeletePageParams{ID: id, OwnerID: u.ID})
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}
