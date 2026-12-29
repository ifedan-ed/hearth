package httpapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/bigbluebutton"
	"hearth/internal/conferenceapi"
	"hearth/internal/config"
	"hearth/internal/fault"
	"hearth/internal/meetingsettings"
)

// Administration, Meetings: each meeting service Hearth can use, whether
// it is set up, a connection test for the servers Hearth calls, and the
// settings of a service the deployment leaves off, which an admin can save
// here (internal/meetingsettings: the secrets sealed, never shown again;
// read at the next start, as the environment is). The deployment's
// settings (the encrypted settings file, then environment variables and
// secret files) win and are shown read-only, by name. No key, secret or
// signed address is ever in an answer.

// meetingService is one service as the page shows it.
type meetingService struct {
	ID string `json:"id" enum:"talk,plugnmeet,bigbluebutton,jitsi,zoom,google_meet,teams,webex"`
	// Kind: "server", a server Hearth calls with its own key (Talk's
	// LiveKit, plugNmeet, BigBlueButton, Jitsi Meet), which can be tested; "account",
	// a provider where each person connects their own account through
	// this server's app registration (Zoom, Google Meet, Teams, Webex).
	Kind string `json:"kind" enum:"server,account"`
	On   bool   `json:"on"`
	// Address is a server's address (no credential is part of it), when on.
	Address string `json:"address,omitempty"`
	// Public: the server is one anyone can open rooms on (Jitsi's own
	// meet.jit.si), where a room's name is all that keeps it.
	Public bool `json:"public,omitempty"`
	// People is how many active members have an account connected
	// through the current registration (account kind, when on).
	People int64 `json:"people,omitempty"`
	// Callback is the sign-in callback to register at the provider
	// (account kind), from PUBLIC_URL.
	Callback string `json:"callback,omitempty"`
	// Settings are the deployment's settings that turn the service on.
	Settings []string `json:"settings"`
	// Source: where the running settings came from, "env" (the
	// deployment's, read-only here) or "saved" (Administration's);
	// absent when the service is off.
	Source string `json:"source,omitempty" enum:"env,saved"`
	// Fields are the settings an admin can save for the service (none
	// for Talk, whose LiveKit is the deployment's); those ending in
	// _FILE are secrets.
	Fields []string `json:"fields"`
	// Saved is what an admin saved, the secrets by name only.
	Saved *meetingsettings.SavedSettings `json:"saved,omitempty"`
	// Restart: what is saved differs from what this server runs with,
	// which it reads when it starts.
	Restart bool `json:"restart,omitempty"`
}

type meetingSaveInput struct {
	Service string `path:"service" enum:"plugnmeet,bigbluebutton,jitsi,zoom,google_meet,teams,webex"`
	Body    struct {
		// Values: the settings to save by name; a secret left out or
		// empty keeps the saved one.
		Values map[string]string `json:"values"`
		// Remove names saved secrets to take away.
		Remove []string `json:"remove,omitempty" maxItems:"8"`
	}
}

type meetingServiceInput struct {
	Service string `path:"service" enum:"plugnmeet,bigbluebutton,jitsi,zoom,google_meet,teams,webex"`
}

type meetingServicesOutput struct {
	Body struct {
		Services []meetingService `json:"services"`
		// MeetingLimit is how long meetings may last for everyone without a
		// limit of their own or a group's, in minutes (-1: none;
		// internal/quota).
		MeetingLimit int64 `json:"meetingLimit"`
	}
}

type meetingTestInput struct {
	Service string `path:"service" enum:"talk,plugnmeet,bigbluebutton,jitsi"`
}

type meetingTestOutput struct {
	Body struct {
		OK     bool  `json:"ok"`
		Millis int64 `json:"millis"`
		// Problem is the kind of failure, never the server's words:
		// "timeout", "unreachable" (no connection, or the server
		// failing), "certificate" (its certificate is not trusted) or
		// "refused" (it refused the key or signature, or its answer is
		// not the service's). Of BigBlueButton servers behind a balancer:
		// "busy" (none is free) or "joinHost" (Host is not listed in
		// BIGBLUEBUTTON_JOIN_HOSTS).
		Problem string `json:"problem,omitempty" enum:"timeout,unreachable,certificate,refused,busy,joinHost"`
		// Host is the server behind a balancer that a meeting opened on.
		Host string `json:"host,omitempty"`
	}
}

var (
	errMeetingOff  = fault.New(404, "meeting_service_off", "This meeting service is not set up")
	errMeetingBusy = fault.New(429, "meeting_test_busy", "Tested a moment ago; try again in a few seconds")
)

// meetingTestEvery is how often one service may be tested (on this
// process), and meetingTestLimit how long a test may take: a server
// that does not answer within it is reported as a timeout.
const (
	meetingTestEvery = 5 * time.Second
	meetingTestLimit = 4 * time.Second
	// Behind a balancer a test room is opened, joined and ended.
	meetingRoomTestLimit = 15 * time.Second
)

// meetingTests spaces the tests of each service: a held-down button or a
// script cannot turn the page into a stream of calls to another server.
type meetingTests struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// take says whether service may be tested now, and marks it if so.
func (m *meetingTests) take(service string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last == nil {
		m.last = make(map[string]time.Time)
	}
	if t, ok := m.last[service]; ok && now.Sub(t) < meetingTestEvery {
		return false
	}
	m.last[service] = now
	return true
}

// meetingProblem names the kind of a failed test. Only the kind leaves
// the server: an error's text can carry an address with a signature.
func meetingProblem(err error) string {
	var (
		verify    *tls.CertificateVerificationError
		authority x509.UnknownAuthorityError
		host      x509.HostnameError
		invalid   x509.CertificateInvalidError
		network   net.Error
	)
	var unlisted *bigbluebutton.JoinHostError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &unlisted):
		return "joinHost"
	case bigbluebutton.Busy(err):
		return "busy"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &verify), errors.As(err, &authority), errors.As(err, &host), errors.As(err, &invalid):
		return "certificate"
	// An HTTP client's error (url.Error) is a net.Error: no answer came.
	case errors.As(err, &network), bigbluebutton.Unavailable(err):
		return "unreachable"
	}
	return "refused"
}

// meetingAccounts are the providers people connect their own accounts
// to, in the page's order.
var meetingAccounts = []conferenceapi.Provider{conferenceapi.Zoom, conferenceapi.GoogleMeet, conferenceapi.Teams, conferenceapi.Webex}

func (s *Server) registerAdminMeetings() {
	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-meetings-save", Method: http.MethodPut, Path: "/admin/meetings/{service}", Tags: tags,
		Summary: "Save a meeting service's settings (applies at the next start; the deployment's settings win)", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *meetingSaveInput) (*empty, error) {
			if s.savedMeetings == nil {
				return nil, errMeetingOff
			}
			return nil, s.savedMeetings.Save(ctx, s.cfg, actor(principal(ctx)), in.Service,
				meetingsettings.Change{Values: in.Body.Values, Remove: in.Body.Remove})
		})
	register(s, huma.Operation{OperationID: "admin-meetings-remove", Method: http.MethodDelete, Path: "/admin/meetings/{service}", Tags: tags,
		Summary: "Forget a meeting service's saved settings (applies at the next start)", DefaultStatus: 204}, AdminFresh,
		func(ctx context.Context, in *meetingServiceInput) (*empty, error) {
			if s.savedMeetings == nil {
				return nil, errMeetingOff
			}
			return nil, s.savedMeetings.Remove(ctx, actor(principal(ctx)), in.Service)
		})

	register(s, huma.Operation{OperationID: "admin-meetings", Method: http.MethodGet, Path: "/admin/meetings", Tags: tags,
		Summary: "The meeting services: set up or not, their addresses and connected accounts (no secrets)"}, Admin,
		func(ctx context.Context, _ *struct{}) (*meetingServicesOutput, error) {
			return s.meetingServices(ctx)
		})

	register(s, huma.Operation{OperationID: "admin-meetings-test", Method: http.MethodPost, Path: "/admin/meetings/{service}/test", Tags: tags,
		Summary: "Make one signed, read-only call to a meeting server and say how it went (BigBlueButton servers behind a balancer: also open, join and end a test room)"}, Admin,
		func(ctx context.Context, in *meetingTestInput) (*meetingTestOutput, error) {
			ping := s.meetingPing(in.Service)
			if ping == nil {
				return nil, errMeetingOff
			}
			if !s.meetingTests.take(in.Service, time.Now()) {
				return nil, errMeetingBusy
			}
			limit := meetingTestLimit
			if in.Service == "bigbluebutton" {
				limit = meetingRoomTestLimit
			}
			tctx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			start := time.Now()
			host, err := ping(tctx)
			out := &meetingTestOutput{}
			out.Body.Millis = time.Since(start).Milliseconds()
			out.Body.OK, out.Body.Problem, out.Body.Host = err == nil, meetingProblem(err), host
			s.log.InfoContext(ctx, "meeting service tested", "service", in.Service, "ok", out.Body.OK,
				"problem", out.Body.Problem, "ms", out.Body.Millis)
			return out, nil
		})
}

// meetingPing is the connection test of a server service that is set
// up; nil otherwise. It gives the server behind a balancer that answered,
// or that is not listed ("" when there is no balancer).
func (s *Server) meetingPing(service string) func(context.Context) (string, error) {
	plain := func(ping func(context.Context) error) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) { return "", ping(ctx) }
	}
	switch service {
	case "talk":
		if s.talk != nil && s.talk.CallsOn() {
			return plain(s.talk.PingCalls)
		}
	case "plugnmeet":
		if s.plugnmeet != nil {
			return plain(s.plugnmeet.Ping)
		}
	case "bigbluebutton":
		if s.bigbluebutton != nil {
			return func(ctx context.Context) (string, error) {
				found, err := s.bigbluebutton.Check(ctx)
				var unlisted *bigbluebutton.JoinHostError
				if errors.As(err, &unlisted) {
					return unlisted.Host, err
				}
				return found.Host, err
			}
		}
	case "jitsi":
		if s.jitsi != nil {
			return plain(s.jitsi.Ping)
		}
	}
	return nil
}

// meetingServices reads the services from the running configuration;
// the one query is the connected accounts' counts.
func (s *Server) meetingServices(ctx context.Context) (*meetingServicesOutput, error) {
	server := func(id string, on bool, address string) meetingService {
		m := meetingService{ID: id, Kind: "server", On: on, Settings: config.MeetingSettings[id]}
		if on {
			m.Address = address
		}
		return m
	}
	pnm, bbb := "", ""
	if s.plugnmeet != nil {
		pnm = s.plugnmeet.Origin()
	}
	if s.bigbluebutton != nil {
		bbb = s.bigbluebutton.Origin()
	}
	jitsiMeet := server("jitsi", s.jitsi != nil, "")
	if s.jitsi != nil {
		jitsiMeet.Address, jitsiMeet.Public = s.jitsi.Origin(), s.jitsi.Public()
	}
	list := []meetingService{
		server("talk", s.meetingPing("talk") != nil, s.cfg.Talk.Calls.URL),
		server("bigbluebutton", s.bigbluebutton != nil, bbb),
		jitsiMeet,
		server("plugnmeet", s.plugnmeet != nil, pnm),
	}

	var people map[conferenceapi.Provider]int64
	if s.conferences != nil {
		var err error
		if people, err = s.conferences.Connected(ctx); err != nil {
			return nil, err
		}
	}
	registered := make(map[conferenceapi.Provider]bool, len(s.cfg.Conferences))
	for _, reg := range s.cfg.Conferences {
		registered[reg.Provider] = s.conferences != nil
	}
	for _, p := range meetingAccounts {
		m := meetingService{ID: string(p), Kind: "account", On: registered[p], People: people[p],
			Settings: config.MeetingSettings[string(p)]}
		if s.cfg.PublicURL != nil {
			m.Callback = conferenceapi.CallbackURL(s.cfg.PublicURL, p)
		}
		list = append(list, m)
	}
	var saved map[string]meetingsettings.SavedSettings
	if s.savedMeetings != nil {
		var err error
		if saved, err = s.savedMeetings.List(ctx); err != nil {
			return nil, err
		}
	}
	for i := range list {
		m := &list[i]
		m.Source = s.cfg.MeetingSources[m.ID]
		if !m.On {
			m.Source = ""
		}
		m.Fields = config.SavedMeetingFields[m.ID]
		if m.Fields == nil {
			m.Fields = []string{}
		}
		row, ok := saved[m.ID]
		if ok {
			m.Saved = &row
		}
		running := s.cfg.MeetingSources[m.ID] == "saved"
		m.Restart = (ok && (!running || row.UpdatedAt.After(s.bootedAt))) || (!ok && running)
		if s.cfg.MeetingSources[m.ID] == "env" {
			m.Restart = false
		}
	}
	out := &meetingServicesOutput{}
	out.Body.Services = list
	var err error
	out.Body.MeetingLimit, err = s.users.SiteMeetingLimit(ctx)
	return out, err
}
