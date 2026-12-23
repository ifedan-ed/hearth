package appointments

// A booking page's rules: what can be booked, when, and with which
// limits. They are stored whole as one JSON document (appt_pages.rules)
// and checked whole by Check before they are stored, so the slot maths
// (avail.go) can trust them.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/fault"
	"hearth/internal/pim"
)

// Rules are a booking page's settings beside its title, address and
// calendar. Every field is explicit: the web form fills in the usual
// values for a new page, the server guesses none.
type Rules struct {
	Description string `json:"description" maxLength:"5000"`
	// Durations a booker may choose, in minutes; the first is preselected.
	Durations []int `json:"durations" minItems:"1" maxItems:"8"`
	// Meet is every way the owner offers to meet, in their order, when
	// there are several (or one the fields below cannot say); the booker
	// picks one. Empty: the one way the fields below say, as on every
	// page made before it (ways.go).
	Meet []Way `json:"meet,omitempty" maxItems:"12"`
	// Location is a place in words; Link a video meeting address the
	// owner typed (an external service: Hearth starts no calls). Either,
	// both or neither. With Meet, this field to Callback repeat its first
	// way.
	Location string `json:"location" maxLength:"2000"`
	Link     string `json:"link" maxLength:"2000"`
	// TalkMeeting: each booking gets a Talk meeting of its own, its link
	// in the event and the booker's mail (book.go). Absent in pages made
	// before it: off.
	TalkMeeting bool `json:"talkMeeting,omitempty"`
	PlugNmeet   bool `json:"plugNmeet,omitempty"`
	// PlugNmeetRecording: each booking's plugNmeet or BigBlueButton meeting
	// (it began with the first) allows recording (off unless the owner turns it on).
	PlugNmeetRecording bool `json:"plugNmeetRecording,omitempty"`
	// ConferenceProvider uses a specific delegated account or the
	// configured BigBlueButton or Jitsi Meet server. Only the owner sees the binding.
	ConferenceProvider     string `json:"conferenceProvider,omitempty" enum:"google_meet,zoom,teams,webex,bigbluebutton,jitsi"`
	ConferenceConnectionID string `json:"conferenceConnectionId,omitempty" maxLength:"64"`
	// VisitorsWait: whoever books waits at the meeting's link until the
	// owner lets them in; off, they come straight in. Only for the meetings
	// whose visitors Hearth holds itself (Way.holds). Absent in pages made
	// before it: off.
	VisitorsWait bool `json:"visitorsWait,omitempty"`
	// Callback: the owner calls the number supplied by the booker.
	Callback bool `json:"callback,omitempty"`
	// SplitName asks for a first and a last name in two fields. One name
	// is stored either way.
	SplitName bool `json:"splitName,omitempty"`
	// Questions asked when booking, after name and email.
	Questions []Question `json:"questions" maxItems:"10"`
	// BusyCalendars are the calendars whose events make the owner busy.
	BusyCalendars []int64 `json:"busyCalendars" maxItems:"50"`
	// Zone is the IANA zone the weekly hours and overrides are in.
	Zone string `json:"zone" maxLength:"64"`
	// Weekly hours, Sunday first (time.Weekday's order).
	Weekly [7][]Span `json:"weekly"`
	// Overrides replace one date's weekly hours; no hours: not available.
	Overrides []Override `json:"overrides" maxItems:"400"`
	// BufferBefore and BufferAfter keep minutes free around a booking.
	BufferBefore int `json:"bufferBefore" minimum:"0" maximum:"240"`
	BufferAfter  int `json:"bufferAfter" minimum:"0" maximum:"240"`
	// MinNotice: the soonest a booking may start, in minutes from now.
	MinNotice int `json:"minNotice" minimum:"0" maximum:"86400"`
	// MaxPerDay bounds this page's bookings on one day (0: no bound).
	MaxPerDay int `json:"maxPerDay" minimum:"0" maximum:"100"`
	// Horizon: how many days ahead (today counts as the first).
	Horizon int `json:"horizon" minimum:"1" maximum:"365"`
	// Step: start times are this many minutes apart within the hours.
	Step int `json:"step" minimum:"5" maximum:"240"`
	// Reminder: the booker's mail this many minutes before (0: none); the
	// owner's calendar copy rings at the same time.
	Reminder int `json:"reminder" minimum:"0" maximum:"10080"`
	// OwnerMailOff: the owner is not mailed when someone books, moves or
	// cancels, only notified. Absent in pages made before it: mailed.
	OwnerMailOff bool `json:"ownerMailOff,omitempty"`
	// callMe is the number the booker calls, on rules narrowed to that
	// way (with) or read back from a booking (forBooking); never stored.
	callMe string
}

// Question is one thing asked of a booker.
type Question struct {
	Label    string `json:"label" maxLength:"200"`
	Required bool   `json:"required"`
}

// Span is a stretch of a day in wall-clock time, "09:00" to "17:30";
// To may be "24:00" (the end of the day).
type Span struct {
	From string `json:"from" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$"`
	To   string `json:"to" pattern:"^(([01][0-9]|2[0-3]):[0-5][0-9]|24:00)$"`
}

// Override is one date's own hours.
type Override struct {
	Date  string `json:"date" pattern:"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"`
	Hours []Span `json:"hours" maxItems:"10"`
}

// minutes reads "HH:MM" as minutes after midnight ("24:00" is 1440).
func minutes(hhmm string) (int, bool) {
	h, m, ok := strings.Cut(hhmm, ":")
	if !ok || len(h) != 2 || len(m) != 2 {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || mm < 0 || mm > 59 || hh > 24 || (hh == 24 && mm != 0) {
		return 0, false
	}
	return hh*60 + mm, true
}

func invalid(field, msg string) error { return fault.Invalid("rules_"+field, msg) }

// Check refuses rules the slot maths cannot use, naming the field.
func (r *Rules) Check() error {
	if err := r.checkMeet(); err != nil {
		return err
	}
	if pim.LoadZone(r.Zone) == nil {
		return invalid("zone", "Unknown time zone")
	}
	if len(r.Durations) == 0 || len(r.Durations) > 8 {
		return invalid("durations", "Give one to eight durations")
	}
	seen := map[int]bool{}
	for _, d := range r.Durations {
		if d < 5 || d > 720 || seen[d] {
			return invalid("durations", "Durations are 5 to 720 minutes, each once")
		}
		seen[d] = true
	}
	for _, q := range r.Questions {
		if strings.TrimSpace(q.Label) == "" {
			return invalid("questions", "A question needs its words")
		}
	}
	for d := range r.Weekly {
		if err := checkSpans(r.Weekly[d]); err != nil {
			return err
		}
	}
	dates := map[string]bool{}
	for _, o := range r.Overrides {
		if _, err := time.Parse(time.DateOnly, o.Date); err != nil || dates[o.Date] {
			return invalid("overrides", "Each date once, as 2026-12-24")
		}
		dates[o.Date] = true
		if err := checkSpans(o.Hours); err != nil {
			return err
		}
	}
	if r.Step < 5 || r.Step > 240 {
		return invalid("step", "Start times 5 to 240 minutes apart")
	}
	if r.Horizon < 1 || r.Horizon > 365 {
		return invalid("horizon", "1 to 365 days ahead")
	}
	if r.BufferBefore < 0 || r.BufferAfter < 0 || r.BufferBefore > 240 || r.BufferAfter > 240 ||
		r.MinNotice < 0 || r.MinNotice > 86400 || r.MaxPerDay < 0 || r.MaxPerDay > 100 || r.Reminder < 0 || r.Reminder > 10080 {
		return invalid("limits", "A buffer, notice, limit or reminder is out of range")
	}
	if r.Questions == nil {
		r.Questions = []Question{}
	}
	if r.BusyCalendars == nil {
		r.BusyCalendars = []int64{}
	}
	if r.Overrides == nil {
		r.Overrides = []Override{}
	}
	for d := range r.Weekly {
		if r.Weekly[d] == nil {
			r.Weekly[d] = []Span{}
		}
	}
	return nil
}

// checkSpans refuses hours that end before they start or overlap.
func checkSpans(spans []Span) error {
	type mm struct{ from, to int }
	var got []mm
	for _, s := range spans {
		f, ok1 := minutes(s.From)
		t, ok2 := minutes(s.To)
		if !ok1 || !ok2 || f >= t || f >= 1440 {
			return invalid("hours", fmt.Sprintf("%s to %s is not a stretch of one day", s.From, s.To))
		}
		got = append(got, mm{f, t})
	}
	slices.SortFunc(got, func(a, b mm) int { return a.from - b.from })
	for i := 1; i < len(got); i++ {
		if got[i].from < got[i-1].to {
			return invalid("hours", "Hours on one day overlap")
		}
	}
	return nil
}

// hoursOn is the hours that apply on a date: its override, else the
// weekday's.
func (r *Rules) hoursOn(date time.Time) []Span {
	key := date.Format(time.DateOnly)
	for _, o := range r.Overrides {
		if o.Date == key {
			return o.Hours
		}
	}
	return r.Weekly[date.Weekday()]
}

// offers says whether a booker may pick this many minutes.
func (r *Rules) offers(minutes int) bool { return slices.Contains(r.Durations, minutes) }
