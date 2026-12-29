package appointments

// The ways to meet a booking page offers, and the one a booking is made
// for.
//
// A page offers one way or several (Rules.Meet); with several the booker
// picks. Pages made before Rules.Meet say their one way in separate
// fields (Location, Link, TalkMeeting, PlugNmeet, ConferenceProvider,
// Callback), and everything past the choice (the meeting, the event, the
// mails, moving) still reads those: Rules.with narrows the rules to one
// way by writing it there. So a page with one way, old or new, and a page
// with several go through the same code, and nothing is made for a way
// that was not picked.
//
// A page with one way the old fields can say is stored in them alone, as
// before. With several, the old fields repeat the first (repeatFirst): a
// server from before Rules.Meet that reads the page still shows a page
// that works.

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"hearth/internal/quota"
)

// The kinds of Way.
const (
	wayPlace      = "place"      // in person, at Location
	wayCall       = "call"       // the owner calls the number the booker gives
	wayCallMe     = "callMe"     // the booker calls Phone
	wayTalk       = "talk"       // a Talk meeting made for the booking
	wayPlugNmeet  = "plugnmeet"  // a plugNmeet meeting made for it
	wayConference = "conference" // a meeting of a connected service made for it
	wayLink       = "link"       // the owner's own address, Link
)

// Way is one way to meet that a page offers.
type Way struct {
	Kind string `json:"kind" enum:"place,call,callMe,talk,plugnmeet,conference,link"`
	// Location is the place; a video meeting may name one beside it.
	Location string `json:"location,omitempty" maxLength:"2000"`
	// Phone is the number the booker calls (callMe), in international
	// form. Shown to them once they have booked.
	Phone string `json:"phone,omitempty" maxLength:"40"`
	// Recording: a plugNmeet or BigBlueButton meeting may be recorded, which
	// the booker is told before booking and after (Rules.PlugNmeetRecording).
	Recording bool `json:"recording,omitempty"`
	// Link is the owner's own meeting address (link), shown once booked.
	Link string `json:"link,omitempty" maxLength:"2000"`
	// Provider and ConnectionID name the connected service (conference),
	// as Rules.ConferenceProvider and ConferenceConnectionID do.
	Provider     string `json:"provider,omitempty" maxLength:"32"`
	ConnectionID string `json:"connectionId,omitempty" maxLength:"64"`
}

// key names a way in the public form: its kind, a connected service by
// its own name. Each is on a page once, and none says anything private.
func (w Way) key() string {
	if w.Kind == wayConference {
		return w.Provider
	}
	return w.Kind
}

// holds: Hearth itself keeps this meeting's visitors waiting or lets them
// in (internal/talk lobby.go): its own calls, and the servers that let in
// whoever Hearth sends. Google Meet, Zoom, Teams and Webex have a waiting
// room of their own that decides, as the owner set it there.
func (w Way) holds() bool {
	return w.Kind == wayTalk || w.Kind == wayPlugNmeet || w.Kind == wayConference && (w.Provider == jitsiMeet || w.Provider == bigBlueButton)
}

// Ways are the ways the page offers, in the owner's order; none for a
// page that says nothing about where to meet.
func (r Rules) Ways() []Way {
	if len(r.Meet) > 0 {
		return r.Meet
	}
	w := Way{Location: r.Location}
	switch {
	case r.callMe != "":
		w = Way{Kind: wayCallMe, Phone: r.callMe}
	case r.Callback:
		w = Way{Kind: wayCall}
	case r.TalkMeeting:
		w.Kind = wayTalk
	case r.PlugNmeet:
		w.Kind, w.Recording = wayPlugNmeet, r.PlugNmeetRecording
	case r.ConferenceProvider != "":
		w.Kind, w.Provider, w.ConnectionID, w.Recording = wayConference, r.ConferenceProvider, r.ConferenceConnectionID, r.PlugNmeetRecording
	case r.Link != "":
		w.Kind, w.Link = wayLink, r.Link
	case r.Location != "":
		w.Kind = wayPlace
	default:
		return nil
	}
	return []Way{w}
}

// with is the rules narrowed to one way: the fields every step after the
// choice reads.
func (r Rules) with(w Way) Rules {
	r.Meet = nil
	r.Location, r.Link, r.callMe = w.Location, "", ""
	r.TalkMeeting, r.PlugNmeet, r.PlugNmeetRecording, r.Callback = false, false, false, false
	r.ConferenceProvider, r.ConferenceConnectionID = "", ""
	r.VisitorsWait = r.VisitorsWait && w.holds()
	switch w.Kind {
	case wayCall:
		r.Callback, r.Location = true, ""
	case wayCallMe:
		r.callMe, r.Location = w.Phone, ""
	case wayTalk:
		r.TalkMeeting = true
	case wayPlugNmeet:
		r.PlugNmeet, r.PlugNmeetRecording = true, w.Recording
	case wayConference:
		r.ConferenceProvider, r.ConferenceConnectionID, r.PlugNmeetRecording = w.Provider, w.ConnectionID, w.Recording
	case wayLink:
		r.Link = w.Link
	}
	return r
}

// legacyWay is the one way the fields from before Rules.Meet say.
type legacyWay struct {
	location, link               string
	talk, plug, record, callback bool
	provider, connection         string
}

func (r Rules) legacy() legacyWay {
	return legacyWay{r.Location, r.Link, r.TalkMeeting, r.PlugNmeet, r.PlugNmeetRecording, r.Callback, r.ConferenceProvider, r.ConferenceConnectionID}
}

// repeatFirst writes the first way into the older fields. They cannot
// say "call this number": the place says that it is a call, without the
// number, which is for those who have booked.
func (r *Rules) repeatFirst() {
	first := r.with(r.Meet[0])
	if first.callMe != "" {
		first.Location = "Phone call"
	}
	first.Meet, first.callMe, first.VisitorsWait = r.Meet, "", r.VisitorsWait
	*r = first
}

// checkMeet refuses ways to meet that cannot be used, and settles which
// fields say them.
func (r *Rules) checkMeet() error {
	if err := r.settleMeet(); err != nil {
		return err
	}
	// Nothing hidden is stored: waiting only where Hearth holds visitors.
	r.VisitorsWait = r.VisitorsWait && slices.ContainsFunc(r.Ways(), Way.holds)
	return nil
}

func (r *Rules) settleMeet() error {
	if len(r.Meet) > 0 {
		// A program that does not know Meet sends it back untouched with
		// its own change in the older fields: the change counts. Ones that
		// know it leave those fields as read, or empty.
		told, first := r.legacy(), *r
		first.repeatFirst()
		if told != (legacyWay{}) && told != first.legacy() {
			r.Meet = nil
		}
	}
	if len(r.Meet) == 0 {
		r.Meet = nil
		return r.checkWay()
	}
	if len(r.Meet) > 12 {
		return invalid("meet", "Too many ways to meet")
	}
	seen := map[string]bool{}
	for i := range r.Meet {
		w := &r.Meet[i]
		w.Location, w.Link, w.Phone = strings.TrimSpace(w.Location), strings.TrimSpace(w.Link), strings.TrimSpace(w.Phone)
		// Only what the kind uses is kept, so nothing hidden is stored.
		clean := Way{Kind: w.Kind, Location: w.Location}
		switch w.Kind {
		case wayPlace, wayTalk:
		case wayPlugNmeet:
			clean.Recording = w.Recording
		case wayCall:
			clean.Location = ""
		case wayCallMe:
			phone, err := parsePhone(w.Phone, "")
			if err != nil {
				return invalid("meet", "Give the number people call with its country code, as in +44 20 7946 0000")
			}
			clean.Location, clean.Phone = "", phone
		case wayLink:
			if w.Link == "" {
				return invalid("link", "Enter a complete https:// or http:// meeting link")
			}
			clean.Link = w.Link
		case wayConference:
			if w.Provider == "" {
				return invalid("conferenceProvider", "Choose a supported meeting service")
			}
			clean.Provider, clean.ConnectionID = w.Provider, w.ConnectionID
			clean.Recording = w.Recording && w.Provider == bigBlueButton
		default:
			return invalid("meet", "Unknown way to meet")
		}
		*w = clean
		if seen[w.key()] {
			return invalid("meet", "Offer each way to meet once")
		}
		seen[w.key()] = true
		if one := r.with(*w); one.checkWay() != nil {
			return one.checkWay()
		}
	}
	if len(r.Meet) == 1 && r.Meet[0].Kind != wayCallMe {
		*r = r.with(r.Meet[0])
		return nil
	}
	r.repeatFirst()
	return nil
}

// checkWay checks the one way the older fields say.
func (r Rules) checkWay() error {
	if err := r.checkConference(); err != nil {
		return err
	}
	if r.TalkMeeting && r.PlugNmeet || r.ConferenceProvider != "" && (r.TalkMeeting || r.PlugNmeet) ||
		r.hasMeeting() && r.Link != "" {
		return invalid("link", "Choose one meeting service or a custom video link")
	}
	if r.PlugNmeetRecording && !r.PlugNmeet && r.ConferenceProvider != bigBlueButton {
		return invalid("recording", "Recording needs a plugNmeet or BigBlueButton meeting")
	}
	if r.Callback && (r.hasMeeting() || r.Link != "" || r.Location != "") {
		return invalid("callback", "A phone call cannot also have a meeting link or location")
	}
	if r.Link != "" {
		u, err := url.Parse(r.Link)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil ||
			strings.ContainsAny(r.Link, " \t\n\r") {
			return invalid("link", "Enter a complete https:// or http:// meeting link")
		}
	}
	return nil
}

// narrowed is the offer as one way to meet only.
func (o offer) narrowed(w Way) offer {
	o.rules = o.rules.with(w)
	return o
}

// made: Hearth makes a meeting for each booking this way, so the owner's
// limit on how long meetings last holds (internal/quota meetings.go). A
// place, a phone call and an address of the owner's own have none.
func (w Way) made() bool {
	return w.Kind == wayTalk || w.Kind == wayPlugNmeet || w.Kind == wayConference
}

// fits: a booking of minutes can be made this way, meetings lasting at
// most longest (0: no limit).
func (w Way) fits(minutes int, longest time.Duration) bool {
	return !w.made() || longest == 0 || time.Duration(minutes)*time.Minute <= longest
}

// openWays are the page's ways that can be booked now: one whose service
// is off or no longer connected is left out while others work, and so is
// a meeting where every length of the page is longer than the owner's
// may last (longest). ok is false when nothing the page offers can be
// booked.
func (s *Service) openWays(ctx context.Context, o offer) (ways []Way, longest time.Duration, ok bool) {
	longest, err := quota.LongestMeeting(ctx, s.q, o.owner.ID)
	if err != nil {
		s.log.WarnContext(ctx, "appointments: how long meetings may last not read", "err", err)
	}
	all := o.rules.Ways()
	for _, w := range all {
		fits := slices.ContainsFunc(o.rules.Durations, func(m int) bool { return w.fits(m, longest) })
		if fits && s.meetingAvailable(ctx, o.narrowed(w), nil) {
			ways = append(ways, w)
		}
	}
	return ways, longest, len(ways) > 0 || len(all) == 0
}

// lengths are the page's lengths that at least one of ways can take. A
// page that says nothing about where to meet offers all of them.
func (r Rules) lengths(ways []Way, longest time.Duration) []int {
	if len(ways) == 0 {
		return r.Durations
	}
	return slices.DeleteFunc(slices.Clone(r.Durations), func(m int) bool {
		return !slices.ContainsFunc(ways, func(w Way) bool { return w.fits(m, longest) })
	})
}

// chosen is the offer narrowed to the way a booker picked, by its key.
// Only a page with one way needs no answer.
func (o offer) chosen(key string) (offer, error) {
	ways := o.rules.Ways()
	switch len(ways) {
	case 0:
		return o, nil
	case 1:
		return o.narrowed(ways[0]), nil
	}
	for _, w := range ways {
		if w.key() == key {
			return o.narrowed(w), nil
		}
	}
	return o, errNoWay
}

// serviceNames are the video services as bookers read them.
var serviceNames = map[string]string{wayTalk: "Hearth Talk", wayPlugNmeet: "plugNmeet", "google_meet": "Google Meet", "zoom": "Zoom",
	"teams": "Microsoft Teams", bigBlueButton: "BigBlueButton", "webex": "Webex", "jitsi": "Jitsi Meet"}

// name is a way in a word or two, among the ways a page offers.
func (w Way) name() string {
	switch w.Kind {
	case wayPlace:
		return "In person"
	case wayCall, wayCallMe:
		return "Phone call"
	case wayLink:
		return "Video call"
	}
	if n := serviceNames[w.key()]; n != "" {
		return n
	}
	return "Video call"
}

// choice is a way as the booker picks it: a call they make is not the
// call they get.
func (w Way) choice(owner string) string {
	if w.Kind == wayCallMe {
		return "Call " + owner
	}
	return w.name()
}

// note is what the booker should know about a way before booking: never
// the link or the number, which are for those who have booked. waits: the
// page's VisitorsWait.
func (w Way) note(owner string, waits bool) string {
	switch w.Kind {
	case wayPlace:
		return w.Location
	case wayCall:
		return owner + " calls you"
	case wayCallMe:
		return "The number comes with the confirmation"
	}
	note := "The video link comes with the confirmation"
	if w.Location != "" {
		note = w.Location + ". " + note
	}
	if w.Recording {
		note += ". The meeting may be recorded"
	}
	if waits && w.holds() {
		note += ". You wait at the link until " + owner + " lets you in"
	}
	return note
}

// icon names the drawing beside a way (public.html, "i").
func (w Way) icon() string {
	switch w.Kind {
	case wayPlace:
		return "pin"
	case wayCall, wayCallMe:
		return "phone"
	}
	return "video"
}
