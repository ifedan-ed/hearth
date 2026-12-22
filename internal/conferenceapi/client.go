// Package conferenceapi schedules standalone meetings with delegated OAuth
// grants. Hearth owns the calendar and all invitations. Callers must bind each
// meeting to the original organiser and grant before invoking this client.
package conferenceapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Provider selects a fixed public API and its guest link policy.
type Provider string

const (
	GoogleMeet Provider = "google_meet"
	Zoom       Provider = "zoom"
	Teams      Provider = "teams"
	// Webex is Cisco Webex Meetings, through each person's own account
	// (an OAuth integration registered by the installation).
	Webex Provider = "webex"

	meetAPI  = "https://meet.googleapis.com/v2/"
	zoomAPI  = "https://api.zoom.us/v2/"
	teamsAPI = "https://graph.microsoft.com/v1.0/me/onlineMeetings/"
	webexAPI = "https://webexapis.com/v1/"
)

// Scopes returns the delegated meeting permissions. The grant handler adds
// the identity and offline access permissions required by its sign-in flow.
func Scopes(p Provider) []string {
	switch p {
	case GoogleMeet:
		return []string{"https://www.googleapis.com/auth/meetings.space.created"}
	case Zoom:
		return []string{"meeting:write:meeting", "meeting:update:meeting", "meeting:delete:meeting"}
	case Teams:
		return []string{"OnlineMeetings.ReadWrite"}
	case Webex:
		return []string{"meeting:schedules_write", "meeting:schedules_read"}
	}
	return nil
}

// Schedule contains the public title and times of one occurrence. ExternalID
// is required on Teams creation. Persist it before dispatch and reuse it on
// reconciliation with the same tenant and organiser.
type Schedule struct {
	Title, ExternalID string
	StartsAt, EndsAt  time.Time
}

// Meeting holds the provider resource ID and guest link. Only Teams
// createOrGet can return Existing. Never log or publish a partial result.
type Meeting struct {
	ID, JoinURL string
	Existing    bool
}

// Guest links can include a passcode.
func (Meeting) String() string   { return "conference meeting" }
func (Meeting) GoString() string { return "conference meeting" }

// Create dispatches once. On ErrAmbiguous the provider may already have a
// meeting. A validated ID can be returned for reconciliation even if the
// guest link is unusable. Never retry a Zoom or Meet create blindly.
func (c *Client) Create(ctx context.Context, p Provider, token string, s Schedule) (Meeting, error) {
	switch p {
	case GoogleMeet:
		// Meet has no scheduled start or title. Guests must ask to enter.
		body := map[string]any{"config": map[string]string{"accessType": "RESTRICTED"}}
		r, _, err := c.call(ctx, http.MethodPost, meetAPI+"spaces", token, body, http.StatusOK)
		if err != nil {
			return Meeting{}, err
		}
		id := r.text("name")
		if !isSpaceName(id) {
			return Meeting{}, ErrAmbiguous
		}
		link := r.text("meetingUri")
		if r["meetingCode"] != nil && link != "https://meet.google.com/"+r.text("meetingCode") {
			link = ""
		}
		return guestMeeting(p, token, id, link)
	case Zoom:
		return c.zoom(ctx, token, "", s)
	case Teams:
		return c.teams(ctx, token, "", s)
	case Webex:
		return c.webex(ctx, token, "", s)
	default:
		return Meeting{}, ErrUnsupported
	}
}

// Update moves a scheduled Zoom, Teams or Webex meeting. Zoom responds with no
// content, so retain its previous guest link on success. A Meet space has
// no schedule to update.
func (c *Client) Update(ctx context.Context, p Provider, token, id string, s Schedule) (Meeting, error) {
	switch p {
	case Zoom:
		if !zoomID(id) {
			return Meeting{}, ErrInvalid
		}
		return c.zoom(ctx, token, id, s)
	case Teams:
		if !graphID(id) {
			return Meeting{}, ErrInvalid
		}
		return c.teams(ctx, token, id, s)
	case Webex:
		if !webexID(id) {
			return Meeting{}, ErrInvalid
		}
		return c.webex(ctx, token, id, s)
	default:
		return Meeting{}, ErrUnsupported
	}
}

// Delete cancels one standalone scheduled meeting. An unrecognised ID
// or inaccessible meeting is reported to the caller for reconciliation.
func (c *Client) Delete(ctx context.Context, p Provider, token, id string) error {
	var target string
	switch p {
	case Zoom:
		if !zoomID(id) {
			return ErrInvalid
		}
		target = zoomAPI + "meetings/" + id
	case Teams:
		if !graphID(id) {
			return ErrInvalid
		}
		target = teamsAPI + url.PathEscape(id)
	case Webex:
		if !webexID(id) {
			return ErrInvalid
		}
		target = webexAPI + "meetings/" + id
	default:
		return ErrUnsupported
	}
	_, _, err := c.call(ctx, http.MethodDelete, target, token, nil, http.StatusNoContent)
	return err
}

// EndActiveConference ends the current Google Meet call. The space and its
// guest URL remain valid. Pass the case-sensitive spaces/{id} resource name.
func (c *Client) EndActiveConference(ctx context.Context, token, name string) error {
	if !isSpaceName(name) {
		return ErrInvalid
	}
	r, _, err := c.call(ctx, http.MethodPost, meetAPI+name+":endActiveConference", token, nil, http.StatusOK)
	if len(r) != 0 {
		return ErrAmbiguous
	}
	return err
}

// The provider gets a short display copy. Hearth retains the original title.
// ValidTitle is the API's title restriction, applied before scheduling
// as well as when an asynchronous worker sends the request.
func ValidTitle(title string) bool {
	return len(title) <= 8192 && utf8.ValidString(title) && strings.IndexFunc(title, unicode.IsControl) < 0
}

// ZoomWindow checks the time at the precision accepted by Zoom.
func ZoomWindow(start, end, now time.Time) bool {
	return start.UTC().Truncate(time.Second).After(now) && end.After(start) && end.Sub(start) <= 24*time.Hour
}

func (s Schedule) displayTitle() (string, error) {
	if s.StartsAt.IsZero() || !s.EndsAt.After(s.StartsAt) ||
		s.StartsAt.UTC().Year() < 1 || s.EndsAt.UTC().Year() > 9999 ||
		!ValidTitle(s.Title) {
		return "", ErrInvalid
	}
	runes := []rune(strings.TrimSpace(s.Title))
	if len(runes) == 0 {
		return "Meeting", nil
	}
	return string(runes[:min(200, len(runes))]), nil
}

// Zoom silently substitutes the current time on past creates and can ignore
// past updates. Validate the start at the precision sent over the wire.
func (c *Client) zoom(ctx context.Context, token, id string, s Schedule) (Meeting, error) {
	title, err := s.displayTitle()
	start := s.StartsAt.UTC().Truncate(time.Second)
	duration := s.EndsAt.Sub(s.StartsAt)
	if err != nil || !ZoomWindow(s.StartsAt, s.EndsAt, time.Now()) {
		return Meeting{}, ErrInvalid
	}
	body := map[string]any{
		"topic": title, "start_time": start.Format(time.RFC3339),
		"timezone": "UTC", "duration": int((duration-1)/time.Minute + 1),
	}
	if id != "" {
		_, _, err := c.call(ctx, http.MethodPatch, zoomAPI+"meetings/"+id, token, body, http.StatusNoContent)
		if err != nil {
			return Meeting{}, err
		}
		return Meeting{ID: id}, nil
	}
	body["type"] = 2
	body["settings"] = map[string]any{
		"use_pmi": false, "waiting_room": true, "join_before_host": false, "auto_recording": "none",
	}
	r, _, err := c.call(ctx, http.MethodPost, zoomAPI+"users/me/meetings", token, body, http.StatusCreated)
	if err != nil {
		return Meeting{}, err
	}
	// Zoom's decimal int64 ID is distinct from its UUID. Never pass it
	// through float64, including on the way to persistent storage.
	id = string(r["id"])
	// Never bind a personal room or a recurring series to one occurrence.
	var settings struct {
		Personal bool `json:"use_pmi"`
	}
	if !zoomID(id) || r.text("pmi") == id || string(r["pmi"]) == id ||
		(r["type"] != nil && string(r["type"]) != "2") ||
		(r["settings"] != nil && json.Unmarshal(r["settings"], &settings) != nil) || settings.Personal {
		return Meeting{}, ErrAmbiguous
	}
	link := r.text("join_url")
	if link == r.text("start_url") {
		link = ""
	}
	return guestMeeting(Zoom, token, id, link)
}

func zoomID(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func (c *Client) teams(ctx context.Context, token, id string, s Schedule) (Meeting, error) {
	title, err := s.displayTitle()
	if err != nil {
		return Meeting{}, err
	}
	body := map[string]any{
		"subject": title, "startDateTime": s.StartsAt.UTC(), "endDateTime": s.EndsAt.UTC(),
	}
	method, target := http.MethodPatch, teamsAPI+url.PathEscape(id)
	statuses := []int{http.StatusOK}
	if id == "" {
		if len(s.ExternalID) > 256 || strings.TrimSpace(s.ExternalID) == "" ||
			!utf8.ValidString(s.ExternalID) || strings.IndexFunc(s.ExternalID, unicode.IsControl) >= 0 {
			return Meeting{}, ErrInvalid
		}
		body["externalId"] = s.ExternalID
		method, target = http.MethodPost, teamsAPI+"createOrGet"
		statuses = append(statuses, http.StatusCreated)
	}
	r, status, err := c.call(ctx, method, target, token, body, statuses...)
	if err != nil {
		return Meeting{}, err
	}
	remote := r.text("id")
	if !graphID(remote) || (id != "" && id != remote) ||
		(s.ExternalID != "" && r["externalId"] != nil && s.ExternalID != r.text("externalId")) {
		return Meeting{}, ErrAmbiguous
	}
	m, err := guestMeeting(Teams, token, remote, r.text("joinWebUrl"))
	m.Existing = id == "" && status == http.StatusOK
	return m, err
}

// WebexWindow checks a time Webex accepts for a scheduled meeting: a
// future start, to the second, and at most 24 hours.
func WebexWindow(start, end, now time.Time) bool {
	return ZoomWindow(start, end, now)
}

// webexTitle is Webex's limit on a meeting's title, in characters.
const webexTitle = 128

// webex schedules (id "") or moves one single Webex meeting, never a
// series: no recurrence is sent. Webex answers both with the meeting,
// whose webLink is the guest link. Joining before the host, automatic
// recording and anyone acting as co-host are off.
// https://developer.webex.com/docs/api/v1/meetings
func (c *Client) webex(ctx context.Context, token, id string, s Schedule) (Meeting, error) {
	title, err := s.displayTitle()
	if err != nil || !WebexWindow(s.StartsAt, s.EndsAt, time.Now()) {
		return Meeting{}, ErrInvalid
	}
	if runes := []rune(title); len(runes) > webexTitle {
		title = string(runes[:webexTitle])
	}
	body := map[string]any{
		"title": title, "timezone": "UTC",
		"start": s.StartsAt.UTC().Truncate(time.Second).Format(time.RFC3339),
		"end":   s.EndsAt.UTC().Truncate(time.Second).Format(time.RFC3339),
	}
	method, target := http.MethodPatch, webexAPI+"meetings/"+id
	if id == "" {
		method, target = http.MethodPost, webexAPI+"meetings"
		body["enabledAutoRecordMeeting"] = false
		body["enabledJoinBeforeHost"] = false
		body["allowAnyUserToBeCoHost"] = false
	}
	r, _, err := c.call(ctx, method, target, token, body, http.StatusOK)
	if err != nil {
		return Meeting{}, err
	}
	remote := r.text("id")
	// A recurring series or one of its occurrences is never bound to
	// one Hearth occurrence.
	if !webexID(remote) || (id != "" && id != remote) || r["recurrence"] != nil ||
		(r["meetingType"] != nil && r.text("meetingType") != "meetingSeries") {
		return Meeting{}, ErrAmbiguous
	}
	return guestMeeting(Webex, token, remote, r.text("webLink"))
}
