package mailapp

// The mail screen's "Add to calendar" suggestions (web/src/screens/mail/
// core/eventHints.ts) are read from the message in the browser; this file
// answers the two things only the server knows or already does: whether
// the person has the event (or the deadline's task) already, and the video
// meeting link in the message, found as invitations find it (pim.VideoLinkIn).

import (
	"context"
	"strings"
	"time"
	"unicode"

	"hearth/internal/fault"
	"hearth/internal/pim"
)

// HintCheck is one suggestion as the browser read it.
type HintCheck struct {
	// UID: an identifier from the message's markup (a reservation number),
	// the event's UID when it was added from this suggestion.
	UID   string `json:"uid,omitempty" maxLength:"255"`
	Title string `json:"title" maxLength:"500"`
	// Start: the wall time "YYYY-MM-DDTHH:MM" in TimeZone, or a date for
	// an all-day event.
	Start    string `json:"start" maxLength:"16"`
	TimeZone string `json:"timeZone" maxLength:"64"`
	AllDay   bool   `json:"allDay,omitempty"`
	// Kind: "deadline" suggestions become tasks or reminders, so tasks
	// are searched as well as events.
	Kind string `json:"kind,omitempty" enum:"event,deadline"`
}

// HintPlace is where a suggestion already is: an event in a calendar
// (with its day, to open the calendar at), or a task in a list.
type HintPlace struct {
	Kind       string `json:"kind" enum:"event,task"`
	CalendarID int64  `json:"calendarId"`
	URI        string `json:"uri"`
	Day        string `json:"day"`
	Title      string `json:"title"`
}

// HintsChecked answers HintCheck: Found[i] for the i-th suggestion (nil
// when it is not saved yet), and the message's meeting link.
type HintsChecked struct {
	Found   []*HintPlace `json:"found"`
	Meeting string       `json:"meeting,omitempty"`
}

// hintWindow is how far apart two starts may be and still be the same
// event: an event saved by hand is often rounded to the quarter hour.
const hintWindow = 10 * time.Minute

var errHintZone = fault.Invalid("bad_zone", "Unknown time zone")

// CheckHints looks each suggestion up in the person's calendars and task
// lists, and the meeting link up in text (the message's text and HTML).
func (s *Service) CheckHints(ctx context.Context, u User, hints []HintCheck, text string) (HintsChecked, error) {
	out := HintsChecked{Found: make([]*HintPlace, len(hints)), Meeting: MeetingLinkIn(text)}
	if len(hints) == 0 {
		return out, nil
	}
	cals, err := s.pim.Collections(ctx, u.pim(), pim.KindCalendar)
	if err != nil {
		return out, err
	}
	var tasks []pim.Task
	for i, h := range hints {
		loc, err := time.LoadLocation(h.TimeZone)
		if err != nil || h.TimeZone == "" {
			return out, errHintZone
		}
		start, err := parseHintStart(h.Start, h.AllDay, loc)
		if err != nil {
			return out, err
		}
		if p := s.byUID(ctx, u, h.UID, loc); p != nil {
			out.Found[i] = p
			continue
		}
		out.Found[i] = s.eventNear(ctx, u, cals, h, start, loc)
		if out.Found[i] == nil && h.Kind == "deadline" {
			if tasks == nil {
				if tasks, err = s.allTasks(ctx, u); err != nil {
					return out, err
				}
			}
			out.Found[i] = taskNear(tasks, h.Title, start, loc)
		}
	}
	return out, nil
}

func parseHintStart(v string, allDay bool, loc *time.Location) (time.Time, error) {
	layout := "2006-01-02T15:04"
	if allDay {
		layout, v = "2006-01-02", v[:min(len(v), 10)]
	}
	t, err := time.ParseInLocation(layout, v, loc)
	if err != nil {
		return time.Time{}, fault.Invalid("bad_start", "Unreadable start")
	}
	return t, nil
}

// byUID finds an event saved from this suggestion before (it carries the
// markup's identifier as its UID).
func (s *Service) byUID(ctx context.Context, u User, uid string, loc *time.Location) *HintPlace {
	if uid == "" {
		return nil
	}
	obj, coll, cal := s.existing(ctx, u, uid)
	if obj == nil {
		return nil
	}
	sum := summarize(cal, nil)
	return &HintPlace{Kind: "event", CalendarID: coll.ID, URI: obj.URI, Day: dayIn(sum.Start, loc), Title: sum.Title}
}

// dayIn is the day of a Summary's start (an instant, or a date) in loc.
func dayIn(v string, loc *time.Location) string {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.In(loc).Format("2006-01-02")
	}
	return v[:min(len(v), 10)]
}

// eventNear is an event starting within hintWindow of start (on the same
// day, for all-day ones) with a similar title.
func (s *Service) eventNear(ctx context.Context, u User, cals []pim.Collection, h HintCheck, start time.Time, loc *time.Location) *HintPlace {
	from, to := start.Add(-hintWindow), start.Add(hintWindow+time.Minute)
	if h.AllDay {
		from, to = start, start.AddDate(0, 0, 1)
	}
	views, err := s.pim.Views(ctx, u.pim(), cals, from, to)
	if err != nil {
		return nil
	}
	day := start.Format("2006-01-02")
	for _, v := range views {
		same := v.AllDay && v.Day == day
		if !h.AllDay {
			d := v.Start.Sub(start)
			same = !v.AllDay && d >= -hintWindow && d <= hintWindow
		}
		if same && similarTitle(v.Title, h.Title) {
			return &HintPlace{Kind: "event", CalendarID: v.CalendarID, URI: v.URI, Day: v.Start.In(loc).Format("2006-01-02"), Title: v.Title}
		}
	}
	return nil
}

func (s *Service) allTasks(ctx context.Context, u User) ([]pim.Task, error) {
	lists, err := s.pim.TaskLists(ctx, u.pim())
	if err != nil {
		return nil, err
	}
	t, err := s.pim.Tasks(ctx, u.pim(), lists)
	if t == nil {
		t = []pim.Task{}
	}
	return t, err
}

// taskNear is a task due within hintWindow of start with a similar title.
func taskNear(tasks []pim.Task, title string, start time.Time, loc *time.Location) *HintPlace {
	for _, t := range tasks {
		due, err := time.Parse(time.RFC3339, t.Due)
		if err != nil {
			if due, err = time.ParseInLocation("2006-01-02", t.Due, loc); err != nil || due.Format("2006-01-02") != start.Format("2006-01-02") {
				continue
			}
		} else if d := due.Sub(start); d < -hintWindow || d > hintWindow {
			continue
		}
		if similarTitle(t.Summary, title) {
			return &HintPlace{Kind: "task", CalendarID: t.List, URI: t.URI, Day: start.Format("2006-01-02"), Title: t.Summary}
		}
	}
	return nil
}

// stopWords carry no meaning in a title: "Re:", articles, "with".
var stopWords = map[string]bool{"re": true, "fw": true, "fwd": true, "the": true, "a": true, "an": true, "and": true, "of": true, "to": true,
	"for": true, "with": true, "at": true, "on": true, "in": true, "your": true, "our": true, "my": true, "is": true, "be": true}

func titleWords(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) > 1 && !stopWords[w] {
			out[w] = true
		}
	}
	return out
}

// similarTitle: at least half of the shorter title's words are in the
// other ("Dinner next month?" and "Dinner with Test"), so a title the
// person shortened or reworded still counts, but two different things
// at the same time do not.
func similarTitle(a, b string) bool {
	wa, wb := titleWords(a), titleWords(b)
	if len(wa) > len(wb) {
		wa, wb = wb, wa
	}
	if len(wa) == 0 {
		return false
	}
	shared := 0
	for w := range wa {
		if wb[w] {
			shared++
		}
	}
	return shared*2 >= len(wa)
}
