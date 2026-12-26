// Package meetings is one person's meetings in one list, whichever service
// holds them (docs/decisions.md, "Meetings, one page"): what is coming and
// what is over, read from where meetings already live. Hearth's own, of
// every service, are Talk's (internal/talk meetings.go); a booking held at
// the organiser's own link is Appointments'; an event with a video link
// Hearth did not make is Calendar's. Nothing is copied into a list of its
// own, so nothing can disagree.
//
// A person sees the meetings they organise and those they were invited to
// with their account here, and their own calendars' events, but for what
// they took off their page themselves (Remove). Having joined by a link
// alone lists nothing. Who came is the organiser's to see. A
// recording is a file: someone invited sees it here once it is shared with
// them in Files, and this package has no other way to give it.
package meetings

import (
	"context"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/pim"
	"hearth/internal/shares"
	"hearth/internal/talk"
)

const (
	// pageSize is how many past meetings one request gives.
	pageSize = 30
	// soon: a meeting this close to its start is on now.
	soon = 5 * time.Minute
	// maxComing bounds what is to come.
	maxComing = 200
	// madeWithin is how long after a meeting its recording is looked for
	// (BigBlueButtonRecordingRooms, PlugnmeetRecordingRooms).
	madeWithin = 48 * time.Hour
)

// AuditDeleted is the audit log's action for a past meeting deleted, by
// its number alone.
const AuditDeleted = "meetings.deleted"

var (
	// ErrNotFound covers a meeting that is not there and one the person has
	// no part in alike.
	ErrNotFound = fault.New(404, "meeting_not_found", "That meeting is not there")
	// ErrNotOver: only a past meeting of one's own is deleted here.
	ErrNotOver = fault.Conflict("meeting_not_over", "This meeting is not over yet")
	// ErrOwn: what the person holds is ended, deleted or cancelled, never
	// only hidden from them.
	ErrOwn = fault.Conflict("meeting_own", "End or delete this meeting instead")
	// ErrChoice: the service named is none a meeting can be started with.
	ErrChoice = fault.Invalid("meeting_service", "Choose a meeting service")
)

// Where a meeting is kept: MeetingsPast's src.
const (
	ofHearth  = 1
	ofSeries  = 2
	ofBooking = 3
	ofEvent   = 4
)

// Meeting is one line of the lists.
type Meeting struct {
	Key   string    `json:"key" doc:"Names the meeting in /meetings/{key}"`
	Title string    `json:"title"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Service holds it: "talk", a provider, or "link" for an address of
	// somebody's own at a service Hearth does not know.
	Service    string `json:"service" doc:"talk, plugnmeet, bigbluebutton, jitsi, google_meet, zoom, teams, webex, or link for another address"`
	Organiser  string `json:"organiser"`
	Organising bool   `json:"organising" doc:"The one asking organises it"`
	Repeats    bool   `json:"repeats"`
	Now        bool   `json:"now" doc:"Going on, or about to start"`
	State      string `json:"state" enum:"open,preparing,failed,uncertain,unavailable,ended"`
	// Token is the meeting's page in Hearth; URL its own address otherwise.
	Token string `json:"token,omitempty"`
	URL   string `json:"url,omitempty"`
	// People came, as the organiser may know; Recordings can be opened by
	// the one asking.
	People     int `json:"people,omitempty"`
	Recordings int `json:"recordings,omitempty"`

	src      int32
	id, time int64
}

// MeetingPerson is someone invited, or who came.
type MeetingPerson struct {
	Name  string `json:"name"`
	Guest bool   `json:"guest,omitempty" doc:"Came without an account"`
}

// MeetingRecording is a recording's file, as the one asking may open it.
type MeetingRecording struct {
	File       int64     `json:"file"`
	Name       string    `json:"name"`
	RecordedAt time.Time `json:"recordedAt"`
	// For the organiser: how many of the people invited it is shared with,
	// and how many not.
	Shared  int `json:"shared"`
	Waiting int `json:"waiting"`
}

// MeetingDetail is everything Hearth knows of one meeting.
type MeetingDetail struct {
	Meeting
	Past bool `json:"past"`
	// Event is the person's own calendar event, as Calendar's address takes
	// it; Booking the organiser's booking.
	Event   string `json:"event,omitempty"`
	Booking int64  `json:"booking,omitempty"`
	// Came is absent where Hearth cannot know, or may not say.
	Came    []MeetingPerson    `json:"came,omitempty"`
	Counted bool               `json:"counted" doc:"Came holds who came through Hearth; false where Hearth cannot know, or the one asking is not the organiser"`
	Invited []MeetingPerson    `json:"invited"`
	Files   []MeetingRecording `json:"files" doc:"Its recordings"`
	// RecordingComing: one was made and is not in Files yet.
	RecordingComing bool `json:"recordingComing"`
	// RecordingLikely: recording was allowed, people came, and the service
	// has said nothing yet; it never says whether anyone recorded.
	RecordingLikely bool `json:"recordingLikely" doc:"Recording was allowed and a video may still be being made"`
	CanDelete       bool `json:"canDelete"`
}

// Service reads the lists.
type Service struct {
	pool   *pgxpool.Pool
	q      *store.Queries
	pim    *pim.Service
	talk   *talk.Service
	files  *files.Service
	shares *shares.Service
	now    func() time.Time
}

// Deps are what the lists are read from. Talk may be nil: then only
// bookings and events with a link of their own are listed.
type Deps struct {
	Pool   *pgxpool.Pool
	PIM    *pim.Service
	Talk   *talk.Service
	Files  *files.Service
	Shares *shares.Service
}

// New makes the service.
func New(d Deps) *Service {
	return &Service{pool: d.Pool, q: store.New(d.Pool), pim: d.PIM, talk: d.Talk, files: d.Files, shares: d.Shares, now: time.Now}
}

// ref is one row of the lists' statements.
type ref struct {
	src int32
	id  int64
	at  time.Time
}

// Coming lists what is going on and to come, soonest first; a series by its
// next time.
func (s *Service) Coming(ctx context.Context, u pim.User) ([]Meeting, error) {
	now := s.now()
	rows, err := s.q.MeetingsComing(ctx, store.MeetingsComingParams{UserID: u.ID, Now: now})
	if err != nil {
		return nil, err
	}
	refs := make([]ref, len(rows))
	for i, r := range rows {
		refs[i] = ref{r.Src, r.ID, r.At}
	}
	list, err := s.read(ctx, u, refs, false)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Now != list[j].Now {
			return list[i].Now
		}
		return list[i].Start.Before(list[j].Start)
	})
	return list[:min(len(list), maxComing)], nil
}

// Past lists what is over within the time ended meetings are kept, newest
// first, a page at a time: after is the cursor the page before gave ("" for
// the first), next is "" on the last. find looks in the titles.
func (s *Service) Past(ctx context.Context, u pim.User, find, after string) (list []Meeting, next string, err error) {
	now := s.now()
	args := store.MeetingsPastParams{UserID: u.ID, Now: now, Since: now.AddDate(0, 0, -talk.MeetingsKept), Before: now.AddDate(10, 0, 0),
		TitleLike: "%" + likeText.Replace(strings.TrimSpace(find)) + "%", N: pageSize + 1}
	if after != "" {
		if args.Before, args.BeforeSrc, args.BeforeID, err = readCursor(after); err != nil {
			return nil, "", err
		}
	}
	// A page may hold only events that turn out to be no meeting (declined
	// ones): the next is read then, a few times at most.
	for range 5 {
		rows, err := s.q.MeetingsPast(ctx, args)
		if err != nil {
			return nil, "", err
		}
		next = ""
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			last := rows[pageSize-1]
			args.Before, args.BeforeSrc, args.BeforeID = last.At, last.Src, last.ID
			next = strconv.FormatInt(last.At.UnixMicro(), 10) + "_" + strconv.Itoa(int(last.Src)) + "_" + strconv.FormatInt(last.ID, 10)
		}
		refs := make([]ref, len(rows))
		for i, r := range rows {
			refs[i] = ref{r.Src, r.ID, r.At}
		}
		if list, err = s.read(ctx, u, refs, true); err != nil || len(list) > 0 || next == "" {
			return list, next, err
		}
	}
	return list, next, nil
}

// likeText keeps what is looked for from being read as a pattern.
var likeText = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func readCursor(c string) (at time.Time, src int32, id int64, err error) {
	p := strings.Split(c, "_")
	bad := fault.Invalid("cursor", "Unknown page of meetings")
	if len(p) != 3 {
		return at, 0, 0, bad
	}
	us, err1 := strconv.ParseInt(p[0], 10, 64)
	n, err2 := strconv.ParseInt(p[1], 10, 32)
	id, err3 := strconv.ParseInt(p[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || us < 0 || us > 253402300799e6 {
		return at, 0, 0, bad
	}
	return time.UnixMicro(us), int32(n), id, nil
}

// batch is what a page's rows are made of, each kind read once.
type batch struct {
	hearth   map[int64]talk.MeetingInfo
	times    map[int64]store.TalkMeetingTime
	series   map[int64]store.MeetingEventsRow
	bookings map[int64]store.ApptBooking
	events   map[int64]store.MeetingOwnEventsRow
	people   map[int64]int
	timeOf   map[int64]int
	files    map[int64]int
}

// read makes the lines for refs in their order, leaving out what turns out
// not to be the person's meeting.
func (s *Service) read(ctx context.Context, u pim.User, refs []ref, past bool) ([]Meeting, error) {
	u = s.pim.Addressed(ctx, u)
	b, err := s.batch(ctx, u, refs, past)
	if err != nil {
		return nil, err
	}
	out := make([]Meeting, 0, len(refs))
	for _, r := range refs {
		if m, ok := s.line(u, b, r, past); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *Service) batch(ctx context.Context, u pim.User, refs []ref, past bool) (batch, error) {
	ids := map[int32][]int64{}
	for _, r := range refs {
		ids[r.src] = append(ids[r.src], r.id)
	}
	b := batch{times: map[int64]store.TalkMeetingTime{}, series: map[int64]store.MeetingEventsRow{}, bookings: map[int64]store.ApptBooking{},
		events: map[int64]store.MeetingOwnEventsRow{}, people: map[int64]int{}, timeOf: map[int64]int{}, files: map[int64]int{}}
	meetings := ids[ofHearth]
	if len(ids[ofSeries]) > 0 {
		rows, err := s.q.MeetingTimesByID(ctx, ids[ofSeries])
		if err != nil {
			return b, err
		}
		for _, t := range rows {
			b.times[t.ID] = t
			meetings = append(meetings, t.MeetingID)
		}
	}
	var err error
	if s.talk != nil && len(meetings) > 0 {
		if b.hearth, err = s.talk.MeetingsOf(ctx, u.ID, meetings, s.now()); err != nil {
			return b, err
		}
		var series []int64
		for id, m := range b.hearth {
			if m.Repeats {
				series = append(series, id)
			}
		}
		if len(series) > 0 {
			rows, err := s.q.MeetingEvents(ctx, series)
			if err != nil {
				return b, err
			}
			for _, r := range rows {
				b.series[r.MeetingID] = r
			}
		}
	}
	if past && len(b.hearth) > 0 {
		rows, err := s.q.MeetingPeopleCount(ctx, store.MeetingPeopleCountParams{Meetings: meetings, OwnerID: u.ID, Times: ids[ofSeries]})
		if err != nil {
			return b, err
		}
		for _, r := range rows {
			b.timeOf[r.TimeID] = int(r.People)
			if !b.hearth[r.MeetingID].Repeats {
				b.people[r.MeetingID] = int(r.People)
			}
		}
		if b.files, err = s.recordingCounts(ctx, u, meetings); err != nil {
			return b, err
		}
	}
	if len(ids[ofBooking]) > 0 {
		rows, err := s.q.MeetingBookings(ctx, store.MeetingBookingsParams{Ids: ids[ofBooking], OwnerID: u.ID})
		if err != nil {
			return b, err
		}
		for _, r := range rows {
			b.bookings[r.ID] = r
		}
	}
	if len(ids[ofEvent]) > 0 {
		rows, err := s.q.MeetingOwnEvents(ctx, store.MeetingOwnEventsParams{Ids: ids[ofEvent], OwnerID: u.ID})
		if err != nil {
			return b, err
		}
		for _, r := range rows {
			b.events[r.PimObject.ID] = r
		}
	}
	return b, nil
}

// line is one row as the person sees it; false: it is not listed after all.
func (s *Service) line(u pim.User, b batch, r ref, past bool) (Meeting, bool) {
	m := Meeting{src: r.src, id: r.id, State: talk.MeetingOpen}
	switch r.src {
	case ofHearth, ofSeries:
		id := r.id
		if r.src == ofSeries {
			t, ok := b.times[r.id]
			if !ok {
				return m, false
			}
			id = t.MeetingID
		}
		in, ok := b.hearth[id]
		if !ok || !s.hearthLine(&m, in, b, r) {
			return m, false
		}
		m.Organising = in.Owner == u.ID
		m.Recordings = b.files[id]
	case ofBooking:
		k, ok := b.bookings[r.id]
		if !ok || k.BookedLink == nil {
			return m, false
		}
		m.Key, m.Title, m.Start, m.End, m.URL = "b"+strconv.FormatInt(k.ID, 10), k.Title+": "+k.Name, k.StartsAt, k.EndsAt, *k.BookedLink
		m.Service, m.Organising, m.Organiser = serviceAt(m.URL), true, u.DisplayName
	case ofEvent:
		e, ok := b.events[r.id]
		if !ok || !eventLine(&m, u, e, past, s.now()) {
			return m, false
		}
	}
	now := s.now()
	m.Now = m.Now || !past && !m.Start.After(now.Add(soon))
	if past {
		m.Now, m.State = false, talk.MeetingEnded
	}
	return m, true
}

// hearthLine fills in a meeting of Hearth's own.
func (s *Service) hearthLine(m *Meeting, in talk.MeetingInfo, b batch, r ref) bool {
	m.Key, m.time = "m"+strconv.FormatInt(in.ID, 10), 0
	m.id, m.Title, m.Token, m.Organiser, m.Repeats, m.State = in.ID, in.Title, in.Token, in.Organiser, in.Repeats, in.State
	if m.Service = in.Provider; m.Service == "" {
		m.Service = "talk"
	}
	m.Start, m.End, m.People, m.Now = in.Starts, in.Starts, b.people[in.ID], in.Live
	if in.Ends != nil {
		m.End = *in.Ends
	}
	if !in.Repeats {
		return true
	}
	event, found := b.series[in.ID]
	if r.src == ofSeries {
		// The time held, as the event planned it when it still does.
		t := b.times[r.id]
		m.Key, m.time, m.People = m.Key+"."+strconv.FormatInt(t.ID, 10), t.ID, b.timeOf[t.ID]
		m.Start, m.End = t.HeldAt, t.HeldAt
		if found {
			if occ, ok := pim.OccurrenceNear(event.Data, pim.LoadZone(event.Timezone), t.HeldAt); ok {
				m.Start, m.End = occ.Start, occ.End
			}
		}
		return true
	}
	if !found {
		return in.Live
	}
	occ, ok := pim.NextOccurrence(event.Data, pim.LoadZone(event.Timezone), s.now())
	if ok {
		m.Start, m.End = occ.Start, occ.End
	}
	return ok || in.Live
}

// eventLine fills in an event of the person's own calendar that names a
// link of its own. One cancelled or declined is no meeting of theirs, and
// of a series only the next time is listed: whether the earlier ones were
// held is not known.
func eventLine(m *Meeting, u pim.User, e store.MeetingOwnEventsRow, past bool, now time.Time) bool {
	zone := pim.LoadZone(e.PimCollection.Timezone)
	if zone == nil {
		zone = u.Zone
	}
	if zone == nil {
		zone = time.UTC
	}
	var occ pim.Occurrence
	var ok bool
	if past {
		occ, ok = pim.FirstOccurrence([]byte(e.PimObject.Data), zone)
		ok = ok && !occ.Recurring && !occ.End.After(now) && !strings.EqualFold(statusOf(occ), "CANCELLED")
	} else {
		occ, ok = pim.NextOccurrence(e.PimObject.Data, zone, now)
	}
	if !ok || occ.AllDay {
		return false
	}
	people := pim.PeopleOf(occ.Component, u)
	m.URL = pim.OwnVideoLink(occ.Component)
	if m.URL == "" || people.MyAnswer == "DECLINED" {
		return false
	}
	m.Key, m.Title, m.Start, m.End, m.Repeats = "e"+strconv.FormatInt(e.PimObject.ID, 10), e.PimObject.Title, occ.Start, occ.End, occ.Recurring
	if m.Title == "" {
		m.Title = "Untitled event"
	}
	m.Service = serviceAt(m.URL)
	m.Organising, m.Organiser = !people.IsOrganised || people.IOrganise, people.Organiser
	if m.Organising {
		m.Organiser = u.DisplayName
	}
	return true
}

func statusOf(o pim.Occurrence) string {
	if p := o.Component.Props.Get("STATUS"); p != nil {
		return p.Value
	}
	return ""
}

// serviceAt names the service an address of somebody's own belongs to.
func serviceAt(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return "link"
	}
	host := strings.ToLower(u.Hostname())
	for _, k := range []struct{ host, service string }{
		{"zoom.us", "zoom"}, {"meet.google.com", "google_meet"}, {"teams.microsoft.com", "teams"},
		{"teams.live.com", "teams"}, {"webex.com", "webex"}, {"meet.jit.si", "jitsi"},
	} {
		if host == k.host || strings.HasSuffix(host, "."+k.host) {
			return k.service
		}
	}
	return "link"
}

// Start makes a meeting for right now. choice is the editors' (pim.MeetingConferenceNew
// and a provider with its connection), "talk" or "plugnmeet".
func (s *Service) Start(ctx context.Context, owner int64, title, choice string) (m talk.Meeting, service string, err error) {
	provider, connection := choice, ""
	switch rest, managed := strings.CutPrefix(choice, pim.MeetingConferenceNew); {
	case s.talk == nil:
		return m, "", ErrChoice
	case managed:
		if provider, connection, _ = strings.Cut(rest, ":"); provider == "" || connection == "" {
			return m, "", ErrChoice
		}
	case choice != "talk" && choice != "plugnmeet":
		return m, "", ErrChoice
	}
	service = provider
	if provider == "talk" {
		provider = ""
	}
	m, err = s.talk.StartNow(ctx, owner, title, provider, connection)
	return m, service, err
}

// Delete takes a past meeting of the person's own out of the list, with who
// came to it: a single one, or one time of a series. Its calendar event and
// booking stay where they are, its recordings in Files; the audit log keeps
// that it was deleted.
func (s *Service) Delete(ctx context.Context, u pim.User, key string) error {
	d, err := s.Get(ctx, u, key)
	if err != nil {
		return err
	}
	if !d.Organising {
		return talk.ErrNotOrganiser
	}
	if !d.CanDelete {
		return ErrNotOver
	}
	if d.time == 0 && s.talk != nil {
		// Its link may have some of its last hour left.
		if err := s.talk.EndMeetingOf(ctx, u.ID, d.Token); err != nil {
			return err
		}
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		var n int64
		var err error
		if d.time != 0 {
			n, err = q.MeetingTimeDelete(ctx, store.MeetingTimeDeleteParams{ID: d.time, MeetingID: d.id, OwnerID: u.ID})
		} else {
			n, err = q.MeetingDelete(ctx, store.MeetingDeleteParams{ID: d.id, OwnerID: u.ID})
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return audit.Record(ctx, q, audit.Actor{ID: u.ID, Name: u.Username}, AuditDeleted, audit.Target{Type: "meeting", ID: d.id}, nil)
	})
}

// Remove takes a line off the person's own page for good, and changes
// nothing else: an event with a link of its own stays in Calendar, a
// meeting they were invited to goes on as it was. A series goes
// with all its times, unless the key names one of them.
func (s *Service) Remove(ctx context.Context, u pim.User, key string) error {
	d, err := s.Get(ctx, u, key)
	if err != nil {
		return err
	}
	row := store.MeetingRemoveParams{UserID: u.ID}
	switch {
	case d.src == ofEvent:
		row.ObjectID = &d.id
	case d.src == ofBooking || d.Organising:
		return ErrOwn
	case d.time != 0:
		row.TimeID = &d.time
	default:
		row.MeetingID = &d.id
	}
	return s.q.MeetingRemove(ctx, row)
}
