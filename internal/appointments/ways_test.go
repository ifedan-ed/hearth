package appointments

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
	"hearth/internal/talk"
)

const nextRoom = "https://meet.hearth.test/room"

// Pages stored before Rules.Meet: read as the one way they said, checked
// and stored again without a change.
func TestOldRulesKeepTheirWay(t *testing.T) {
	conn := strings.Repeat("A", 43)
	for stored, want := range map[string][]Way{
		`{"location":"","link":""}`:                                                                     nil,
		`{"location":"Room 4","link":""}`:                                                               {{Kind: wayPlace, Location: "Room 4"}},
		`{"location":"","link":"` + nextRoom + `"}`:                                                     {{Kind: wayLink, Link: nextRoom}},
		`{"location":"Room 4","link":"` + nextRoom + `"}`:                                               {{Kind: wayLink, Location: "Room 4", Link: nextRoom}},
		`{"location":"Room 4","link":"","talkMeeting":true}`:                                            {{Kind: wayTalk, Location: "Room 4"}},
		`{"location":"","link":"","plugNmeet":true,"plugNmeetRecording":true}`:                          {{Kind: wayPlugNmeet, Recording: true}},
		`{"location":"","link":"","plugNmeet":true}`:                                                    {{Kind: wayPlugNmeet}},
		`{"location":"","link":"","callback":true}`:                                                     {{Kind: wayCall}},
		`{"location":"","link":"","conferenceProvider":"zoom","conferenceConnectionId":"` + conn + `"}`: {{Kind: wayConference, Provider: "zoom", ConnectionID: conn}},
	} {
		r := rules("UTC", weekdays(Span{"09:00", "17:00"}))
		if err := json.Unmarshal([]byte(stored), &r); err != nil {
			t.Fatal(err)
		}
		if got := r.Ways(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", stored, got, want)
		}
		before := r.legacy()
		if err := r.Check(); err != nil {
			t.Errorf("%s: %v", stored, err)
		}
		out, _ := json.Marshal(r)
		if r.legacy() != before || strings.Contains(string(out), `"meet"`) || strings.Contains(string(out), "callMe") {
			t.Errorf("%s stored as %s", stored, out)
		}
		// Saying the same one way in the new field stores the same page.
		if len(want) == 1 {
			n := r.with(Way{})
			n.Meet = want
			if err := n.Check(); err != nil || !reflect.DeepEqual(n, r) {
				t.Errorf("%s by Meet: %+v, %v", stored, n, err)
			}
		}
	}
}

func TestRulesMeet(t *testing.T) {
	base := func(ways ...Way) Rules {
		r := rules("UTC", weekdays(Span{"09:00", "17:00"}))
		r.Meet = ways
		return r
	}
	r := base(Way{Kind: wayTalk, Phone: "stray", Link: "stray", Recording: true}, Way{Kind: wayCallMe, Phone: "+44 (0)20 7946 0000", Location: "stray"}, Way{Kind: wayPlace, Location: " Room 4 "})
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	want := []Way{{Kind: wayTalk}, {Kind: wayCallMe, Phone: "+44 207 946 0000"}, {Kind: wayPlace, Location: "Room 4"}}
	if !reflect.DeepEqual(r.Meet, want) {
		t.Fatalf("%+v", r.Meet)
	}
	// An older server reads the first way in the fields it knows.
	if !r.TalkMeeting || r.Location != "" || r.Link != "" {
		t.Fatalf("older fields: %+v", r.legacy())
	}
	again := r
	if err := again.Check(); err != nil || !reflect.DeepEqual(again, r) {
		t.Fatalf("a second save changed the page: %+v, %v", again, err)
	}
	// A program that knows only those fields sends the list back with its
	// own change beside it: its change is what the owner asked for.
	old := r
	old.TalkMeeting, old.Link = false, nextRoom
	if err := old.Check(); err != nil || len(old.Meet) != 0 || old.Link != nextRoom {
		t.Fatalf("an older editor's change was lost: %+v, %v", old, err)
	}
	// The number to call is for those who have booked: an older server,
	// which would show the place to anyone, is not told it.
	call := base(Way{Kind: wayCallMe, Phone: "+442079460000"})
	if err := call.Check(); err != nil || call.Location != "Phone call" || len(call.Meet) != 1 {
		t.Fatalf("%+v, %v", call, err)
	}
	for name, ways := range map[string][]Way{
		"twice":           {{Kind: wayPlace, Location: "A"}, {Kind: wayPlace, Location: "B"}},
		"zoom twice":      {{Kind: wayConference, Provider: "zoom", ConnectionID: strings.Repeat("A", 43)}, {Kind: wayConference, Provider: "zoom", ConnectionID: strings.Repeat("B", 43)}},
		"unknown":         {{Kind: "pigeon"}},
		"no kind":         {{Location: "Room 4"}},
		"no number":       {{Kind: wayCallMe}},
		"local number":    {{Kind: wayCallMe, Phone: "020 7946 0000"}},
		"no link":         {{Kind: wayTalk}, {Kind: wayLink}},
		"bad link":        {{Kind: wayTalk}, {Kind: wayLink, Link: "javascript:alert(1)"}},
		"no account":      {{Kind: wayTalk}, {Kind: wayConference, Provider: "zoom"}},
		"no service":      {{Kind: wayTalk}, {Kind: wayConference}},
		"unknown service": {{Kind: wayTalk}, {Kind: wayConference, Provider: "pager", ConnectionID: strings.Repeat("A", 43)}},
	} {
		if r := base(ways...); r.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// everyWay is a page offering five ways at once.
func (e *env) everyWay(u pim.User) Page {
	return e.page(u, func(in *PageInput) {
		in.Rules.Location, in.Rules.Link = "", ""
		in.Rules.Meet = []Way{{Kind: wayPlace, Location: "Room 4"}, {Kind: wayCall}, {Kind: wayCallMe, Phone: "+44 20 7946 0000"},
			{Kind: wayTalk}, {Kind: wayLink, Link: nextRoom}}
	})
}

// Each way picked on one page: only what it needs is made and asked for,
// and the event, the mails, the file, the booking's page, the owner's
// list, the reminder and a move all tell that way and no other.
func TestEachWayToMeet(t *testing.T) {
	const theirs = "+1 202 555 0142"
	all := []string{"Room 4", "will call you", "+44 207 946 0000", "/meet/", nextRoom}
	for _, tt := range []struct {
		how, phone string
		made       int
		// says is what the booker is told; the rest of all is not.
		says string
	}{
		{wayPlace, "", 0, "Room 4"},
		{wayCall, "(202) 555-0142", 0, "will call you"},
		{wayCallMe, "", 0, "+44 207 946 0000"},
		{wayTalk, "", 1, "/meet/"},
		{wayLink, "", 0, nextRoom},
	} {
		t.Run(tt.how, func(t *testing.T) {
			e := newEnv(t)
			m := &fakeMeetings{}
			e.s.SetMeetings(m)
			ada := e.user("ada", "Africa/Lagos")
			p := e.everyWay(ada)
			only := func(where, text string) {
				t.Helper()
				text = strings.ReplaceAll(text, "\r\n ", "")
				for _, x := range all {
					if strings.Contains(text, x) != (x == tt.says) {
						t.Fatalf("%s: %q there: %v\n%s", where, x, x != tt.says, text)
					}
				}
			}
			in := BookInput{Start: lagos(t, "2026-11-30 09:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Zone: "Asia/Kolkata",
				Answers: []string{"The plan"}, How: tt.how, Phone: tt.phone, Country: "US"}
			b, token, err := e.s.Book(e.ctx, p.Slug, in)
			if err != nil {
				t.Fatal(err)
			}
			if len(m.made) != tt.made {
				t.Fatalf("%d meetings made", len(m.made))
			}
			check := func(b Booking) {
				t.Helper()
				event := strings.ReplaceAll(e.eventData(ada, b), "\r\n ", "")
				if tt.how == wayCall {
					// The owner's own copy has the number instead.
					if !strings.Contains(event, theirs) || !strings.Contains(event, "LOCATION:Phone call") {
						t.Fatalf("event:\n%s", event)
					}
				} else {
					only("event", event)
				}
				e.jobs.run(t, kindMail)
				mail := e.mail.take()[0]
				only("mail", mail.Text)
				only("invitation", string(mail.Calendar))
				if strings.Contains(mail.Text+string(mail.Calendar), theirs) {
					t.Fatal("the booker's number went out in the invitation")
				}
				only("file", bookingForm(e, "/p/booking/"+token+"/event.ics", nil).Body.String())
				page := bookingForm(e, "/p/booking/"+token, nil).Body.String()
				_, card, _ := strings.Cut(html.UnescapeString(page), "<main")
				only("booking's page", card)
				if (tt.how == wayCall) != strings.Contains(card, theirs) || (tt.how == wayCallMe) != strings.Contains(card, `href="tel:+442079460000"`) {
					t.Fatalf("numbers on the booking's page:\n%s", card)
				}
				list, err := e.s.Bookings(e.ctx, ada)
				got := one(t, "bookings", list, err)
				if (got.JoinURL != "") != (tt.how == wayTalk || tt.how == wayLink) || (got.Location == "Room 4") != (tt.how == wayPlace) {
					t.Fatalf("owner's list: %+v", got)
				}
			}
			check(b)
			// The page changes: what was booked stays as it was.
			next := PageInput{Title: p.Title, Slug: p.Slug, Active: true, CalendarID: p.CalendarID, Rules: p.Rules.with(Way{Kind: wayPlace, Location: "Elsewhere"})}
			if _, err := e.s.UpdatePage(e.ctx, ada, p.ID, next); err != nil {
				t.Fatal(err)
			}
			moved, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 11:00"))
			if err != nil {
				t.Fatal(err)
			}
			check(moved)
			if len(m.made) != tt.made {
				t.Fatal("moving made another meeting")
			}
			e.now = lagos(t, "2026-11-30 10:01")
			if e.jobs.run(t, kindReminder) == 0 {
				t.Fatal("no reminder")
			}
			e.jobs.run(t, kindMail)
			only("reminder", e.mail.take()[0].Text)
		})
	}
}

func TestChoosingAWay(t *testing.T) {
	e := newEnv(t)
	m := &fakeMeetings{}
	e.s.SetMeetings(m)
	ada := e.user("ada", "Africa/Lagos")
	p := e.everyWay(ada)
	in := BookInput{Start: lagos(t, "2026-11-30 09:00"), Minutes: 30, Name: "Sam", Email: "sam@hearth.test", Answers: []string{"x"}}
	for _, how := range []string{"", "zoom", "pigeon"} {
		in.How = how
		if _, _, err := e.s.Book(e.ctx, p.Slug, in); !errors.Is(err, errNoWay) {
			t.Fatalf("booked by %q: %v", how, err)
		}
	}
	in.How = wayCall
	if _, _, err := e.s.Book(e.ctx, p.Slug, in); err == nil {
		t.Fatal("no number to call")
	}
	// The page names the ways, and nothing of the link or the number.
	slot := "/p/book/" + p.Slug + "/" + strconv.FormatInt(in.Start.Unix(), 10)
	for _, path := range []string{"/p/book/" + p.Slug, slot} {
		text := bookingForm(e, path, nil).Body.String()
		if !strings.Contains(text, "In person, phone call") || strings.Contains(text, nextRoom) || strings.Contains(text, "7946") || strings.Contains(text, "207 946") {
			t.Fatalf("%s:\n%s", path, text)
		}
	}
	text := bookingForm(e, slot, nil).Body.String()
	for _, w := range []string{wayPlace, wayCall, wayCallMe, wayTalk, wayLink} {
		if strings.Count(text, `name="how" value="`+w+`"`) != 1 {
			t.Fatalf("%s not offered once", w)
		}
	}
	// A service that is off is left out while the others work.
	e.s.SetMeetings(talk.New(talk.Deps{Pool: e.s.pool, Origin: "https://hearth.test"}))
	text = bookingForm(e, slot, nil).Body.String()
	if strings.Contains(text, `value="talk"`) || !strings.Contains(text, `value="place"`) {
		t.Fatal("a way that cannot be booked is offered")
	}
	fields := renderedRevision(t, e, slot, "pageRevision")
	fields.Set("name", "Sam")
	fields.Set("email", "sam@hearth.test")
	fields.Set("q0", "x")
	fields.Set("how", wayTalk)
	if w := bookingForm(e, slot, fields); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), errNoWay.Message) || !strings.Contains(w.Body.String(), `value="sam@hearth.test"`) {
		t.Fatalf("booked by a way that is off: %d", w.Code)
	}
	if bs, _ := e.s.Bookings(e.ctx, ada); len(bs) != 0 {
		t.Fatal("refusals left a booking")
	}
}

// First and last name asked apart are one name; the last may be missing.
func TestSplitName(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, func(in *PageInput) { in.Rules.SplitName = true })
	for i, tt := range [][3]string{{"Sam", " Okafor ", "Sam Okafor"}, {"Sukarno", "", "Sukarno"}} {
		slot := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 09:00").Add(time.Duration(i)*30*time.Minute).Unix(), 10)
		fields := renderedRevision(t, e, slot, "pageRevision")
		for k, v := range map[string]string{"first": tt[0], "last": tt[1], "email": "sam@hearth.test", "q0": "x"} {
			fields.Set(k, v)
		}
		if w := bookingForm(e, slot, fields); w.Code != http.StatusSeeOther {
			t.Fatalf("%v: %d", tt, w.Code)
		}
		bs, _ := e.s.Bookings(e.ctx, ada)
		if bs[i].Name != tt[2] {
			t.Fatalf("%q", bs[i].Name)
		}
	}
}

// "Visitors wait until I let them in" is kept only where Hearth holds the
// visitors itself, for each way on its own, and bookers are told.
func TestVisitorsWait(t *testing.T) {
	id := strings.Repeat("A", 43)
	// A server's own id is pinned as the page is saved, not here.
	conference := func(p string) Way {
		if p == "zoom" {
			return Way{Kind: wayConference, Provider: p, ConnectionID: id}
		}
		return Way{Kind: wayConference, Provider: p}
	}
	talk := Way{Kind: wayTalk}
	for name, c := range map[string]struct {
		ways []Way
		want bool
	}{
		"talk": {[]Way{talk}, true}, "plugNmeet": {[]Way{{Kind: wayPlugNmeet}}, true}, "Jitsi": {[]Way{conference("jitsi")}, true},
		"BigBlueButton": {[]Way{conference("bigbluebutton")}, false}, "Zoom": {[]Way{conference("zoom")}, false},
		"a place": {[]Way{{Kind: wayPlace, Location: "Room 4"}}, false}, "Zoom first": {[]Way{conference("zoom"), talk}, true},
	} {
		r := rules("UTC", weekdays(Span{"09:00", "17:00"}))
		r.Location, r.Link, r.Meet, r.VisitorsWait = "", "", c.ways, true
		if err := r.Check(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if r.VisitorsWait != c.want {
			t.Errorf("%s: kept %v", name, r.VisitorsWait)
		}
		again := r
		if err := again.Check(); err != nil || !reflect.DeepEqual(again, r) {
			t.Errorf("%s: a second save changed it: %v", name, err)
		}
		for _, w := range r.Ways() {
			told := strings.Contains(w.note("Ada", r.VisitorsWait), "until Ada lets you in")
			if one := r.with(w); one.VisitorsWait != (c.want && w.holds()) || told != one.VisitorsWait {
				t.Errorf("%s, %s: waits %v, told %v", name, w.key(), one.VisitorsWait, told)
			}
		}
	}
	// A page from before the setting: nobody waits.
	var old Rules
	if err := json.Unmarshal([]byte(`{"talkMeeting":true}`), &old); err != nil || old.VisitorsWait {
		t.Fatalf("%v, %v", old.VisitorsWait, err)
	}
}
