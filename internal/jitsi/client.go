// Package jitsi holds meetings on one administrator-configured Jitsi Meet
// server. Hearth keeps the invitation and decides who may join; Jitsi has
// no API to open or close a room, so each meeting revision gets its own
// unguessable room name, and on a server with token authentication (an
// app id and secret) each admitted person gets a short-lived token of
// their own, signed for that room alone, the host as moderator.
package jitsi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/netguard"
)

// Client is one server: its origin and, with token authentication, the
// app id and secret that sign people's tokens.
type Client struct {
	origin, host, appID, secret, connection string
	http                                    *http.Client
}

// New takes the administrator's HTTPS origin (no path) and, both or
// neither, the server's app id and secret for token authentication.
func New(origin, appID, secret string) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(origin, "?#%\\") || strings.HasSuffix(u.Host, ":") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || (appID == "") != (secret == "") ||
		strings.ContainsAny(appID, " \t\r\n") || (secret != "" && len(secret) < 32) {
		return nil, errors.New("invalid Jitsi configuration")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid Jitsi port")
		}
	}
	host := strings.ToLower(u.Host)
	origin = "https://" + strings.TrimSuffix(host, ":443")
	// A server or app replaced by another never inherits earlier
	// invitations: they name the connection they were made on.
	key := sha256.Sum256([]byte("jitsi\x00" + origin + "\x00" + appID))
	return &Client{
		origin: origin, host: strings.ToLower(u.Hostname()), appID: appID, secret: secret,
		connection: hex.EncodeToString(key[:]),
		http: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				DialContext: netguard.Dialer(10 * time.Second).DialContext,
				Proxy:       http.ProxyFromEnvironment, ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second,
				TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 32 << 10,
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			},
		},
	}, nil
}

// WithHTTP replaces the client making Ping's request (tests: a stand-in
// server's own client, trusting its certificate).
func (c *Client) WithHTTP(h *http.Client) *Client {
	h.CheckRedirect = c.http.CheckRedirect
	c.http = h
	return c
}

// Do not include the secret when formatting a client for diagnostics.
func (*Client) String() string   { return "Jitsi" }
func (*Client) GoString() string { return "Jitsi" }

// Origin is the server's HTTPS origin: no credential is part of it.
func (c *Client) Origin() string { return c.origin }

// ConnectionID pins the server (and app) on an invitation.
func (c *Client) ConnectionID() string { return c.connection }

// Tokens says whether the server takes signed tokens (an app id and
// secret are set); without them a room's name is all that keeps it.
func (c *Client) Tokens() bool { return c.secret != "" }

// Public says whether this is Jitsi's own public meet.jit.si.
func (c *Client) Public() bool { return c.host == "meet.jit.si" }

// NewRoomID is an unguessable room for one meeting revision: 128 random
// bits as 32 hexadecimal digits. The invitation token never goes to Jitsi.
func NewRoomID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// roomPrefix makes a room's name read as Hearth's in Jitsi's own lists.
const roomPrefix = "hearth-"

// validRoom accepts NewRoomID's form only.
func validRoom(room string) bool {
	if len(room) != 32 || strings.ToLower(room) != room {
		return false
	}
	_, err := hex.DecodeString(room)
	return err == nil
}

// tokenLife bounds a join token: it is used once, to enter the room, so a
// token copied from a removed person's address is useless soon after.
const tokenLife = 5 * time.Minute

// claims are those Jitsi's token authentication (prosody's token module)
// reads: the app as issuer, "jitsi" as audience, the server as subject,
// the one room, and the person with whether they moderate.
type claims struct {
	jwt.RegisteredClaims
	Room    string       `json:"room"`
	Context tokenContext `json:"context"`
}

type tokenContext struct {
	User tokenUser `json:"user"`
}

type tokenUser struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Moderator bool   `json:"moderator"`
}

func label(s string, max int) bool {
	return len(s) <= 4*max && utf8.ValidString(s) && strings.TrimSpace(s) != "" &&
		utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0
}

// JoinURL is one person's way into a room: the room's address and, with
// token authentication, their own token. user is an opaque participant id
// scoped to the room. The caller redirects at once and never logs or
// saves the URL.
func (c *Client) JoinURL(room, user, name string, host bool, now time.Time) (string, error) {
	if !validRoom(room) || user == "" || !label(name, 255) {
		return "", errors.New("invalid Jitsi admission")
	}
	link := c.origin + "/" + roomPrefix + room
	if !c.Tokens() {
		// The display name goes in the address's fragment, which the
		// browser keeps to itself: Jitsi's page reads it from there.
		value, err := json.Marshal(name)
		if err != nil {
			return "", err
		}
		return link + "#userInfo.displayName=" + url.PathEscape(string(value)), nil
	}
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: c.appID, Audience: jwt.ClaimStrings{"jitsi"}, Subject: c.host,
			NotBefore: jwt.NewNumericDate(now.Add(-10 * time.Second)), ExpiresAt: jwt.NewNumericDate(now.Add(tokenLife)),
		},
		Room:    roomPrefix + room,
		Context: tokenContext{User: tokenUser{ID: user, Name: name, Moderator: host}},
	})
	signed, err := t.SignedString([]byte(c.secret))
	if err != nil {
		return "", err
	}
	return link + "?jwt=" + signed, nil
}

// Ping makes one read-only request, the server's page, and fails when the
// server cannot be reached, its certificate is not trusted or it does not
// answer 200. Administration, Meetings' connection test.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+"/", nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return errors.New("jitsi: the server answered HTTP " + strconv.Itoa(res.StatusCode))
	}
	return nil
}
