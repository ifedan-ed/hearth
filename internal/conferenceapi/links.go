package conferenceapi

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

var (
	spaceName   = regexp.MustCompile(`^spaces/[A-Za-z0-9_-]{1,256}$`)
	meetCode    = regexp.MustCompile(`^[a-z]+-[a-z]+-[a-z]+$`)
	zoomHost    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)?zoom\.us$`)
	graphOpaque = regexp.MustCompile(`^[A-Za-z0-9_@:.+/=-]+$`)
	teamsThread = regexp.MustCompile(`^/l/meetup-join/19:meeting_[a-zA-Z0-9_+=-]+@thread\.(v2|skype)/[0-9]+$`)
	teamsShort  = regexp.MustCompile(`^/meet/[0-9]+$`)
	passcode    = regexp.MustCompile(`^[a-zA-Z0-9_~.+-]+={0,2}$`)
	webexHost   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)\.webex\.com$`)
	webexSeries = regexp.MustCompile(`^[0-9a-f]{32}$`)
	webexMTID   = regexp.MustCompile(`^m[0-9a-f]{32}$`)
)

// webexID is a Webex meeting series' id: 32 hexadecimal digits. An
// occurrence's id (with an _I_ suffix) is refused: Hearth schedules and
// moves single meetings only.
func webexID(id string) bool { return webexSeries.MatchString(id) }

// Meeting codes are aliases for a lookup. Mutations need resource names.
func isSpaceName(id string) bool {
	return spaceName.MatchString(id) && !meetCode.MatchString(strings.TrimPrefix(id, "spaces/"))
}

// Graph IDs can contain ordinary base64 characters or a Teams thread ID.
// Always escape the complete opaque ID once, as a single path segment.
func graphID(id string) bool {
	if len(id) > 2048 || strings.Contains(id, "://") || strings.Trim(id, "/") == "" || !graphOpaque.MatchString(id) {
		return false
	}
	for part := range strings.SplitSeq(id, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func guestMeeting(p Provider, token, id, link string) (Meeting, error) {
	// A malformed reply must never reflect a grant into durable metadata.
	if strings.Contains(id, token) {
		return Meeting{}, ErrAmbiguous
	}
	m := Meeting{ID: id}
	if !ValidJoinURL(p, id, link) || strings.Contains(link, token) {
		return m, ErrAmbiguous
	}
	decoded, err := url.QueryUnescape(link)
	if err != nil || strings.Contains(decoded, token) {
		return m, ErrAmbiguous
	}
	m.JoinURL = link
	return m, nil
}

// ValidJoinURL checks a provider-returned guest URL before storage or reuse.
// In particular no Zoom start path, host token, or extra credential can be
// carried as a query parameter.
func ValidJoinURL(p Provider, id, link string) bool {
	if len(link) > 4096 || strings.ContainsAny(link, "\\# \t\r\n") || !strings.HasPrefix(link, "https://") {
		return false
	}
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.ForceQuery {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for _, values := range q {
		if len(values) != 1 || values[0] == "" {
			return false
		}
	}
	switch p {
	case GoogleMeet:
		code := strings.TrimPrefix(link, "https://meet.google.com/")
		return isSpaceName(id) && len(code) <= 128 && meetCode.MatchString(code)
	case Zoom:
		return zoomID(id) && zoomHost.MatchString(u.Host) && u.EscapedPath() == "/j/"+id &&
			(len(q) == 0 || (len(q) == 1 && passcode.MatchString(q.Get("pwd"))))
	case Teams:
		if !graphID(id) || u.Host != "teams.microsoft.com" || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
			return false
		}
		if teamsShort.MatchString(u.Path) {
			return len(q) == 1 && passcode.MatchString(q.Get("p"))
		}
		if !teamsThread.MatchString(u.Path) {
			return false
		}
		var context struct{ Tid, Oid string }
		return len(q) == 0 || (len(q) == 1 && json.Unmarshal([]byte(q.Get("context")), &context) == nil &&
			context.Tid != "" && context.Oid != "")
	case Webex:
		// https://<site>.webex.com/<site>/j.php?MTID=m<32 hex>: the
		// meeting's own page on its site, which asks guests for their
		// name and lets them in through the lobby. Nothing else.
		site, ok := strings.CutSuffix(u.Host, ".webex.com")
		return webexID(id) && ok && webexHost.MatchString(u.Host) && u.EscapedPath() == "/"+site+"/j.php" &&
			len(q) == 1 && webexMTID.MatchString(q.Get("MTID"))
	}
	return false
}
