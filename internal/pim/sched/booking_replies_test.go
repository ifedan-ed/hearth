package sched_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/emersion/go-ical"

	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

// An old guest link and a local calendar reply both identify an event by
// UID. Only the imported copy is in a calendar the organiser owns after
// the MOVE. Both answers belong on the live booking in the shared one.
func TestBookingGuestRepliesAfterSharedMove(t *testing.T) {
	r := reserve(t, true)
	bob, host := r.user("bob"), r.user("host")
	initial := r.invite(t, bob.Email, extraGuest)
	r.sent(t, sched.MethodRequest)
	link := r.s.LegacyBookingLinkForTest(r.owner.ID, initial.New.UID, extraGuest)

	target := r.personal(host)
	if _, err := r.p.ShareWith(r.ctx, host, target.ID, "user", r.owner.ID, true); err != nil {
		t.Fatal(err)
	}
	shared, err := r.p.Collection(r.ctx, r.owner, target.ID)
	if err != nil || !shared.Writable || shared.Owned {
		t.Fatal("missing writable shared calendar", err)
	}
	moved, err := r.p.MoveObject(r.ctx, r.owner, r.calendar, initial.New.URI, shared, "moved.ics")
	if err != nil || moved.ID != initial.New.ID {
		t.Fatal("booking did not move to the shared calendar", err)
	}
	answer := func(method string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, link, strings.NewReader("answer=accept"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res := httptest.NewRecorder()
		r.mux.ServeHTTP(res, req)
		return res
	}
	// The old address is gone. The invitation must still work before
	// anyone imports a copy into the original calendar.
	if res := answer(http.MethodGet); res.Code != http.StatusOK {
		t.Error("old invitation stopped working after the move", res.Code)
	}
	imported, _, err := r.p.PutObject(r.ctx, r.owner, r.calendar, "archive.ics", []byte(initial.New.Data), pim.Put{Origin: pim.OriginImport})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("old invitation", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			res := answer(method)
			r.checkGuest(t, res.Body.String())
			if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), r.booking.Title) {
				t.Fatal("guest could not answer the original invitation", method, res.Code)
			}
			a := attendee(r.get(r.owner, shared, moved.URI), extraGuest)
			if a == nil || (a.Params.Get(ical.ParamParticipationStatus) == sched.PartAccepted) != (method == http.MethodPost) {
				t.Fatal("only POST should accept the invitation on the live event", method)
			}
		}
	})

	t.Run("local calendar", func(t *testing.T) {
		copies, err := r.p.CopiesOf(r.ctx, bob.ID, moved.UID)
		if err != nil || len(copies) != 1 {
			t.Fatal("missing local guest copy", err)
		}
		if _, err := r.p.Respond(r.ctx, bob, r.personal(bob), copies[0].URI, copies[0].ETag, "", sched.PartAccepted); err != nil {
			t.Fatal(err)
		}
		a := attendee(r.get(r.owner, shared, moved.URI), bob.Email)
		if a == nil || a.Params.Get(ical.ParamParticipationStatus) != sched.PartAccepted {
			t.Fatal("the local reply missed the live booking")
		}
	})

	if _, err := r.service.CancelByToken(r.ctx, r.token); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		res := answer(method)
		r.checkGuest(t, res.Body.String())
		if res.Code != http.StatusNotFound {
			t.Error("old link followed the archive after cancellation", method, res.Code)
		}
	}
	unchanged, err := r.p.Object(r.ctx, r.owner, r.calendar, imported.URI)
	if err != nil || unchanged.ETag != imported.ETag {
		t.Fatal("a reply changed the imported copy", err)
	}
}

// A slow worker can see two cancellations for one guest. Reinviting
// them supersedes their removal, even when the booking itself is then
// cancelled before the worker gets as far as the first letter.
func TestBookingGuestReinvitedBeforeCancellation(t *testing.T) {
	r := reserve(t, false)
	r.invite(t, extraGuest)
	r.sent(t, sched.MethodRequest)
	r.edit(t, func(c *ical.Component) {
		for i, a := range c.Props[ical.PropAttendee] {
			if strings.EqualFold(a.Value, "mailto:"+extraGuest) {
				people := c.Props[ical.PropAttendee]
				c.Props[ical.PropAttendee] = append(people[:i], people[i+1:]...)
				return
			}
		}
		t.Fatal("missing original guest")
	})
	r.invite(t, extraGuest)
	last, err := r.p.GetEvent(r.ctx, r.owner, r.calendar, r.booking.EventURI, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.CancelByToken(r.ctx, r.token); err != nil {
		t.Fatal(err)
	}
	cancel := r.sent(t, sched.MethodCancel)
	if !strings.Contains(string(cancel.Calendar), "\r\nSEQUENCE:"+strconv.Itoa(last.Sequence+1)+"\r\n") {
		t.Fatal("guest received the earlier removal instead of the booking cancellation")
	}
}
