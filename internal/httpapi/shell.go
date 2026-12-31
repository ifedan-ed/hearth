package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/auth/session"
	"hearth/internal/changes"
	"hearth/internal/events"
	"hearth/internal/notifications"
	"hearth/internal/searchpage"
	"hearth/internal/talk"
	"hearth/internal/teams"
	"hearth/internal/telemetry"
	"hearth/internal/users"
)

// pingEvery keeps an idle stream from being cut by a proxy (Caddy's and
// most others' idle limits are a minute or more).
const pingEvery = 25 * time.Second

type searchInput struct {
	Q      string `query:"q" maxLength:"100"`
	Limit  int    `query:"limit" minimum:"1" maximum:"50" default:"8" doc:"The most people in one page"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The next page: the answer's next, as it was"`
}

type searchOutput struct {
	Body struct {
		People []users.Person `json:"people"`
		// Teams are one's own teams (a short list) on the first page only.
		Teams []teams.Team `json:"teams"`
		// Next asks for the people after this page (absent: the last).
		Next string `json:"next,omitempty"`
	}
}

// ClientError is one error report from the web app.
type ClientError struct {
	Message string `json:"message" maxLength:"1000"`
	Stack   string `json:"stack,omitempty" maxLength:"8000"`
	// Path is the page's path, without its query (which could hold anything).
	Path    string `json:"path,omitempty" maxLength:"300"`
	Release string `json:"release,omitempty" maxLength:"64"`
}

type clientErrorInput struct {
	Body ClientError
}

func (s *Server) registerShell() {
	register(s, huma.Operation{OperationID: "events", Method: http.MethodGet, Path: "/events", Tags: []string{"Live"},
		Summary: "The live event stream (server-sent events), one per tab",
		Responses: map[string]*huma.Response{"200": {Description: "text/event-stream: events named notification, session_ended, ping and others; data is JSON. With a sync token only files, mounts and ping, each with the data {}",
			Content: map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: huma.TypeString}}}}}}, BrowserOrSync,
		func(ctx context.Context, _ *empty) (*huma.StreamResponse, error) {
			p := principal(ctx)
			return &huma.StreamResponse{Body: func(hctx huma.Context) { s.stream(hctx, p) }}, nil
		})

	register(s, huma.Operation{OperationID: "search", Method: http.MethodGet, Path: "/search", Tags: []string{"Search"},
		Summary: "The top bar's search: people and teams (settings are found by the web app itself)"}, Browser,
		func(ctx context.Context, in *searchInput) (*searchOutput, error) {
			p := principal(ctx)
			out := &searchOutput{}
			out.Body.People, out.Body.Teams = []users.Person{}, []teams.Team{}
			q := strings.ToLower(strings.TrimSpace(in.Q))
			at, err := searchpage.At(in.Cursor)
			if q == "" || err != nil {
				return out, err
			}
			// Guests see no directory: only what they were let into.
			if p.User.Kind != users.KindGuest {
				people, next, more, err := s.users.SearchPeoplePage(ctx, q, in.Limit, at)
				if err != nil {
					return nil, err
				}
				out.Body.People, out.Body.Next = people, searchpage.Next(next, more)
			}
			if at > 0 {
				return out, nil
			}
			if s.switches.Off(ctx, "teams") {
				return out, nil
			}
			mine, err := s.teams.Mine(ctx, p.User.ID)
			if err != nil {
				return nil, err
			}
			for _, t := range mine {
				if strings.Contains(strings.ToLower(t.Name), q) {
					out.Body.Teams = append(out.Body.Teams, t)
				}
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "client-error", Method: http.MethodPost, Path: "/client-errors", Tags: []string{"Errors"},
		Summary: "An error in the web app, forwarded to the error tracker", MaxBodyBytes: 16 << 10, DefaultStatus: 202}, Public,
		func(ctx context.Context, in *clientErrorInput) (*empty, error) {
			if s.errors != nil {
				s.errors.Report(ctx, in.Body)
			}
			return &empty{}, nil
		})
}

// mountsEvent tells a sync device its mounts answer would differ
// (docs/sync-api.md 6.7).
const mountsEvent = "mounts"

// deviceStream is the event stream of a sync token: a files event when
// something the person can see changed, a mounts event when the mounts
// answer would differ (its tag looked at every few seconds, as an open
// wait looks), and pings, each with the data {}. It ends within 5 seconds
// of the device's end (R36), and when the request or the instance does.
func (s *Server) deviceStream(ctx context.Context, w io.Writer, rc *http.ResponseController, p *Principal) {
	send := func(name string) bool {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: {}\n\n", name); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil || rc.Flush() != nil {
		return
	}
	if p.SyncDevice == nil {
		// Without a session the stream's access admits only a sync
		// token, which always names its device; anything else ends here.
		return
	}
	d := *p.SyncDevice
	u := fuser(p)
	tag, err := s.feed.MountsTag(ctx, u)
	if err != nil {
		return
	}
	sub := s.hub.Subscribe(p.User.ID, "")
	defer s.hub.Unsubscribe(sub)
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	live := time.NewTicker(changes.LiveEvery)
	defer live.Stop()
	lastMounts := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			if ev.Type == events.Files && !send(events.Files) {
				return
			}
		case <-ping.C:
			if !send(events.Ping) {
				return
			}
		case <-live.C:
			if s.auth.SyncDeviceLive(ctx, d) != nil {
				return
			}
			if time.Since(lastMounts) < mountsLook {
				continue
			}
			lastMounts = time.Now()
			now, err := s.feed.MountsTag(ctx, u)
			if err == nil && now != tag {
				tag = now
				if !send(mountsEvent) {
					return
				}
			}
		}
	}
}

// mountsLook is how often a sync token's stream looks at the mounts' tag.
const mountsLook = 4 * time.Second

// beginEvents starts an answer that is an event stream.
func beginEvents(hctx huma.Context) (io.Writer, *http.ResponseController) {
	_, w := humago.Unwrap(hctx)
	rc := http.NewResponseController(w)
	// The stream outlives any write deadline the server sets for ordinary
	// requests.
	_ = rc.SetWriteDeadline(time.Time{})
	hctx.SetHeader("Content-Type", "text/event-stream")
	hctx.SetHeader("Cache-Control", "no-store")
	hctx.SetHeader("X-Accel-Buffering", "no")
	hctx.SetStatus(http.StatusOK)
	telemetry.Opened(hctx.Context(), "GET event stream")
	return w, rc
}

// stream writes one tab's events until the tab goes, the session ends, or
// the subscriber falls behind (the tab reconnects and reloads).
func (s *Server) stream(hctx huma.Context, p *Principal) {
	w, rc := beginEvents(hctx)

	// A sync device's token (no session) hears only what a sync client
	// acts on, as hints without content (docs/sync-api.md 3.3, 6.7, R36):
	// files, mounts and ping, each with the data {}. Nothing else, not
	// even a greeting.
	device := p.Session == nil
	if device {
		s.deviceStream(hctx.Context(), w, rc, p)
		return
	}
	sub := s.hub.Subscribe(p.User.ID, p.Session.ID)
	defer s.hub.Unsubscribe(sub)
	ctx := hctx.Context()
	send := func(ev events.Event) bool {
		data := ev.Data
		if len(data) == 0 {
			data = json.RawMessage("{}")
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// The tab learns the unread count it should show straight away, so a
	// reconnect after missed events puts the bell right.
	unread, err := s.notes.Unread(ctx, p.User.ID, s.hiddenKinds(ctx, p.Session)...)
	if err != nil {
		return
	}
	hi := map[string]any{"unread": unread}
	// Admins also learn whether the virus scanner is out (the banner);
	// later changes come as events.Scanner.
	if s.scannerDown(p) {
		hi["scannerDown"] = true
	}
	hello, _ := json.Marshal(hi)
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil || !send(events.Event{Type: "hello", Data: hello}) {
		return
	}
	// While the stream is open the person counts as online in Talk
	// (talk.Stream: renewed at each ping, ended with the stream).
	var presence *talk.Stream
	if s.talk != nil {
		presence = s.talk.StreamOpened(ctx, p.User.ID)
		defer presence.Close()
	}
	// Talk's events of chats the app cannot read are left out.
	heard := func(events.Event) bool { return true }
	if s.talk != nil && leavesBetween(p, hctx.Header("X-Hearth-Talk")) {
		heard = s.talkHeard(ctx, p.User.ID)
	}
	// A call that began ringing while a browser's stream was down rings now.
	if s.talk != nil && !p.Session.App {
		for _, ev := range s.talk.Ringing(ctx, p.User.ID) {
			if !send(ev) {
				return
			}
		}
	}
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.C:
			if ok && ev.Type == events.Talk && !heard(ev) {
				continue
			}
			if ok && p.Session.App && (ev.Type == events.Notification || ev.Type == events.Notifications) {
				if ev, ok = s.bellForApp(ctx, p.Session, ev); !ok {
					continue
				}
			}
			if !ok || !send(ev) || ev.Type == events.SessionEnded {
				return
			}
		case <-tick.C:
			// A session that ran out, or ended with the app session it
			// came from, is announced to nobody: its stream stops here.
			if alive, err := s.auth.Sessions().Alive(ctx, p.Session.ID); err == nil && !alive {
				return
			}
			if !send(events.Event{Type: events.Ping}) {
				return
			}
			if presence != nil {
				presence.Beat(ctx)
			}
		}
	}
}

// talkHeard says of a Talk event whether it is about anything but an
// Encrypted chat between servers. Which chats of the person's those are is
// read again when one of their chats changes, as it does before anything
// else is said of a new one.
func (s *Server) talkHeard(ctx context.Context, user int64) func(events.Event) bool {
	left, err := s.talk.Between(ctx, user)
	return func(ev events.Event) bool {
		var about struct {
			T    string `json:"t"`
			Room int64  `json:"room"`
		}
		if json.Unmarshal(ev.Data, &about) != nil || about.Room == 0 {
			return true
		}
		if about.T == "room" || err != nil {
			left, err = s.talk.Between(ctx, user)
		}
		return !left[about.Room]
	}
}

// bellForApp is an event of the bell as a native app's stream has it: one
// of a kind the app does not show (hiddenKinds) is left out (false), and
// the count is of what it shows.
func (s *Server) bellForApp(ctx context.Context, sess *session.Session, ev events.Event) (events.Event, bool) {
	hidden := s.hiddenKinds(ctx, sess)
	if len(hidden) == 0 {
		return ev, true
	}
	if ev.Type == events.Notification {
		var n notifications.Notification
		return ev, json.Unmarshal(ev.Data, &n) != nil || !slices.Contains(hidden, n.Kind)
	}
	var c notifications.Change
	if json.Unmarshal(ev.Data, &c) != nil {
		return ev, true
	}
	unread, err := s.notes.Unread(ctx, sess.UserID, hidden...)
	if err != nil {
		return ev, true
	}
	c.Unread = unread
	if data, err := json.Marshal(c); err == nil {
		ev.Data = data
	}
	return ev, true
}
