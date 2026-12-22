package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/conferenceapi"
	"hearth/internal/conferenceauth"
)

const (
	meetingSettingsPath = "/settings/meetings?result="
	meetingFailed       = meetingSettingsPath + "failed"
)

type meetingConnectionsOutput struct {
	Body struct {
		Scheduling                bool   `json:"scheduling"`
		BigBlueButton             bool   `json:"bigbluebutton"`
		BigBlueButtonConnectionID string `json:"bigbluebuttonConnectionId,omitempty"`
		// Jitsi: the configured Jitsi Meet server can hold meetings;
		// JitsiConnectionID pins it on a choice, as BigBlueButton's.
		Jitsi             bool                        `json:"jitsi"`
		JitsiConnectionID string                      `json:"jitsiConnectionId,omitempty"`
		Available         []conferenceapi.Provider    `json:"available"`
		Connections       []conferenceauth.Connection `json:"connections"`
	}
}

type meetingProviderInput struct {
	Provider string `path:"provider"`
}

type meetingDisconnectInput struct {
	Provider string `path:"provider"`
	ID       string `path:"id"`
}

type meetingStartOutput struct {
	Body struct {
		URL string `json:"url" doc:"Open the provider in the same browser."`
	}
}

type meetingReplyKey struct{}

// meetingReply is private to the callback. Keep only the fields needed to
// redeem a single consent, never provider messages or a return destination.
type meetingReply struct {
	state, code string
	cancelled   bool
}

func (meetingReply) String() string   { return "meeting provider reply" }
func (meetingReply) GoString() string { return "meeting provider reply" }

// takeMeetingReply runs outside the request logger and router. A HEAD
// routed to a GET handler must never spend a sign-in. Ambiguous replies
// cannot select a code by the order of query parameters.
func takeMeetingReply(r *http.Request) *http.Request {
	raw := r.URL.RawQuery
	r.URL.RawQuery, r.URL.ForceQuery = "", false
	r.RequestURI = r.URL.EscapedPath()
	if r.Method != http.MethodGet || len(raw) > 32<<10 {
		return r
	}
	q, err := url.ParseQuery(raw)
	if err != nil || len(q["state"]) != 1 || len(q.Get("state")) != 43 {
		return r
	}
	reply := meetingReply{state: q.Get("state")}
	switch {
	case len(q["code"]) == 1 && !q.Has("error") && len(q.Get("code")) <= 16<<10:
		reply.code = q.Get("code")
	case !q.Has("code") && len(q["error"]) == 1 && q.Get("error") == "access_denied":
		reply.cancelled = true
	}
	return r.WithContext(context.WithValue(r.Context(), meetingReplyKey{}, reply))
}

// meetingSettings stays available for local removal if the administrator
// disables every provider. This path never needs an OAuth client.
func (s *Server) meetingSettings() conferenceauth.Settings {
	if s.conferences == nil {
		return conferenceauth.DisabledSettings(s.pool)
	}
	return s.conferences
}

func (s *Server) registerMeetingConnections() {
	const root = "/meeting-connections"
	tags := []string{"Meetings"}
	browser := Member
	browser.cookieOnly = true
	register(s, huma.Operation{
		OperationID: "meeting-connections", Method: http.MethodGet, Path: root,
		Tags: tags, Summary: "List my meeting accounts and the available providers",
	}, browser, func(ctx context.Context, _ *empty) (*meetingConnectionsOutput, error) {
		rows, err := s.meetingSettings().List(ctx, principal(ctx).User.ID)
		if err != nil {
			return nil, err
		}
		out := &meetingConnectionsOutput{}
		out.Body.Connections = rows
		out.Body.Scheduling = s.talk != nil
		if s.talk != nil {
			out.Body.BigBlueButtonConnectionID = s.talk.BigBlueButtonConnectionID()
			out.Body.BigBlueButton = out.Body.BigBlueButtonConnectionID != ""
			out.Body.JitsiConnectionID = s.talk.JitsiConnectionID()
			out.Body.Jitsi = out.Body.JitsiConnectionID != ""
		}
		out.Body.Available = make([]conferenceapi.Provider, 0, len(s.cfg.Conferences))
		if s.conferences != nil {
			for _, reg := range s.cfg.Conferences {
				out.Body.Available = append(out.Body.Available, reg.Provider)
			}
		}
		return out, nil
	})
	register(s, huma.Operation{
		OperationID: "meeting-connection-start", Method: http.MethodPost, Path: root + "/{provider}/start",
		Tags: tags, Summary: "Start connecting my meeting account",
	}, browser, func(ctx context.Context, in *meetingProviderInput) (*meetingStartOutput, error) {
		if s.conferences == nil {
			return nil, conferenceauth.ErrUnavailable
		}
		link, err := s.conferences.Begin(ctx, principal(ctx).Session, conferenceapi.Provider(in.Provider))
		if err != nil {
			return nil, err
		}
		out := &meetingStartOutput{}
		out.Body.URL = link
		return out, nil
	})
	register(s, huma.Operation{
		OperationID: "meeting-connection-disconnect", Method: http.MethodDelete, Path: root + "/{provider}/{id}",
		Tags: tags, Summary: "Remove my saved meeting credentials from Hearth",
	}, browser, func(ctx context.Context, in *meetingDisconnectInput) (*empty, error) {
		return nil, s.meetingSettings().Disconnect(ctx, principal(ctx).User.ID, conferenceapi.Provider(in.Provider), in.ID)
	})

	// A browser may return after its session ended. In every case the
	// next location is a fixed settings page without a code or state.
	callback := browser
	callback.name = "meeting-callback"
	callback.deniedLocation = meetingFailed
	register(s, huma.Operation{
		OperationID: "meeting-connection-callback", Method: http.MethodGet, Path: root + "/{provider}/callback",
		Tags: tags, Summary: "Return from the meeting provider in the initiating browser",
		DefaultStatus: http.StatusSeeOther,
	}, callback, func(ctx context.Context, in *meetingProviderInput) (*ssoRedirect, error) {
		reply, ok := ctx.Value(meetingReplyKey{}).(meetingReply)
		if !ok || s.conferences == nil {
			return seeOther(meetingFailed), nil
		}
		session, provider := principal(ctx).Session, conferenceapi.Provider(in.Provider)
		if reply.code == "" {
			if err := s.conferences.Cancel(ctx, session, provider, reply.state); err == nil && reply.cancelled {
				return seeOther(meetingSettingsPath + "cancelled"), nil
			}
			return seeOther(meetingFailed), nil
		}
		if _, err := s.conferences.Finish(ctx, session, provider, reply.state, reply.code); err != nil {
			return seeOther(meetingFailed), nil
		}
		return seeOther(meetingSettingsPath + "connected"), nil
	})
}
