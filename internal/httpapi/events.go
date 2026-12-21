package httpapi

// Events for the web calendar (internal/pim/eventstore.go does the work):
// the occurrences a view shows, one event to read, save, move, delete or
// answer, .ics import and export, attendees' free/busy and suggestions.

import (
	"context"
	"hearth/internal/readaudit"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/pim"
)

// maxImport bounds one .ics upload (a large calendar's export is a few MB).
const maxImport = 20 << 20

type viewsInput struct {
	From      time.Time `query:"from" doc:"Start of the range (RFC 3339)"`
	To        time.Time `query:"to" doc:"End of the range, at most a year after from"`
	Calendars string    `query:"calendars" maxLength:"2000" doc:"Calendar ids, comma-separated; empty for every visible one"`
}

type viewsOutput struct {
	Body struct {
		Events []pim.View `json:"events"`
	}
}

type eventPath struct {
	ID  int64  `path:"id"`
	URI string `path:"uri" maxLength:"255"`
	// RecurrenceID picks one occurrence of a series.
	RecurrenceID string `query:"recurrenceId" maxLength:"40"`
}

type eventOutput struct{ Body pim.Event }

type eventCreateInput struct {
	ID   int64 `path:"id"`
	Body pim.Event
}

type eventUpdateInput struct {
	ID   int64  `path:"id"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		Event pim.Event `json:"event"`
		// ETag: the version edited (a newer one is refused).
		ETag string `json:"etag,omitempty" maxLength:"100"`
		// Scope for a recurring event: all, this or following.
		Scope        string `json:"scope,omitempty" enum:"all,this,following,"`
		RecurrenceID string `json:"recurrenceId,omitempty" maxLength:"40"`
	}
}

type eventDeleteInput struct {
	ID           int64  `path:"id"`
	URI          string `path:"uri" maxLength:"255"`
	ETag         string `query:"etag" maxLength:"100"`
	Scope        string `query:"scope" enum:"all,this,following,"`
	RecurrenceID string `query:"recurrenceId" maxLength:"40"`
}

type eventMoveInput struct {
	ID   int64  `path:"id"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		To   int64  `json:"to" doc:"The calendar to move it to"`
		ETag string `json:"etag,omitempty" maxLength:"100" doc:"The version of the event last seen"`
	}
}

type eventRespondInput struct {
	ID   int64  `path:"id"`
	URI  string `path:"uri" maxLength:"255"`
	Body struct {
		PartStat     string `json:"partStat" enum:"ACCEPTED,DECLINED,TENTATIVE"`
		RecurrenceID string `json:"recurrenceId,omitempty" maxLength:"40"`
		ETag         string `json:"etag,omitempty" maxLength:"100"`
	}
}

type icsImportInput struct {
	ID int64 `path:"id"`
	streamBody
}

type icsImportOutput struct{ Body pim.EventImport }

type freeBusyInput struct {
	Body struct {
		Attendees []string  `json:"attendees" maxItems:"100"`
		From      time.Time `json:"from"`
		To        time.Time `json:"to"`
	}
}

// AttendeeBusy is one person's busy periods; Known is false for someone
// whose calendar this server does not hold.
type AttendeeBusy struct {
	Email string     `json:"email"`
	Known bool       `json:"known"`
	Busy  []pim.Busy `json:"busy"`
}

type freeBusyOutput struct {
	Body struct {
		Attendees []AttendeeBusy `json:"attendees"`
	}
}

type attendeeSearchInput struct {
	Q string `query:"q" maxLength:"200"`
}

// Suggestion is someone to invite: a person here or a contact.
type Suggestion struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	// From: "user" (an account here) or "contact".
	From string `json:"from"`
}

type attendeeSearchOutput struct {
	Body struct {
		People []Suggestion `json:"people"`
	}
}

// calendarFor finds a calendar the person sees, by id.
func (s *Server) calendarFor(ctx context.Context, u pim.User, id int64) (pim.Collection, error) {
	c, err := s.pim.Collection(ctx, u, id)
	if err != nil {
		return c, err
	}
	if c.Kind == pim.KindAddressBook {
		return c, pim.ErrNotFound
	}
	return c, nil
}

func (s *Server) registerEvents() {
	tags := []string{"Calendar"}
	register(s, huma.Operation{OperationID: "pim-events", Method: http.MethodGet, Path: "/pim/events", Tags: tags,
		Summary: "Event occurrences in a time range, recurring ones expanded"}, Device,
		func(ctx context.Context, in *viewsInput) (*viewsOutput, error) {
			u := puser(principal(ctx))
			all, err := s.pim.Collections(ctx, u, "")
			if err != nil {
				return nil, err
			}
			want := map[int64]bool{}
			for _, x := range strings.Split(in.Calendars, ",") {
				if id, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
					want[id] = true
				}
			}
			var use []pim.Collection
			for _, c := range all {
				if (len(want) == 0 && !c.Hidden) || want[c.ID] {
					use = append(use, c)
				}
			}
			list, err := s.pim.Views(ctx, u, use, in.From, in.To)
			out := &viewsOutput{}
			out.Body.Events = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "event", Method: http.MethodGet, Path: "/pim/calendars/{id}/events/{uri}", Tags: tags,
		Summary: "One event, or one occurrence of a series"}, Device,
		func(ctx context.Context, in *eventPath) (*eventOutput, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			e, err := s.pim.GetEvent(ctx, u, c, in.URI, in.RecurrenceID)
			if err == nil {
				s.reads.Note(ctx, u.ID, readaudit.KindEvent, strconv.FormatInt(in.ID, 10)+"/"+in.URI, e.Title, readaudit.Opened)
			}
			return &eventOutput{Body: e}, err
		})

	register(s, huma.Operation{OperationID: "event-create", Method: http.MethodPost, Path: "/pim/calendars/{id}/events", Tags: tags,
		Summary: "Make an event", DefaultStatus: 201}, Browser,
		func(ctx context.Context, in *eventCreateInput) (*eventOutput, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			if err := in.Body.ResolveNewEventTime(); err != nil {
				return nil, err
			}
			made, err := s.eventMeeting(ctx, u, c, &in.Body, pim.MeetingEdit{})
			if err != nil {
				return nil, err
			}
			e, err := s.pim.CreateEvent(ctx, u, c, in.Body)
			s.unmakeMeeting(ctx, u.ID, made, err)
			return &eventOutput{Body: e}, err
		})

	register(s, huma.Operation{OperationID: "event-update", Method: http.MethodPut, Path: "/pim/calendars/{id}/events/{uri}", Tags: tags,
		Summary: "Change an event: the series, one occurrence, or it and the following"}, Browser,
		func(ctx context.Context, in *eventUpdateInput) (*eventOutput, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			old, err := s.storedMeeting(ctx, u, c, in)
			if err != nil {
				return nil, err
			}
			made, err := s.eventMeeting(ctx, u, c, &in.Body.Event, old)
			if err != nil {
				return nil, err
			}
			e, err := s.pim.UpdateEvent(ctx, u, c, in.URI, in.Body.ETag, in.Body.Scope, in.Body.RecurrenceID, in.Body.Event)
			s.unmakeMeeting(ctx, u.ID, made, err)
			return &eventOutput{Body: e}, err
		})

	register(s, huma.Operation{OperationID: "event-delete", Method: http.MethodDelete, Path: "/pim/calendars/{id}/events/{uri}", Tags: tags,
		Summary: "Delete an event, one occurrence, or it and the following"}, Browser,
		func(ctx context.Context, in *eventDeleteInput) (*empty, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			return &empty{}, s.pim.DeleteEvent(ctx, u, c, in.URI, in.ETag, in.Scope, in.RecurrenceID)
		})

	register(s, huma.Operation{OperationID: "event-move", Method: http.MethodPost, Path: "/pim/calendars/{id}/events/{uri}/move", Tags: tags,
		Summary: "Move an event (the whole series) to another calendar"}, Browser,
		func(ctx context.Context, in *eventMoveInput) (*eventOutput, error) {
			u := puser(principal(ctx))
			from, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			to, err := s.calendarFor(ctx, u, in.Body.To)
			if err != nil {
				return nil, err
			}
			o, _, err := s.pim.MoveObjectWith(ctx, u, from, in.URI, to, "", pim.Move{IfMatch: in.Body.ETag})
			if err != nil {
				return nil, err
			}
			e, err := pim.ReadEvent(o, to, "")
			return &eventOutput{Body: e}, err
		})

	register(s, huma.Operation{OperationID: "event-respond", Method: http.MethodPost, Path: "/pim/calendars/{id}/events/{uri}/respond", Tags: tags,
		Summary: "Answer an invitation: accept, decline or maybe"}, Browser,
		func(ctx context.Context, in *eventRespondInput) (*eventOutput, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			e, err := s.pim.Respond(ctx, u, c, in.URI, in.Body.ETag, in.Body.RecurrenceID, in.Body.PartStat)
			return &eventOutput{Body: e}, err
		})

	register(s, huma.Operation{OperationID: "calendar-import", Method: http.MethodPost, Path: "/pim/calendars/{id}/import", Tags: tags,
		Summary: "Add the events of an .ics file (the request body) to a calendar"}, Browser,
		func(ctx context.Context, in *icsImportInput) (*icsImportOutput, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(in.body, maxImport+1))
			if err != nil {
				return nil, err
			}
			if len(data) > maxImport {
				return nil, fault.New(413, "too_large", "Import at most 20 MB at a time")
			}
			res, err := s.pim.ImportICS(ctx, u, c, data)
			return &icsImportOutput{Body: res}, err
		})

	register(s, withBytes("The calendar", []string{"text/calendar"}, huma.Operation{OperationID: "calendar-export", Method: http.MethodGet, Path: "/pim/calendars/{id}/export", Tags: tags,
		Summary: "A calendar as one .ics file"}), Device,
		func(ctx context.Context, in *idPath) (*huma.StreamResponse, error) {
			u := puser(principal(ctx))
			c, err := s.calendarFor(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			data, err := s.pim.ExportICS(ctx, u, c)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "text/calendar; charset=utf-8")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", c.Name+".ics"))
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(data)
			}}, nil
		})

	register(s, huma.Operation{OperationID: "free-busy", Method: http.MethodPost, Path: "/pim/free-busy", Tags: tags,
		Summary: "When attendees are busy (people on this server; others are unknown)"}, Member,
		func(ctx context.Context, in *freeBusyInput) (*freeBusyOutput, error) {
			if !in.Body.To.After(in.Body.From) || in.Body.To.Sub(in.Body.From) > 62*24*time.Hour {
				return nil, fault.Invalid("range", "Ask for at most two months at a time")
			}
			out := &freeBusyOutput{}
			out.Body.Attendees = []AttendeeBusy{}
			for _, mail := range in.Body.Attendees {
				ab := AttendeeBusy{Email: mail, Busy: []pim.Busy{}}
				who, ok, err := s.pim.LocalUser(ctx, strings.TrimSpace(mail))
				if err != nil {
					return nil, err
				}
				if ok {
					busy, err := s.pim.FreeBusy(ctx, who, in.Body.From, in.Body.To)
					if err != nil {
						return nil, err
					}
					ab.Known, ab.Busy = true, busy
				}
				out.Body.Attendees = append(out.Body.Attendees, ab)
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "attendee-search", Method: http.MethodGet, Path: "/pim/attendees", Tags: tags,
		Summary: "People to invite: accounts here and your contacts, by name or address"}, Member,
		func(ctx context.Context, in *attendeeSearchInput) (*attendeeSearchOutput, error) {
			out := &attendeeSearchOutput{}
			out.Body.People = []Suggestion{}
			q := strings.TrimSpace(in.Q)
			if q == "" {
				return out, nil
			}
			me := principal(ctx).User
			rows, err := store.New(s.pool).SearchAttendees(ctx, store.SearchAttendeesParams{Q: q, Lim: 8})
			if err != nil {
				return nil, err
			}
			seen := map[string]bool{}
			for _, r := range rows {
				if r.ID == me.ID {
					continue
				}
				name := r.DisplayName
				if name == "" {
					name = r.Username
				}
				seen[strings.ToLower(r.Email)] = true
				out.Body.People = append(out.Body.People, Suggestion{Email: r.Email, Name: name, From: "user"})
			}
			cards, err := s.pim.Search(ctx, puser(principal(ctx)), pim.KindAddressBook, "", q, nil, 8)
			if err != nil {
				return nil, err
			}
			for _, o := range cards {
				parsed, err := pim.ParseVCards([]byte(o.Data))
				if err != nil || len(parsed) == 0 {
					continue
				}
				for _, mail := range parsed[0].Values("EMAIL") {
					if mail == "" || seen[strings.ToLower(mail)] {
						continue
					}
					seen[strings.ToLower(mail)] = true
					out.Body.People = append(out.Body.People, Suggestion{Email: mail, Name: o.Title, From: "contact"})
				}
			}
			return out, nil
		})
}
