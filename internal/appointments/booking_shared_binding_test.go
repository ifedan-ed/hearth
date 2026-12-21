package appointments

import (
	"errors"
	"strings"
	"testing"

	"hearth/internal/pim"
)

// A booking page can target a writable calendar shared by another
// member. The calendar owner and page owner see the same booked event.
// Neither editor may detach its meeting and strand the visitor.
func TestBookingMeetingInSharedCalendar(t *testing.T) {
	e := newEnv(t)
	e.s.SetMeetings(&fakeMeetings{})
	pageOwner, calendarOwner := e.user("mina", "Africa/Lagos"), e.user("jon", "Africa/Lagos")
	shared := e.calendar(calendarOwner)
	if _, err := e.p.ShareWith(e.ctx, calendarOwner, shared.ID, "user", pageOwner.ID, true); err != nil {
		t.Fatal(err)
	}
	page := e.page(pageOwner, func(in *PageInput) {
		in.CalendarID = shared.ID
		in.Rules.Link, in.Rules.TalkMeeting = "", true
	})
	b, _, err := e.book(page, "2026-11-30 09:00", "Sam")
	if err != nil {
		t.Fatal(err)
	}
	for _, editor := range []pim.User{pageOwner, calendarOwner} {
		t.Run(editor.Username, func(t *testing.T) {
			coll, err := e.p.Collection(e.ctx, editor, shared.ID)
			if err != nil || !coll.Writable {
				t.Fatal("missing writable calendar", err)
			}
			obj, err := e.p.Object(e.ctx, editor, coll, b.EventURI)
			if err != nil {
				t.Fatal(err)
			}
			token, _ := pim.MeetingOf(obj.Data)
			if token == "" {
				t.Fatal("booking has no invitation")
			}
			view, err := e.p.GetEvent(e.ctx, editor, coll, obj.URI, "")
			if err != nil || !view.Booking {
				t.Error("event editor missed the shared booking", err)
			}
			pin, err := e.p.MeetingForEdit(e.ctx, editor, coll, obj.URI, obj.ETag)
			if err != nil || pin.BookingTitle != b.Title || pin.Token != token {
				t.Error("meeting lookup missed the page title or original invitation", err)
			}
			data := strings.Replace(obj.Data, pim.PropTalkMeeting+":"+token+"\r\n", "", 1)
			if data == obj.Data {
				t.Fatal("missing invitation change")
			}
			_, _, err = e.p.PutObject(e.ctx, editor, coll, obj.URI, []byte(data), pim.Put{Origin: "web", IfMatch: obj.ETag})
			if !errors.Is(err, pim.ErrBookingMeeting) {
				t.Error("shared booking allowed a different meeting", err)
			}
			current, err := e.p.Object(e.ctx, editor, coll, obj.URI)
			if err != nil || current.ETag != obj.ETag {
				t.Fatal("rejected meeting change modified the original event", err)
			}
		})
	}
}
