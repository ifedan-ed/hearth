package bigbluebutton

// Several servers behind one address (docs/talk-meetings-plan.md, "Several
// BigBlueButton servers"). A load balancer such as Scalelite speaks the
// same API with one secret and passes each call on to the server that holds
// the meeting. Two answers differ. A join is redirected, signed anew, to
// that server under its own name, and a recording may be handed over only
// for a one-time token. Everything else is as with one server.
//
// A redirect decides where people are sent and where Hearth itself makes a
// request, so it is followed only to names the administrator listed
// (BIGBLUEBUTTON_JOIN_HOSTS), over https, to the join call and no further.
// With nothing listed no redirect is followed.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// errBusy: the balancer has no server free for a new meeting now.
var errBusy = errors.New("no BigBlueButton server is available")

// Busy says whether err is a balancer without a free server.
func Busy(err error) bool { return errors.Is(err, errBusy) }

// JoinHostError is a join sent on to a server whose name is not listed.
// Only the name is kept: the address is signed and would let whoever has
// it into the meeting.
type JoinHostError struct{ Host string }

func (e *JoinHostError) Error() string {
	return "BigBlueButton sends people to " + e.Host + ", which BIGBLUEBUTTON_JOIN_HOSTS does not list"
}

// hostName is a DNS name of at least two labels, a port allowed.
var hostName = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?::[1-9][0-9]{0,4})?$`)

// JoinHosts reads a list of the balancer's servers: names, or *.example.org
// for every name below one, separated by commas or spaces. A wildcard
// covers at least two labels, never a whole top-level domain.
func JoinHosts(list string) ([]string, error) {
	var out []string
	for _, h := range strings.FieldsFunc(strings.ToLower(list), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }) {
		name, wild := strings.CutPrefix(h, "*.")
		if len(name) > 253 || !hostName.MatchString(name) || wild && strings.Contains(name, ":") || net.ParseIP(name) != nil {
			return nil, errors.New("not a list of server names")
		}
		out = append(out, strings.TrimSuffix(h, ":443"))
	}
	return out, nil
}

// SetJoinHosts lists the servers people may be sent on to (JoinHosts).
// never is Hearth's own host name: a wildcard may cover it, a meeting
// server cannot be there, as its pages would receive Hearth's cookies.
func (c *Client) SetJoinHosts(hosts []string, never string) {
	c.joinHosts, c.never = hosts, strings.ToLower(strings.TrimSuffix(never, "."))
}

// listed says whether people may be sent on to host (a name, with its port
// unless that is 443).
func (c *Client) listed(host string) bool {
	if name, _, _ := strings.Cut(host, ":"); name == c.never {
		return false
	}
	return slices.ContainsFunc(c.joinHosts, func(h string) bool {
		if below, wild := strings.CutPrefix(h, "*"); wild {
			return strings.HasSuffix(host, below)
		}
		return host == h
	})
}

// follow answers a join that was redirected: it makes the join on the
// server named, and gives its answer and origin.
func (c *Client) follow(ctx context.Context, location, room string) (reply, string, error) {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.EscapedPath() != apiPath+"join" {
		return nil, "", errReply
	}
	host := strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	if !hostName.MatchString(host) {
		return nil, "", errReply
	}
	if "https://"+host == c.origin {
		return nil, "", errReply // round in a circle
	}
	if !c.listed(host) {
		return nil, "", &JoinHostError{Host: host}
	}
	if u.Query().Get("meetingID") != room {
		return nil, "", errReply
	}
	origin := "https://" + host
	raw, again, err := c.get(ctx, origin+apiPath+"join?"+u.RawQuery, 1<<20)
	if err != nil {
		return nil, "", err
	}
	if again != "" {
		return nil, "", errReply
	}
	r, err := parse("join", raw, "", room)
	return r, origin, err
}

// Checked is what a connection test found.
type Checked struct {
	// Host is the server behind a balancer on which a meeting opened, or
	// "" when the address is a BigBlueButton server itself.
	Host string
}

// Check is the connection test of Administration, Meetings. For one server
// it asks two things and changes nothing (Ping, and what answers there). A
// balancer names its servers only when somebody joins, so for one it also
// opens a room of a minute that nobody enters, joins it as a person would
// be sent, and ends it.
func (c *Client) Check(ctx context.Context) (Checked, error) {
	quick, cancel := context.WithTimeout(ctx, quickCheck)
	defer cancel()
	if err := c.Ping(quick); err != nil {
		return Checked{}, err
	}
	if !c.balancer(quick) {
		return Checked{}, ctx.Err()
	}
	var id [8]byte
	rand.Read(id[:])
	room := probeRoom + "-" + hex.EncodeToString(id[:])
	s, err := c.create(ctx, room, "Connection test", "", 2, false, time.Now().Add(time.Minute), 0)
	if err != nil {
		return Checked{}, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quickCheck)
		defer cancel()
		_, _ = c.call(ctx, "end", room, nil)
	}()
	link, err := c.JoinURL(ctx, s, hex.EncodeToString(id[:]), "Connection test", false)
	if err != nil {
		return Checked{}, err
	}
	u, err := url.Parse(link)
	if err != nil {
		return Checked{}, errReply
	}
	if "https://"+u.Host == c.origin {
		return Checked{}, nil
	}
	return Checked{Host: u.Host}, nil
}

// quickCheck bounds the questions every server answers at once.
const quickCheck = 4 * time.Second

// balancer says whether the address is a balancer: the API's own page of a
// BigBlueButton server gives its API's version, Scalelite's does not. One
// that redirects joins without being Scalelite is found out by the first
// join instead. Anything else there is no fault of a server that has just
// answered a signed call.
func (c *Client) balancer(ctx context.Context) bool {
	raw, _, err := c.get(ctx, c.origin+strings.TrimSuffix(apiPath, "/"), 1<<20)
	if err != nil {
		return false
	}
	var r struct {
		XMLName xml.Name `xml:"response"`
		Code    string   `xml:"returncode"`
		API     *string  `xml:"apiVersion"`
	}
	return xml.Unmarshal(raw, &r) == nil && r.Code == "SUCCESS" && r.API == nil
}

// protectedToken is Scalelite's one-time token for a recording.
var protectedToken = regexp.MustCompile(`^[0-9a-f]{64}$`)

// openProtected opens a recording that is handed over only for a token:
// getRecordings, which only the secret can call, gives an address with one;
// opening that gives a cookie for this recording's files alone. Neither is
// logged or kept.
func (c *Client) openProtected(ctx context.Context, id string) (*http.Response, error) {
	list, err := c.listRecordings(ctx, url.Values{"recordID": {id}, "state": {"published"}})
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		for _, f := range r.Formats {
			u, err := url.Parse(strings.TrimSpace(f.URL))
			if r.ID != id || f.Type != "video" || err != nil || u.EscapedPath() != "/recording/"+id+"/video" || !protectedToken.MatchString(u.Query().Get("token")) {
				continue
			}
			// On the configured server, whatever name the answer gives.
			res, err := c.file(ctx, "/recording/"+id+"/video?token="+u.Query().Get("token"), nil)
			if err != nil {
				return nil, err
			}
			res.Body.Close()
			for _, cookie := range res.Cookies() {
				if cookie.Name == "recording_video_"+id {
					return c.file(ctx, "/video/"+id+"/"+videoFile, cookie)
				}
			}
			return nil, errReply
		}
	}
	return nil, errReply
}

// duration is the length a room is made for: whole minutes, rounded up.
func duration(d time.Duration) string { return strconv.Itoa(int((d-1)/time.Minute + 1)) }
