// Package interviews is Meetings' interview days (docs/interviews-plan.md):
// one day on which applicants go from room to room by a timetable, as for a
// residency place or a job. Its organiser says who comes, which rooms there
// are and how long an interview takes; the timetable is worked out
// (timetable.go) and may be changed by hand (edit.go). Everybody else comes
// by a link of their own, with no account, to a page of their own (page.go),
// which is also the only way into the calls.
//
// Each interview has a Talk call of its own, never one call a room: who was
// there before, what they wrote and what they drew cannot reach the next
// applicant, because it is not the same call. The call is made by the first
// to join, and who may join it is asked of the timetable each time.
//
// What an applicant's link answers is built in one place, pageOf, from their
// own places only. Another applicant's name, an address, a conflict of
// interest or a score never goes there (TestInterviewLinksTellNothing).
package interviews

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jobs"
	"hearth/internal/mail"
	"hearth/internal/plaintext"
	"hearth/internal/talk"
)

// PagePrefix is where a person's own page is: /interview/<token>.
const PagePrefix = "/interview/"

// Bounds of a day: larger than any day of interviews, small enough that
// its timetable is worked out at once.
const (
	maxRooms   = 30
	maxPeople  = 100
	maxEvents  = 12
	maxPerRoom = 8
)

// Refusals.
var (
	ErrNotFound   = fault.New(404, "interview_not_found", "That interview day is not there")
	ErrLink       = fault.New(404, "interview_link", "This link is not valid. Ask for a new one")
	ErrClosed     = fault.New(410, "interview_closed", "This interview day is not available")
	ErrNotNow     = fault.Conflict("interview_not_now", "It is not time for this yet")
	ErrBadDay     = fault.Invalid("interview_day", "Choose a day and a time zone")
	ErrBadTimes   = fault.Invalid("interview_times", "Check the times")
	ErrBadName    = fault.Invalid("interview_name", "Type a name of at most 100 characters")
	ErrBadEmail   = fault.Invalid("interview_email", "Check the email address")
	ErrTooMany    = fault.Invalid("interview_too_many", "That is more than one interview day holds")
	ErrBadPlace   = fault.Invalid("interview_place", "That is not a place in the timetable")
	ErrClashes    = fault.Conflict("interview_clashes", "Somebody is in two places at once. Correct the timetable first")
	ErrNoPlaces   = fault.Conflict("interview_no_places", "Work out the timetable first")
	ErrNoSpare    = fault.Conflict("interview_no_spare", "The next interview begins too soon for that")
	ErrNoCalls    = fault.New(503, "interview_no_calls", "Video calls are not set up on this server")
	ErrNothingNew = fault.Conflict("interview_all_sent", "Everybody has their link already")
)

// AuditDeleted is the audit log's action for an interview day deleted, by
// its number and how many applicants it had.
const AuditDeleted = "interviews.deleted"

// Mailer sends one message.
type Mailer interface {
	Enabled() bool
	Send(ctx context.Context, msg mail.Message) error
}

// Jobs is the scheduler.
type Jobs interface {
	Register(k jobs.Kind)
	Enqueue(ctx context.Context, kind, key string, payload any, runAt time.Time) (int64, error)
}

// Limiter counts what is mailed to one address (publink.AddressMails).
type Limiter interface {
	Allow(ctx context.Context, key string) (bool, error)
}

// Calls are Talk's meetings, as far as an interview needs them.
type Calls interface {
	CallsOn() bool
	CreateMeetingIn(ctx context.Context, q *store.Queries, owner int64, title string, start time.Time, end *time.Time) (talk.Meeting, error)
	ScheduleMeeting(ctx context.Context, owner int64, token, title string, start time.Time, end *time.Time, invitees []int64) error
	EndMeetingOf(ctx context.Context, owner int64, token string) error
	NamedGuest(ctx context.Context, token, secret, name string) (talk.Visitor, error)
	MeetingCall(ctx context.Context, token string, v talk.Visitor, video bool) (talk.Joining, error)
	MeetingCallSide(ctx context.Context, token string, v talk.Visitor, call int64) (talk.CallSide, error)
	BreakoutState(ctx context.Context, side talk.CallSide) (talk.Breakouts, error)
	BreakoutJoin(ctx context.Context, side talk.CallSide, room int) (talk.Joining, error)
	MeetingLeave(ctx context.Context, token string, v talk.Visitor, call int64) (talk.Call, error)
}

// Deps is what the Service is built from. Calls may be nil: then a day is a
// timetable without video.
type Deps struct {
	Pool         *pgxpool.Pool
	Calls        Calls
	Files        Files
	Mailer       Mailer
	Jobs         Jobs
	AddressLimit Limiter
	// AskLimit counts what one link writes to the organiser.
	AskLimit  Limiter
	Log       *slog.Logger
	Origin    string
	MasterKey []byte
	Now       func() time.Time
}

// Service is Meetings' interview days.
type Service struct {
	d       Deps
	q       *store.Queries
	linkKey []byte
}

// New makes the Service. Call Register to give the scheduler its kind.
func New(d Deps) *Service {
	m := hmac.New(sha256.New, d.MasterKey)
	m.Write([]byte("interview-links"))
	if d.Now == nil {
		d.Now = time.Now
	}
	d.Origin = strings.TrimRight(d.Origin, "/")
	return &Service{d: d, q: store.New(d.Pool), linkKey: m.Sum(nil)}
}

// SetClock sets the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.d.Now = now }

func (s *Service) callsOn() bool { return s.d.Calls != nil && s.d.Calls.CallsOn() }

func (s *Service) mailOn() bool { return s.d.Mailer != nil && s.d.Mailer.Enabled() }

// secret is what only this server makes from these words.
func (s *Service) secret(words ...string) string {
	m := hmac.New(sha256.New, s.linkKey)
	m.Write([]byte(strings.Join(words, "\n")))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:24])
}

// token is a person's own link: made again whenever it is shown or mailed,
// so the table keeps its hash alone. Another link_no is another link.
func (s *Service) token(p store.InterviewPerson) string {
	return s.secret("person", strconv.FormatInt(p.ID, 10), strconv.Itoa(int(p.LinkNo)))
}

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func (s *Service) link(p store.InterviewPerson) string {
	return s.d.Origin + PagePrefix + s.token(p)
}

// Brief is a day in the list.
type Brief struct {
	ID           int64  `json:"id"`
	Title        string `json:"title"`
	Day          string `json:"day" doc:"YYYY-MM-DD"`
	Applicants   int    `json:"applicants"`
	Interviewers int    `json:"interviewers"`
	Season       *int64 `json:"season,omitempty" doc:"The season it belongs to"`
}

// Event is what everybody does at one time.
type Event struct {
	ID     int64  `json:"id" doc:"0 for a new one"`
	Title  string `json:"title" minLength:"1" maxLength:"120"`
	Starts int    `json:"starts" minimum:"0" maximum:"1439" doc:"Minutes after midnight"`
	Length int    `json:"length" minimum:"5" maximum:"720"`
	Who    string `json:"who" enum:"everyone,applicants,interviewers"`
	Video  bool   `json:"video" doc:"Held in a call"`
	Quiet  bool   `json:"quiet,omitempty" doc:"People come in with camera and microphone off"`
}

// Person is an applicant or an interviewer, as the organiser sees them.
type Person struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	// Link is their own page.
	Link        string     `json:"link"`
	SentAt      *time.Time `json:"sentAt,omitempty"`
	Undelivered bool       `json:"undelivered" doc:"The mail with the link did not go out"`
	// An applicant's.
	Out   bool    `json:"out" doc:"Does not come"`
	Apart []int64 `json:"apart" doc:"Interviewers they never meet"`
	Has   int     `json:"has" doc:"Interviews in the timetable"`
	Wants int     `json:"wants" doc:"Interviews they are to have"`
	File  *int64  `json:"file,omitempty" doc:"Their application, a PDF in the organiser's Files"`
}

// Room is a room with its interviewers.
type Room struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	People []Person `json:"people"`
}

// Place is one interview in the timetable.
type Place struct {
	Room      int64  `json:"room"`
	Round     int    `json:"round"`
	Applicant int64  `json:"applicant" doc:"0: kept free"`
	Fixed     bool   `json:"fixed" doc:"Set by hand"`
	Clash     string `json:"clash,omitempty" doc:"What is wrong with it"`
}

// Change is an applicant who came to the day, or left it, by their own choice
// after its timetable was worked out.
type Change struct {
	Name string    `json:"name"`
	Came bool      `json:"came"`
	At   time.Time `json:"at"`
}

// Day is everything of an interview day, for its organiser.
type Day struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Day    string `json:"day" doc:"YYYY-MM-DD"`
	Zone   string `json:"zone"`
	Starts int    `json:"starts" doc:"The first interview, minutes after midnight"`
	Length int    `json:"length" doc:"Minutes"`
	Gap    int    `json:"gap" doc:"Minutes between two interviews"`
	Each   int    `json:"each" doc:"Interviews for each applicant; 0: one in every room"`
	// Rounds are the times the rounds of the timetable begin.
	Rounds     []int    `json:"rounds"`
	Events     []Event  `json:"events"`
	Rooms      []Room   `json:"rooms"`
	Applicants []Person `json:"applicants"`
	Places     []Place  `json:"places"`
	Mail       bool     `json:"mail" doc:"Links can be mailed"`
	Calls      bool     `json:"calls" doc:"Video calls are set up"`
	Season     *int64   `json:"season,omitempty" doc:"The season it belongs to"`
	Changes    []Change `json:"changes" doc:"Who came and left by their own choice since the timetable was worked out"`
}

// whole is a day as it is stored.
type whole struct {
	day    store.InterviewDay
	rooms  []store.InterviewRoom
	events []store.InterviewEvent
	people []store.InterviewPerson
	aparts []store.InterviewApart
	places []store.InterviewPlace
	// changes are who came and left by their own choice (dates.go).
	changes []store.InterviewChange
	// season is held while a day of one is changed; nil otherwise.
	season *held
}

func readWhole(ctx context.Context, q *store.Queries, day store.InterviewDay) (whole, error) {
	w := whole{day: day}
	var err error
	if w.rooms, err = q.InterviewRooms(ctx, day.ID); err != nil {
		return w, err
	}
	if w.events, err = q.InterviewEvents(ctx, day.ID); err != nil {
		return w, err
	}
	if w.people, err = q.InterviewPeople(ctx, day.ID); err != nil {
		return w, err
	}
	if w.aparts, err = q.InterviewAparts(ctx, day.ID); err != nil {
		return w, err
	}
	if w.places, err = q.InterviewPlaces(ctx, day.ID); err != nil || day.SeasonID == nil {
		return w, err
	}
	w.changes, err = q.InterviewChanges(ctx, day.ID)
	return w, err
}

// problem is the timetable's question for this day. all: also what was not
// set by hand stays (the count of what is wanted, not another timetable).
func (w whole) problem() problem {
	p := problem{each: int(w.day.Each)}
	for _, r := range w.rooms {
		p.rooms = append(p.rooms, r.ID)
	}
	roomOf := map[int64]int64{}
	for _, x := range w.people {
		if x.RoomID != nil {
			roomOf[x.ID] = *x.RoomID
		} else if !x.Out {
			p.applicants = append(p.applicants, x.ID)
		}
	}
	apart := map[[2]int64]bool{}
	for _, a := range w.aparts {
		apart[[2]int64{a.ApplicantID, roomOf[a.InterviewerID]}] = true
	}
	p.apart = func(applicant, room int64) bool { return apart[[2]int64{applicant, room}] }
	for _, x := range w.places {
		if x.Fixed {
			p.kept = append(p.kept, placeOf(x))
		}
	}
	return p
}

func placeOf(x store.InterviewPlace) place {
	l := place{room: x.RoomID, round: int(x.Round), fixed: x.Fixed}
	if x.ApplicantID != nil {
		l.applicant = *x.ApplicantID
	}
	return l
}

// rounds are the times the rounds begin, to the last one used.
func (w whole) rounds() []int {
	n := 0
	for _, p := range w.places {
		n = max(n, int(p.Round)+1)
	}
	busy := make([]span, len(w.events))
	for i, e := range w.events {
		busy[i] = span{int(e.Starts), int(e.Starts + e.Length)}
	}
	return roundStarts(int(w.day.Starts), int(w.day.Length), int(w.day.Gap), n, busy)
}

// at is the instant of a minute of the day in its own zone.
func (w whole) at(minute int) time.Time {
	d := w.day.HeldOn.Time
	return time.Date(d.Year(), d.Month(), d.Day(), 0, minute, 0, 0, zoneOf(w.day.Zone))
}

func zoneOf(name string) *time.Location {
	if z, err := time.LoadLocation(name); err == nil && name != "" && name != "Local" {
		return z
	}
	return time.UTC
}

// clashes says what is wrong with places, by room and round: somebody in
// two rooms at once, two who are kept apart, a round after midnight.
func (w whole) clashes() map[[2]int64]string {
	out := map[[2]int64]string{}
	p := w.problem()
	starts := w.rounds()
	names := map[int64]string{}
	for _, r := range w.rooms {
		names[r.ID] = r.Name
	}
	at := map[[2]int64]int64{}
	for _, x := range w.places {
		l := placeOf(x)
		if l.applicant == 0 {
			continue
		}
		key := [2]int64{l.room, int64(l.round)}
		who := [2]int64{l.applicant, int64(l.round)}
		switch other, twice := at[who]; {
		case twice:
			out[key] = "Also in " + names[other]
			out[[2]int64{other, int64(l.round)}] = "Also in " + names[l.room]
		case p.apart(l.applicant, l.room):
			out[key] = "Kept apart from this room"
		case starts[l.round]+int(w.day.Length) > 24*60:
			out[key] = "After midnight"
		}
		at[who] = l.room
	}
	return out
}

func (s *Service) person(p store.InterviewPerson) Person {
	return Person{ID: p.ID, Name: p.Name, Email: p.Email, Link: s.link(p), SentAt: p.SentAt, Undelivered: p.Undelivered, Out: p.Out, Apart: []int64{}, File: p.FileID}
}

// shown is the day for its organiser.
func (s *Service) shown(w whole) Day {
	d := w.day
	out := Day{ID: d.ID, Title: d.Title, Day: d.HeldOn.Time.Format(time.DateOnly), Zone: d.Zone, Starts: int(d.Starts), Length: int(d.Length), Gap: int(d.Gap),
		Each: int(d.Each), Rounds: w.rounds(), Events: []Event{}, Rooms: []Room{}, Applicants: []Person{}, Places: []Place{}, Mail: s.mailOn(), Calls: s.callsOn(), Season: d.SeasonID, Changes: []Change{}}
	for _, c := range w.changes {
		out.Changes = append(out.Changes, Change{Name: c.Name, Came: c.Came, At: c.At})
	}
	for _, e := range w.events {
		out.Events = append(out.Events, Event{ID: e.ID, Title: e.Title, Starts: int(e.Starts), Length: int(e.Length), Who: e.Who, Video: e.Video, Quiet: e.Quiet})
	}
	clashes, has := w.clashes(), map[int64]int{}
	for _, x := range w.places {
		l := placeOf(x)
		has[l.applicant]++
		out.Places = append(out.Places, Place{Room: l.room, Round: l.round, Applicant: l.applicant, Fixed: l.fixed, Clash: clashes[[2]int64{l.room, int64(l.round)}]})
	}
	p := w.problem()
	for _, r := range w.rooms {
		room := Room{ID: r.ID, Name: r.Name, People: []Person{}}
		for _, x := range w.people {
			if x.RoomID != nil && *x.RoomID == r.ID {
				room.People = append(room.People, s.person(x))
			}
		}
		out.Rooms = append(out.Rooms, room)
	}
	for _, x := range w.people {
		if x.RoomID != nil {
			continue
		}
		one := s.person(x)
		for _, a := range w.aparts {
			if a.ApplicantID == x.ID {
				one.Apart = append(one.Apart, a.InterviewerID)
			}
		}
		if one.Has = has[x.ID]; !x.Out {
			one.Wants = p.wanted(x.ID)
		}
		out.Applicants = append(out.Applicants, one)
	}
	return out
}

// List are the person's interview days, the latest first.
func (s *Service) List(ctx context.Context, owner int64) ([]Brief, error) {
	rows, err := s.q.InterviewDaysOf(ctx, owner)
	out := make([]Brief, 0, len(rows))
	for _, r := range rows {
		out = append(out, Brief{ID: r.ID, Title: r.Title, Day: r.HeldOn.Time.Format(time.DateOnly), Applicants: int(r.Applicants), Interviewers: int(r.Interviewers), Season: r.SeasonID})
	}
	return out, err
}

// Get is one of the person's interview days.
func (s *Service) Get(ctx context.Context, owner, id int64) (Day, error) {
	d, err := s.q.InterviewDay(ctx, store.InterviewDayParams{ID: id, OwnerID: owner})
	if db.NotFound(err) {
		return Day{}, ErrNotFound
	}
	if err != nil {
		return Day{}, err
	}
	w, err := readWhole(ctx, s.q, d)
	return s.shown(w), err
}

func dateOf(day string) (pgtype.Date, error) {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil || t.Year() < 2000 || t.Year() > 2200 {
		return pgtype.Date{}, ErrBadDay
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

func cleanZone(zone string) error {
	if _, err := time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" {
		return ErrBadDay
	}
	return nil
}

// cleanName keeps a name to one line of at most n characters.
func cleanName(name string, n int) (string, error) {
	name = strings.Join(strings.Fields(plaintext.Typed(name)), " ")
	if name == "" || len([]rune(name)) > n {
		return "", ErrBadName
	}
	return name, nil
}

// cleanEmail is an address as written, or none.
func cleanEmail(address string) (string, error) {
	address = strings.TrimSpace(plaintext.Typed(address))
	if address == "" {
		return "", nil
	}
	name, host, ok := strings.Cut(address, "@")
	if !ok || name == "" || !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") ||
		len(address) > 254 || strings.ContainsAny(address, " \t\r\n<>,;:\"()[]\\") || strings.Contains(host, "@") {
		return "", ErrBadEmail
	}
	if _, err := url.Parse("mailto:" + address); err != nil {
		return "", ErrBadEmail
	}
	return address, nil
}

func find[T any](list []T, is func(T) bool) (T, bool) {
	if i := slices.IndexFunc(list, is); i >= 0 {
		return list[i], true
	}
	var none T
	return none, false
}
