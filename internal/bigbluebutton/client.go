// Package bigbluebutton opens meetings on one administrator-configured
// BigBlueButton server. Hearth retains the invitation and decides who may
// join. The browser receives only its own temporary client session.
package bigbluebutton

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"hearth/internal/netguard"
)

// Client shares connections and concurrent room starts. Each participant
// has a separate admission request, including people arriving together.
type Client struct {
	origin, secret, connection string
	http                       *http.Client
	starts                     singleflight.Group
	// recorder: SetRecorder.
	recorder bool
	// joinHosts and never: SetJoinHosts.
	joinHosts []string
	never     string
}

// New takes an HTTPS origin and the server's shared API secret.
func New(origin, secret string) (*Client, error) {
	return NewWithRoots(origin, secret, nil)
}

// NewWithRoots confines trust in a private CA to this provider.
func NewWithRoots(origin, secret string, roots *x509.CertPool) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(origin, "?#%\\") || strings.HasSuffix(u.Host, ":") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || !label(secret, 1024) {
		return nil, errors.New("invalid BigBlueButton configuration")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid BigBlueButton port")
		}
	}
	if roots != nil {
		roots = roots.Clone()
	}
	origin = "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	key := sha256.Sum256([]byte("bigbluebutton\x00" + origin))
	hc := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:       netguard.Dialer(10 * time.Second).DialContext,
			ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second,
			TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		},
	}
	return &Client{origin: origin, secret: secret, connection: hex.EncodeToString(key[:]), http: hc}, nil
}

// ConnectionID survives a secret rotation on this server.
func (c *Client) ConnectionID() string { return c.connection }

// Do not include the shared secret when formatting a client for diagnostics.
func (*Client) String() string   { return "BigBlueButton" }
func (*Client) GoString() string { return "BigBlueButton" }

// Session identifies one incarnation of a room. A newly created meeting
// can exist before its first participant arrives. Only a provider lookup
// can report that it is already running.
type Session struct {
	RoomID, ID string
	CreateTime int64
	Running    bool
	connection string
}

func label(s string, max int) bool {
	return len(s) <= 4*max && utf8.ValidString(s) && strings.TrimSpace(s) != "" &&
		utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0
}

// BigBlueButton limits room titles to 2–64 characters. Keep the full
// calendar title in Hearth and shorten only the provider's display copy.
func meetingTitle(title string) string {
	runes := []rune(strings.TrimSpace(title))
	if len(runes) < 2 {
		return "Meeting"
	}
	return string(runes[:min(len(runes), 64)])
}

// Hearth names rooms and people with opaque identifiers, never an
// invitation's token. BigBlueButton accepts ASCII letters, digits, dash and underscore.
func identifier(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func (c *Client) session(room string, r reply) (Session, error) {
	created, err := strconv.ParseInt(r["createTime"], 10, 64)
	if err != nil || created <= 0 || r["meetingID"] != room || !identifier(r["internalMeetingID"]) {
		return Session{}, errReply
	}
	return Session{RoomID: room, ID: r["internalMeetingID"], CreateTime: created,
		Running: r["running"] == "true", connection: c.connection}, nil
}

// Lookup returns the session and whether the room exists. A refused or
// ambiguous lookup must never be treated as permission to create a room.
func (c *Client) Lookup(ctx context.Context, room string) (Session, bool, error) {
	r, err := c.call(ctx, "getMeetingInfo", room, nil)
	if errors.Is(err, errMissing) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	if r["running"] != "true" && r["running"] != "false" {
		return Session{}, false, errReply
	}
	s, err := c.session(room, r)
	if err != nil {
		return Session{}, false, err
	}
	forced := r["hasBeenForciblyEnded"]
	if forced != "" && forced != "true" && forced != "false" {
		return Session{}, false, errReply
	}
	var ended int64
	if r["endTime"] != "" {
		ended, err = strconv.ParseInt(r["endTime"], 10, 64)
		if err != nil || ended < 0 {
			return Session{}, false, errReply
		}
	}
	if forced == "true" || ended != 0 {
		if s.Running {
			return Session{}, false, errClosing
		}
		return Session{}, false, nil
	}
	return s, true, nil
}

// Active uses the small status response when no session identity is needed.
func (c *Client) Active(ctx context.Context, room string) (bool, error) {
	r, err := c.call(ctx, "isMeetingRunning", room, nil)
	if errors.Is(err, errMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if r["running"] != "true" && r["running"] != "false" {
		return false, errReply
	}
	return r["running"] == "true", nil
}

// EnsureRoom is called after authorizing a visit to an immutable room
// revision. A cancelled leader lets the remaining callers try a new lookup.
// leave is where the client sends people who leave or whose meeting ends
// ("": the server's own page). longest is how long a meeting made now may
// last (0: until expiresAt).
func (c *Client) EnsureRoom(ctx context.Context, room, title, leave string, limit int, record bool, expiresAt time.Time, longest time.Duration) (Session, error) {
	if !identifier(room) || len(title) > 8192 || !utf8.ValidString(title) || strings.IndexFunc(title, unicode.IsControl) >= 0 ||
		limit < 1 || limit > 1<<31-1 || !expiresAt.After(time.Now()) {
		return Session{}, errors.New("invalid BigBlueButton meeting")
	}
	// Said in the client all through the meeting, before anything records.
	if record {
		title = "May be recorded: " + strings.TrimSpace(title)
	}
	title = meetingTitle(title)
	ctx, cancel := context.WithDeadline(ctx, expiresAt)
	defer cancel()
	start := func() (any, error) {
		s, found, err := c.Lookup(ctx, room)
		if err != nil || found {
			return s, err
		}
		return c.create(ctx, room, title, leave, limit, record, expiresAt, longest)
	}
	for retry := false; ; retry = true {
		if err := ctx.Err(); err != nil {
			return Session{}, err
		}
		select {
		case <-ctx.Done():
			return Session{}, ctx.Err()
		case result := <-c.starts.DoChan(room, start):
			if err := ctx.Err(); err != nil {
				return Session{}, err
			}
			if !retry && (result.Err == context.Canceled || result.Err == context.DeadlineExceeded) {
				continue
			}
			if result.Err != nil {
				return Session{}, result.Err
			}
			return result.Val.(Session), nil
		}
	}
}

func (c *Client) create(ctx context.Context, room, title, leave string, limit int, record bool, expiresAt time.Time, longest time.Duration) (Session, error) {
	remaining := time.Until(expiresAt)
	if remaining <= 0 {
		return Session{}, context.DeadlineExceeded
	}
	if longest > 0 {
		remaining = min(remaining, longest)
	}
	// With recording allowed nothing records until a moderator starts it;
	// the client then tells everyone, those who join later too.
	// Hearth's lobby is the only wait: whoever has a join from Hearth was
	// let in there, so the provider must not hold them a second time.
	// Nobody else can join, as only Hearth can sign one.
	// Only the provider's browser session crosses origins. The browser
	// cannot present the cookie from Hearth's server-side join request.
	q := url.Values{
		"name": {title}, "maxParticipants": {strconv.Itoa(limit)},
		"duration":    {duration(remaining)},
		"guestPolicy": {"ALWAYS_ACCEPT"}, "allowRequestsWithoutSession": {"true"},
		"record": {strconv.FormatBool(record)}, "allowStartStopRecording": {strconv.FormatBool(record)},
		"autoStartRecording": {"false"}, "notifyRecordingIsOn": {strconv.FormatBool(record)},
	}
	if leave != "" {
		q.Set("logoutURL", leave)
	}
	r, err := c.call(ctx, "create", room, q)
	if err == nil {
		return c.session(room, r)
	}
	// A lost reply can follow an accepted create. Never blindly repeat it.
	if ctx.Err() == nil && errors.Is(err, errUnavailable) {
		if s, found, check := c.Lookup(ctx, room); check == nil && found {
			return s, nil
		}
	}
	return Session{}, err
}

// JoinURL exchanges an authorized visit for the browser session of this
// exact meeting. The caller derives host from server-side grants, rechecks
// authorization after this call and redirects without logging or saving it.
func (c *Client) JoinURL(ctx context.Context, s Session, user, name string, host bool) (string, error) {
	if s.connection != c.connection || !identifier(s.ID) || s.CreateTime <= 0 || !identifier(user) || !label(name, 255) {
		return "", errors.New("invalid BigBlueButton admission")
	}
	q := url.Values{
		"userID": {user}, "fullName": {name}, "redirect": {"false"},
		"createTime": {strconv.FormatInt(s.CreateTime, 10)},
	}
	if host {
		q.Set("role", "MODERATOR")
	} else {
		// Not a guest: a room made before the policy above would still
		// hold a guest for a moderator.
		q.Set("role", "VIEWER")
	}
	r, origin, err := c.join(ctx, s.RoomID, q)
	if err != nil {
		return "", err
	}
	token := r["session_token"]
	if r["meeting_id"] != s.ID || !identifier(token) || token == c.secret {
		return "", errReply
	}
	// Rebuild the URL from a fixed client route and the session token.
	// Do not forward an API URL, extra parameters or a redirect target.
	for _, path := range []string{"/html5client/join", "/html5client/", "/client/BigBlueButton.html"} {
		target := origin + path + "?sessionToken=" + token
		if r["url"] == target {
			return target, nil
		}
	}
	return "", errReply
}

// End is for a retired room that Hearth will never reopen. BigBlueButton
// acknowledges the request before disconnecting users. A still-open room
// needs another check by the caller's cleanup worker.
func (c *Client) End(ctx context.Context, room string) error {
	_, err := c.call(ctx, "end", room, nil)
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil && !errors.Is(err, errUnavailable) {
		return err
	}
	if _, exists, check := c.Lookup(ctx, room); check != nil {
		return check
	} else if !exists {
		return nil
	}
	return errClosing
}

// probeRoom is a meeting id Hearth never gives a meeting (its rooms are 32
// hexadecimal digits). Asking whether it runs is a signed, read-only call.
const probeRoom = "hearth-connection-test"

// Ping makes one signed, read-only call (isMeetingRunning on a meeting
// that never exists): it fails when the server cannot be reached or
// refuses the checksum. The first part of the connection test (Check).
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.Active(ctx, probeRoom)
	return err
}

// Origin is the server's HTTPS origin: no credential is part of it.
func (c *Client) Origin() string { return c.origin }

// Unavailable says whether err is the server not answering (no
// connection, or a 5xx), as opposed to a refusal or a reply Hearth
// does not accept.
func Unavailable(err error) bool { return errors.Is(err, errUnavailable) }
