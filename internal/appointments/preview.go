package appointments

// The owner's look at a booking page while editing it: the public page
// itself, drawn from what is in the editor and not yet saved, with the
// owner's real free times. Shown in a frame of the editor. Nothing in it
// can be pressed, no script runs, and nothing is stored.

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"slices"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
)

// previewCSP is the policy of a preview: the page's own style, no script,
// no form, framed by Hearth alone, whose editor may read how far it is
// scrolled (allow-same-origin; without allow-scripts nothing in it runs).
func previewCSP(css template.CSS) string {
	return "default-src 'none'; style-src " + hashOf(string(css)) + "; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-same-origin"
}

// PreviewInput is a page as its editor has it, without what a visitor
// never sees before booking (links, numbers, accounts).
type PreviewInput struct {
	Title string `json:"title"`
	Rules Rules  `json:"rules"`
}

// Preview draws a step of the public page (time, details, done) for its
// owner, and the policy to send it with. language is their browser's
// Accept-Language.
func (s *Service) Preview(ctx context.Context, u pim.User, draft, step, language string) (page, policy string, err error) {
	var in PreviewInput
	if err := json.Unmarshal([]byte(draft), &in); err != nil {
		return "", "", fault.Invalid("draft", "The page could not be read")
	}
	ways, waits := in.Rules.Meet, in.Rules.VisitorsWait
	in.Rules = in.Rules.with(Way{})
	if err := in.Rules.Check(); err != nil {
		return "", "", err
	}
	if len(ways) > 12 {
		ways = ways[:12]
	}
	for i := range ways {
		// Named, not checked: the editor says what is missing.
		if ways[i].Kind == wayLink {
			ways[i].Link = "https://example.org/"
		}
		if ways[i].Kind == wayCallMe {
			ways[i].Phone = "+44 20 7946 0000"
		}
	}
	in.Rules.Meet, in.Rules.VisitorsWait = ways, waits && slices.ContainsFunc(ways, Way.holds)
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Booking page"
	}
	calendar := int64(0)
	x := visit{open: true, minutes: in.Rules.Durations[0], v: visitor{loc: zoneOf(in.Rules.Zone), fixed: true},
		o: offer{owner: u, rules: in.Rules, page: store.ApptPage{OwnerID: u.ID, Slug: "preview", Title: title, Active: true, CalendarID: &calendar}}}
	if u.Zone != nil {
		x.v.loc = u.Zone
	}
	x.v.read(language)
	// The first day with free times, for the steps after it.
	first, err := s.calendarStep(ctx, x, picked{})
	if err != nil {
		return "", "", err
	}
	start := s.now().Truncate(time.Hour).Add(24 * time.Hour)
	for _, w := range first.Weeks {
		for _, c := range w {
			if c.URL != "" && first.Day == "" {
				day, _ := time.ParseInLocation(time.DateOnly, c.Date, x.v.loc)
				if first, err = s.calendarStep(ctx, x, picked{day: day}); err != nil {
					return "", "", err
				}
				if len(first.Times) > 0 {
					start = time.Unix(first.Times[0].Unix, 0)
				}
			}
		}
	}
	name, d := "book", first
	switch step {
	case "details":
		name, d = "form", x.formStep(start)
	case "done":
		o := x.o
		if len(ways) > 0 {
			o = o.narrowed(ways[0])
		}
		b := store.ApptBooking{OwnerID: u.ID, Title: title, StartsAt: start, EndsAt: start.Add(time.Duration(x.minutes) * time.Minute), Name: "Sam Okafor",
			Email: "sam@example.org", Zone: x.v.loc.String(), Status: "booked", BookedLocation: &o.rules.Location, BookedLink: &o.rules.Link}
		var answers []Answer
		if o.rules.Callback {
			answers = append(answers, Answer{Callback: true, Answer: "+44 20 7946 0000"})
		}
		if o.rules.callMe != "" {
			answers = append(answers, Answer{CallMe: true, Answer: o.rules.callMe})
		}
		b.Answers, _ = json.Marshal(answers)
		name, d = "booking", s.bookingView(ctx, o, b, x.v)
		if d.Link == "" && o.rules.hasMeeting() {
			d.Link = s.origin + pim.MeetPagePrefix
			_, d.LinkHost, _ = strings.Cut(s.origin, "://")
		}
		d.Done, d.MailedTo, d.Move = "Booked", b.Email, "#"
	}
	d.Preview = true
	d.dress(x.v, s.look.Of(ctx))
	d.JS = template.JS("")
	var out bytes.Buffer
	if err := publicTmpl.ExecuteTemplate(&out, name, d); err != nil {
		return "", "", err
	}
	return out.String(), previewCSP(d.CSS), nil
}
