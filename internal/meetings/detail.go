package meetings

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/pim"
	"hearth/internal/shares"
	"hearth/internal/talk"
)

// readKey reads a line's key: its kind, its id and, for one time of a
// series, that time's.
func readKey(key string) (r ref, meeting int64, ok bool) {
	kinds := map[string]int32{"m": ofHearth, "b": ofBooking, "e": ofEvent}
	if len(key) < 2 {
		return r, 0, false
	}
	r.src = kinds[key[:1]]
	id, held, series := strings.Cut(key[1:], ".")
	n, err := strconv.ParseInt(id, 10, 64)
	if r.src == 0 || err != nil || n <= 0 || series && r.src != ofHearth {
		return r, 0, false
	}
	r.id = n
	if series {
		t, err := strconv.ParseInt(held, 10, 64)
		if err != nil || t <= 0 {
			return r, 0, false
		}
		r.src, r.id = ofSeries, t
	}
	return r, n, true
}

// Get is one meeting with everything Hearth knows of it, for someone it is
// listed for; ErrNotFound for anyone else.
func (s *Service) Get(ctx context.Context, u pim.User, key string) (MeetingDetail, error) {
	d := MeetingDetail{Invited: []MeetingPerson{}, Files: []MeetingRecording{}}
	r, meeting, ok := readKey(key)
	if !ok {
		return d, ErrNotFound
	}
	u = s.pim.Addressed(ctx, u)
	b, err := s.batch(ctx, u, []ref{r}, true)
	if err != nil {
		return d, err
	}
	if r.src == ofSeries && b.times[r.id].MeetingID != meeting {
		return d, ErrNotFound
	}
	d.Past = s.over(b, r)
	m, ok := s.line(u, b, r, d.Past)
	if !ok {
		return d, ErrNotFound
	}
	d.Meeting = m
	if gone, err := s.removed(ctx, u, d.Meeting); err != nil || gone {
		return MeetingDetail{}, cmp.Or[error](err, ErrNotFound)
	}
	switch r.src {
	case ofBooking:
		k := b.bookings[r.id]
		d.Booking = k.ID
		d.Invited = append(d.Invited, MeetingPerson{Name: k.Name})
		return d, s.eventOf(ctx, u, k.EventUid, &d)
	case ofEvent:
		e := b.events[r.id]
		d.Event = eventAddress(e.PimObject.CollectionID, e.PimObject.Uri)
		if occ, ok := pim.FirstOccurrence([]byte(e.PimObject.Data), nil); ok {
			for _, n := range pim.PeopleOf(occ.Component, u).Attendees {
				d.Invited = append(d.Invited, MeetingPerson{Name: n})
			}
		}
		return d, nil
	}
	return d, s.hearthDetail(ctx, u, b.hearth[m.id], &d)
}

// removed says whether the person took this line off their page (Remove).
func (s *Service) removed(ctx context.Context, u pim.User, m Meeting) (bool, error) {
	row := store.MeetingRemovedParams{UserID: u.ID}
	switch m.src {
	case ofEvent:
		row.ObjectID = m.id
	case ofHearth, ofSeries:
		row.MeetingID, row.TimeID = m.id, m.time
	default:
		return false, nil
	}
	return s.q.MeetingRemoved(ctx, row)
}

// over says whether a meeting named by its key is a past one, as
// MeetingsPast has it.
func (s *Service) over(b batch, r ref) bool {
	now := s.now()
	switch r.src {
	case ofHearth:
		m := b.hearth[r.id]
		return m.Ended || !m.Live && m.Ends != nil && !m.Ends.After(now)
	case ofSeries:
		return true
	case ofBooking:
		return !b.bookings[r.id].EndsAt.After(now)
	default:
		e := b.events[r.id].PimObject
		occ, ok := pim.FirstOccurrence([]byte(e.Data), nil)
		return ok && !occ.Recurring && !occ.End.After(now)
	}
}

// eventAddress is an event as Calendar's address names it (?event=).
func eventAddress(calendar int64, uri string) string {
	return strconv.FormatInt(calendar, 10) + "/" + uri + "/"
}

// eventOf finds the person's own copy of an event.
func (s *Service) eventOf(ctx context.Context, u pim.User, uid string, d *MeetingDetail) error {
	e, err := s.q.MeetingOwnEvent(ctx, store.MeetingOwnEventParams{Uid: uid, OwnerID: u.ID})
	if db.NotFound(err) {
		return nil
	}
	d.Event = eventAddress(e.CollectionID, e.Uri)
	return err
}

// hearthDetail adds to a meeting of Hearth's own its event, booking, people
// and recordings.
func (s *Service) hearthDetail(ctx context.Context, u pim.User, in talk.MeetingInfo, d *MeetingDetail) error {
	events, err := s.q.MeetingEvents(ctx, []int64{in.ID})
	if err != nil {
		return err
	}
	if len(events) > 0 {
		if err := s.eventOf(ctx, u, events[0].Uid, d); err != nil {
			return err
		}
	}
	if d.Organising && len(events) > 0 && strings.HasPrefix(events[0].Uid, "appt-") {
		id, err := s.q.MeetingBooking(ctx, store.MeetingBookingParams{OwnerID: u.ID, Uid: events[0].Uid, Token: in.Token})
		if err != nil && !db.NotFound(err) {
			return err
		}
		d.Booking = id
	}
	invited, err := s.q.MeetingInvited(ctx, in.Invitees)
	if err != nil {
		return err
	}
	for _, p := range invited {
		if p.ID != in.Owner {
			d.Invited = append(d.Invited, MeetingPerson{Name: p.Name})
		}
	}
	if d.Organising {
		// A repeating meeting's people belong to one of its times.
		if d.Counted = !in.Repeats || d.time != 0; d.Counted {
			came, err := s.q.MeetingPeople(ctx, store.MeetingPeopleParams{MeetingID: in.ID, OwnerID: u.ID, TimeID: d.time})
			if err != nil {
				return err
			}
			for _, p := range came {
				d.Came = append(d.Came, MeetingPerson{Name: p.Name, Guest: p.Guest})
			}
		}
		d.CanDelete = d.Past && (d.time != 0 || !in.Repeats)
	}
	return s.recordings(ctx, u, in, d)
}

// recordings lists the files the person may open: all of the organiser's
// own, and for someone invited those shared with them in Files.
func (s *Service) recordings(ctx context.Context, u pim.User, in talk.MeetingInfo, d *MeetingDetail) error {
	rows, err := s.q.MeetingRecordings(ctx, []int64{in.ID})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		d.RecordingLikely = d.Organising && d.Past && in.Records && len(d.Came) > 0 && in.Ends != nil && in.Ends.Add(madeWithin).After(s.now())
		return nil
	}
	seen, err := s.nodes(ctx, u, rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.FileID == nil {
			d.RecordingComing = d.RecordingComing || d.Organising && r.State == "waiting"
			continue
		}
		n, ok := seen[*r.FileID]
		if !ok {
			continue
		}
		rec := MeetingRecording{File: n.ID, Name: n.Name, RecordedAt: r.RecordedAt}
		if d.Organising {
			to, err := s.notYet(ctx, u, in, n.ID)
			if err != nil {
				return err
			}
			rec.Waiting, rec.Shared = len(to), len(d.Invited)-len(to)
		}
		d.Files = append(d.Files, rec)
	}
	d.Recordings = len(d.Files)
	return nil
}

// notYet are the people invited to whom the organiser has not shared the
// file itself. One who reaches it another way (a shared folder, a group)
// counts too: sharing it again does no harm.
func (s *Service) notYet(ctx context.Context, u pim.User, in talk.MeetingInfo, file int64) ([]int64, error) {
	given, err := s.shares.ForFile(ctx, fileUser(u), file)
	if err != nil {
		return nil, err
	}
	invited, err := s.q.MeetingInvited(ctx, in.Invitees)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, p := range invited {
		if p.ID != in.Owner && !slices.ContainsFunc(given, func(sh shares.Share) bool { return sh.Type == shares.TypeUser && sh.WithID == p.ID }) {
			out = append(out, p.ID)
		}
	}
	return out, nil
}

func fileUser(u pim.User) files.User {
	return files.User{ID: u.ID, Username: u.Username, Guest: u.Guest}
}

// nodes are the recordings' files as the person sees them, by id.
func (s *Service) nodes(ctx context.Context, u pim.User, rows []store.MeetingRecordingsRow) (map[int64]files.Node, error) {
	var ids []int64
	for _, r := range rows {
		if r.FileID != nil {
			ids = append(ids, *r.FileID)
		}
	}
	list, err := s.files.ByIDs(ctx, fileUser(u), ids)
	out := make(map[int64]files.Node, len(list))
	for _, n := range list {
		out[n.ID] = n
	}
	return out, err
}

// recordingCounts is how many recordings of each meeting the person may open.
func (s *Service) recordingCounts(ctx context.Context, u pim.User, meetings []int64) (map[int64]int, error) {
	out := map[int64]int{}
	rows, err := s.q.MeetingRecordings(ctx, meetings)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	seen, err := s.nodes(ctx, u, rows)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if r.FileID == nil || r.MeetingID == nil {
			continue
		}
		if _, ok := seen[*r.FileID]; ok {
			out[*r.MeetingID]++
		}
	}
	return out, nil
}

// ShareRecording gives one of the organiser's recordings to the people
// invited who have not got it: an ordinary share of the file to each,
// view only, as from Files, where it is changed and taken back.
func (s *Service) ShareRecording(ctx context.Context, u pim.User, key string, file int64) (MeetingDetail, error) {
	d, err := s.Get(ctx, u, key)
	if err != nil {
		return d, err
	}
	if !d.Organising || !slices.ContainsFunc(d.Files, func(r MeetingRecording) bool { return r.File == file }) {
		return d, ErrNotFound
	}
	in, err := s.talk.MeetingsOf(ctx, u.ID, []int64{d.id}, s.now())
	if err != nil {
		return d, err
	}
	to, err := s.notYet(ctx, u, in[d.id], file)
	if err != nil {
		return d, err
	}
	nodes, err := s.files.ByIDs(ctx, fileUser(u), []int64{file})
	if err != nil {
		return d, err
	}
	if len(nodes) == 0 {
		return d, files.ErrNotFound
	}
	view := files.PermRead
	for _, id := range to {
		if _, err := s.shares.Create(ctx, fileUser(u), shares.Request{Path: nodes[0].Path, Type: shares.TypeUser, WithID: id, Permissions: &view, ExpectedFileID: &file}); err != nil && !errors.Is(err, shares.ErrOwner) {
			return d, err
		}
	}
	return s.Get(ctx, u, key)
}
