package appointments

// The owner's lists of bookings: the coming ones, and the past ones
// (those that are over, and the cancelled ones) a page at a time. Each
// says where the booking is held and whether its link still works, also
// after its booking page was deleted.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
	"hearth/internal/talk"
)

// pastPage is how many past bookings one request gives.
const pastPage = 25

// pastFrom is the cursor of the first page: after every booking.
var pastFrom = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// meetingStates says how the meetings made for bookings stand (Talk's).
type meetingStates interface {
	MeetingStates(ctx context.Context, owner int64, tokens []string, now time.Time) (map[string]talk.MeetingState, error)
}

// Bookings lists a person's coming bookings, soonest first.
func (s *Service) Bookings(ctx context.Context, u pim.User) ([]Booking, error) {
	rows, err := s.q.ApptBookings(ctx, store.ApptBookingsParams{OwnerID: u.ID, Since: s.now()})
	if err != nil {
		return nil, err
	}
	return s.ownerList(ctx, u, rows)
}

// PastBookings lists a person's bookings that are over or cancelled,
// newest first; words, when given, are in the name, address or title.
// after is the cursor the page before gave ("": the first
// page); next is "" on the last page.
func (s *Service) PastBookings(ctx context.Context, u pim.User, words, after string) (list []Booking, next string, err error) {
	before, id := pastFrom, int64(0)
	if after != "" {
		if before, id, err = readCursor(after); err != nil {
			return nil, "", err
		}
	}
	rows, err := s.q.ApptPastBookings(ctx, store.ApptPastBookingsParams{OwnerID: u.ID, Now: s.now(), Before: before, BeforeID: id, N: pastPage + 1, Words: strings.ToLower(strings.TrimSpace(words))})
	if err != nil {
		return nil, "", err
	}
	if len(rows) > pastPage {
		rows = rows[:pastPage]
		last := rows[pastPage-1]
		next = fmt.Sprintf("%d_%d", last.StartsAt.UnixMicro(), last.ID)
	}
	list, err = s.ownerList(ctx, u, rows)
	return list, next, err
}

// readCursor reads PastBookings' cursor: the start (microseconds, as the
// database keeps it) and id of the last booking seen.
func readCursor(c string) (time.Time, int64, error) {
	at, id, _ := strings.Cut(c, "_")
	us, err := strconv.ParseInt(at, 10, 64)
	n, err2 := strconv.ParseInt(id, 10, 64)
	if err != nil || err2 != nil || us > pastFrom.UnixMicro() || us < 0 {
		return time.Time{}, 0, fault.Invalid("cursor", "Unknown page of bookings")
	}
	return time.UnixMicro(us), n, nil
}

// ownerList is rows as their owner sees them: with the place, the link
// and whether it still works.
func (s *Service) ownerList(ctx context.Context, u pim.User, rows []store.ApptBooking) ([]Booking, error) {
	var tokens []string
	for _, r := range rows {
		if r.Meeting != nil {
			tokens = append(tokens, *r.Meeting)
		}
	}
	states := map[string]talk.MeetingState{}
	if m, ok := s.meetings.(meetingStates); ok && len(tokens) > 0 {
		var err error
		if states, err = m.MeetingStates(ctx, u.ID, tokens, s.now()); err != nil {
			return nil, err
		}
	}
	out := make([]Booking, 0, len(rows))
	pages := map[int64]Rules{}
	for _, r := range rows {
		b := bookingOf(r)
		b.MailRefused = r.MailRefused
		b.Location, b.JoinURL = s.bookedPlace(ctx, u, r, pages)
		if r.Meeting != nil {
			b.JoinURL = s.meetingLink(r)
			b.JoinState = talk.MeetingEnded
			if m, known := states[*r.Meeting]; known {
				b.Meeting, b.JoinState, b.Provider = *r.Meeting, m.State, m.Provider
			}
		} else if b.JoinURL != "" {
			b.JoinState = talk.MeetingOpen
			if !s.now().Before(r.EndsAt.Add(talk.MeetingGrace)) {
				b.JoinState = talk.MeetingEnded
			}
		}
		if b.JoinURL != "" && r.Status != "booked" {
			b.JoinState = talk.MeetingEnded
		}
		out = append(out, b)
	}
	return out, nil
}

// bookedPlace is a booking's place and the owner's own video address, as
// kept with it. A booking from before they were kept takes its page's
// (pages remembers those read); once that page is gone, its event in the
// owner's calendar is what still has them.
func (s *Service) bookedPlace(ctx context.Context, u pim.User, r store.ApptBooking, pages map[int64]Rules) (location, link string) {
	if r.BookedLocation == nil || r.BookedLink == nil {
		if r.PageID != nil {
			rules, ok := pages[*r.PageID]
			if !ok {
				if p, err := s.q.ApptPageByID(ctx, *r.PageID); err == nil {
					_ = json.Unmarshal(p.Rules, &rules)
				}
				pages[*r.PageID] = rules
			}
			location, link = rules.Location, rules.Link
		} else if _, _, cal, err := s.eventOf(ctx, u, r); err == nil {
			for _, c := range cal.Children {
				if c.Name == ical.CompEvent {
					location, _ = c.Props.Text(ical.PropLocation)
					if p := c.Props.Get(ical.PropURL); p != nil {
						link = p.Value
					}
					break
				}
			}
			// The event's place names the link too (whereText).
			location = strings.TrimSuffix(strings.TrimSuffix(location, link), " · ")
		}
	}
	if r.BookedLocation != nil {
		location = *r.BookedLocation
	}
	if r.BookedLink != nil {
		link = *r.BookedLink
	}
	return location, link
}

// AuditDeleted is the audit log's action for past bookings deleted: how
// many, and nothing of who had booked.
const AuditDeleted = "appointments.bookings_deleted"

// DeletePast deletes one of a person's past bookings, or all of them (id
// 0), and says how many. events: their events leave the calendar too. The
// event of a booking whose time is still to come (its meeting was ended
// early) always does: without its booking it would be an ordinary event,
// and an edit would invite the visitor to it. Nobody is told: what is
// deleted is over.
func (s *Service) DeletePast(ctx context.Context, u pim.User, id int64, events bool) (int, error) {
	var gone []store.ApptBooking
	now := s.now()
	err := s.tx(ctx, func(q *store.Queries) error {
		if err := q.ApptLockOwner(ctx, u.ID); err != nil {
			return err
		}
		var err error
		if gone, err = q.ApptDeletePast(ctx, store.ApptDeletePastParams{OwnerID: u.ID, ID: id, Now: now}); err != nil || len(gone) == 0 {
			return err
		}
		return audit.Record(ctx, q, audit.Actor{ID: u.ID, Name: u.Username}, AuditDeleted, audit.Target{Type: "booking", ID: id}, map[string]any{"count": len(gone)})
	})
	if err != nil {
		return 0, err
	}
	if id != 0 && len(gone) == 0 {
		return 0, ErrNotFound
	}
	// The rows are gone: a closed tab must not leave some events behind.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer stop()
	for _, b := range gone {
		if b.Status == "booked" && (events || b.EndsAt.After(now)) {
			s.removeCancelledEvent(ctx, u, b)
		}
	}
	return len(gone), nil
}
