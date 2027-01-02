package httpapi

// Calendars, address books and subscriptions as the web app manages them
// (internal/pim does the work and the checks). What is inside them, events,
// tasks and contacts, has its own operations beside these.

import (
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/apps"
	"hearth/internal/pim"
)

// puser is the principal as the calendar store sees them.
func puser(p *Principal) pim.User { return pim.UserOf(p.User) }

type collectionsInput struct {
	Kind string `query:"kind" enum:"calendar,addressbook,subscription," doc:"Only this kind; empty for all"`
}

type collectionsOutput struct {
	Body struct {
		Collections []pim.Collection `json:"collections"`
	}
}

type collectionOutput struct{ Body pim.Collection }

// collectionBody is a new collection or a change to one. A change that
// leaves a field out keeps what the collection has: a page or an app
// sends only what it knows of.
type collectionBody struct {
	Kind        string   `json:"kind,omitempty" enum:"calendar,addressbook,subscription" doc:"On create only"`
	URI         string   `json:"uri,omitempty" maxLength:"100" doc:"On create only; made from the name when empty"`
	Name        string   `json:"name" maxLength:"200"`
	Description *string  `json:"description,omitempty" maxLength:"2000"`
	Color       *string  `json:"color,omitempty" maxLength:"9"`
	Order       *int32   `json:"order,omitempty"`
	TimeZone    *string  `json:"timeZone,omitempty" maxLength:"64"`
	Components  []string `json:"components,omitempty" maxItems:"3"`
	SourceURL   *string  `json:"sourceUrl,omitempty" maxLength:"2000" doc:"Subscriptions: the calendar's web address"`
	Refresh     *int32   `json:"refreshSeconds,omitempty" doc:"Subscriptions: how often to fetch it"`
	Hidden      *bool    `json:"hidden,omitempty" doc:"Leave it out of your views"`
}

// over is the collection the body asks for, with c's own values for what
// it leaves out (none for a new one).
func (b collectionBody) over(c pim.Collection) pim.NewCollection {
	n := pim.NewCollection{Kind: b.Kind, URI: b.URI, Name: b.Name, Description: sent(b.Description, c.Description), Color: sent(b.Color, c.Color),
		Order: sent(b.Order, c.Order), TimeZone: sent(b.TimeZone, c.TimeZone), Components: b.Components,
		SourceURL: sent(b.SourceURL, c.SourceURL), Refresh: sent(b.Refresh, c.Refresh)}
	if n.Components == nil {
		n.Components = c.Components
	}
	return n
}

// sent is a change's value for a field, or the one there was when the
// change leaves it out.
func sent[T any](v *T, was T) T {
	if v == nil {
		return was
	}
	return *v
}

type collectionUpcomingOutput struct{ Body pim.Upcoming }

type collectionCreateInput struct{ Body collectionBody }

type collectionUpdateInput struct {
	ID   int64 `path:"id"`
	Body collectionBody
}

type pimSharesOutput struct {
	Body struct {
		Shares []pim.CollectionShare `json:"shares"`
	}
}

type pimShareInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Type     string `json:"type" enum:"user,group,team"`
		WithID   int64  `json:"withId"`
		Writable bool   `json:"writable"`
	}
}

type pimShareOutput struct{ Body pim.CollectionShare }

type pimShareDeleteInput struct {
	ID      int64 `path:"id"`
	ShareID int64 `path:"share"`
}

type publishInput struct {
	ID   int64 `path:"id"`
	Body struct {
		On bool `json:"on"`
	}
}

type publishOutput struct {
	Body struct {
		// URL is the public page; ICS the feed address (webcal works too).
		URL string `json:"url"`
		ICS string `json:"ics"`
	}
}

type timeZoneBody struct {
	TimeZone string `json:"timeZone" maxLength:"64" doc:"IANA name, e.g. Europe/Berlin; empty for none"`
}

type timeZoneOutput struct{ Body timeZoneBody }

type timeZoneInput struct{ Body timeZoneBody }

// collectionOff is the refusal for a collection whose app is switched off
// (internal/appswitch): calendars, task lists and address books share
// their addresses, so each is judged by what it is. nil: it is on. A
// calendar that says no components takes events and tasks.
func (s *Server) collectionOff(ctx context.Context, c pim.Collection) error {
	return s.switches.Refuse(ctx, apps.OfCollection(c.Kind == pim.KindAddressBook, len(c.Components) == 0 || c.Has(pim.CompEvent)))
}

// collectionOn is collectionOff for a collection by its id. It reads the
// collection only while some app is off; one the person cannot see is the
// handler's to refuse.
func (s *Server) collectionOn(ctx context.Context, id int64) error {
	if len(s.switches.All(ctx)) == 0 {
		return nil
	}
	c, err := s.pim.Collection(ctx, puser(principal(ctx)), id)
	if err != nil {
		return err
	}
	return s.collectionOff(ctx, c)
}

func (s *Server) registerPIM() {
	tags := []string{"Calendars and contacts"}
	register(s, huma.Operation{OperationID: "pim-collections", Method: http.MethodGet, Path: "/pim/collections", Tags: tags,
		Summary: "Your calendars, address books and subscriptions, and those shared with you"}, Device,
		func(ctx context.Context, in *collectionsInput) (*collectionsOutput, error) {
			list, err := s.pim.Collections(ctx, puser(principal(ctx)), in.Kind)
			list = slices.DeleteFunc(list, func(c pim.Collection) bool { return s.collectionOff(ctx, c) != nil })
			out := &collectionsOutput{}
			out.Body.Collections = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "pim-collection-create", Method: http.MethodPost, Path: "/pim/collections", Tags: tags,
		Summary: "Make a calendar, address book or subscription", DefaultStatus: 201}, Member,
		func(ctx context.Context, in *collectionCreateInput) (*collectionOutput, error) {
			n := in.Body.over(pim.Collection{})
			if err := s.collectionOff(ctx, pim.Collection{Kind: n.Kind, Components: n.Components}); err != nil {
				return nil, err
			}
			c, err := s.pim.CreateCollection(ctx, puser(principal(ctx)), n)
			return &collectionOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "pim-collection", Method: http.MethodGet, Path: "/pim/collections/{id}", Tags: tags,
		Summary: "One collection"}, Device,
		func(ctx context.Context, in *idPath) (*collectionOutput, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			c, err := s.pim.Collection(ctx, puser(principal(ctx)), in.ID)
			return &collectionOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "pim-collection-update", Method: http.MethodPatch, Path: "/pim/collections/{id}", Tags: tags,
		Summary: "Change a collection (for everyone if yours; how you see it if shared with you); what is left out stays"}, Browser,
		func(ctx context.Context, in *collectionUpdateInput) (*collectionOutput, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			u := puser(principal(ctx))
			was, err := s.pim.Collection(ctx, u, in.ID)
			if err != nil {
				return nil, err
			}
			c, err := s.pim.UpdateCollection(ctx, u, in.ID, in.Body.over(was), sent(in.Body.Hidden, was.Hidden))
			return &collectionOutput{Body: c}, err
		})

	register(s, huma.Operation{OperationID: "pim-collection-bookings", Method: http.MethodGet, Path: "/pim/collections/{id}/bookings", Tags: tags,
		Summary: "How many upcoming bookings and meetings deleting a calendar would cancel"}, Browser,
		func(ctx context.Context, in *idPath) (*collectionUpcomingOutput, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			n, err := s.pim.Upcoming(ctx, puser(principal(ctx)), in.ID)
			return &collectionUpcomingOutput{Body: n}, err
		})

	register(s, huma.Operation{OperationID: "pim-collection-delete", Method: http.MethodDelete, Path: "/pim/collections/{id}", Tags: tags,
		Summary: "Delete a collection and everything in it, cancelling its upcoming bookings and meetings (or leave one shared with you)"}, Browser,
		func(ctx context.Context, in *idPath) (*empty, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			return &empty{}, s.pim.DeleteCollection(ctx, puser(principal(ctx)), in.ID)
		})

	register(s, huma.Operation{OperationID: "pim-shares", Method: http.MethodGet, Path: "/pim/collections/{id}/shares", Tags: tags,
		Summary: "Who a collection is shared with"}, Member,
		func(ctx context.Context, in *idPath) (*pimSharesOutput, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			list, err := s.pim.Shares(ctx, puser(principal(ctx)), in.ID)
			out := &pimSharesOutput{}
			out.Body.Shares = list
			return out, err
		})

	register(s, huma.Operation{OperationID: "pim-share", Method: http.MethodPost, Path: "/pim/collections/{id}/shares", Tags: tags,
		Summary: "Share a collection with a person, group or team, or change their access"}, Member,
		func(ctx context.Context, in *pimShareInput) (*pimShareOutput, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			sh, err := s.pim.ShareWith(ctx, puser(principal(ctx)), in.ID, in.Body.Type, in.Body.WithID, in.Body.Writable)
			return &pimShareOutput{Body: sh}, err
		})

	register(s, huma.Operation{OperationID: "pim-unshare", Method: http.MethodDelete, Path: "/pim/collections/{id}/shares/{share}", Tags: tags,
		Summary: "Stop sharing a collection with someone"}, Member,
		func(ctx context.Context, in *pimShareDeleteInput) (*empty, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			return &empty{}, s.pim.Unshare(ctx, puser(principal(ctx)), in.ID, in.ShareID)
		})

	register(s, huma.Operation{OperationID: "pim-publish", Method: http.MethodPost, Path: "/pim/collections/{id}/publish", Tags: tags,
		Summary: "Give a calendar a public read-only address, or take it away"}, Member,
		func(ctx context.Context, in *publishInput) (*publishOutput, error) {
			if err := s.collectionOn(ctx, in.ID); err != nil {
				return nil, err
			}
			tok, err := s.pim.Publish(ctx, puser(principal(ctx)), in.ID, in.Body.On)
			out := &publishOutput{}
			if err == nil && tok != "" {
				out.Body.URL = s.cfg.Origin() + "/p/calendar/" + tok
				out.Body.ICS = s.cfg.Origin() + "/p/calendar/" + tok + ".ics"
			}
			return out, err
		})

	register(s, huma.Operation{OperationID: "me-timezone", Method: http.MethodGet, Path: "/me/timezone", Tags: tags,
		Summary: "Your time zone"}, Device,
		func(ctx context.Context, _ *empty) (*timeZoneOutput, error) {
			return &timeZoneOutput{Body: timeZoneBody{TimeZone: principal(ctx).User.Timezone}}, nil
		})

	register(s, huma.Operation{OperationID: "me-timezone-set", Method: http.MethodPut, Path: "/me/timezone", Tags: tags,
		Summary: "Set your time zone (calendar views, all-day events, reminders)"}, Browser,
		func(ctx context.Context, in *timeZoneInput) (*timeZoneOutput, error) {
			err := s.pim.SetTimeZone(ctx, puser(principal(ctx)), in.Body.TimeZone)
			return &timeZoneOutput{Body: in.Body}, err
		})
}
