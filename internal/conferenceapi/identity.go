package conferenceapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
)

// ErrIdentity means the provider did not identify exactly one organiser.
var ErrIdentity = errors.New("conference organiser identity unavailable")

// Host identifies a delegated account. Email is only a display label. Google
// subjects are globally unique, so a change of Workspace domain or email has
// no bearing on the binding. Zoom and Teams also require the organisation.
type Host struct {
	Provider               Provider
	OrganizationID, UserID string
	Email                  string
}

func (Host) String() string   { return "conference organiser" }
func (Host) GoString() string { return "conference organiser" }

var (
	hostID = regexp.MustCompile(`^[a-zA-Z0-9_.~-]{1,255}$`)
	// Webex's people and organisation ids are base64 of a URI.
	webexHostID = regexp.MustCompile(`^[a-zA-Z0-9+/=_-]{1,255}$`)
)

func (h Host) valid() bool {
	if h.Provider == Webex {
		return webexHostID.MatchString(h.UserID) && webexHostID.MatchString(h.OrganizationID)
	}
	if !hostID.MatchString(h.UserID) {
		return false
	}
	switch h.Provider {
	case GoogleMeet:
		return h.OrganizationID == ""
	case Zoom, Teams:
		return hostID.MatchString(h.OrganizationID)
	}
	return false
}

// SameAccount protects existing meetings on reconnect or refresh. An empty
// or incomplete binding can never match, even another empty one.
func (h Host) SameAccount(other Host) bool {
	return h.valid() && h.Provider == other.Provider &&
		h.UserID == other.UserID && h.OrganizationID == other.OrganizationID
}

// Identity asks the provider directly using the same bearer token that will
// operate the meetings. Never infer the account from an unverified token,
// the browser's callback parameters or a login address.
func (c *Client) Identity(ctx context.Context, p Provider, token string) (Host, error) {
	const graph = "https://graph.microsoft.com/v1.0/"
	var target string
	switch p {
	case GoogleMeet:
		target = "https://openidconnect.googleapis.com/v1/userinfo"
	case Zoom:
		target = zoomAPI + "users/me"
	case Teams:
		target = graph + "me?$select=id,mail,userPrincipalName"
	case Webex:
		target = webexAPI + "people/me"
	default:
		return Host{}, ErrUnsupported
	}
	r, _, err := c.call(ctx, http.MethodGet, target, token, nil, http.StatusOK)
	if err != nil {
		return Host{}, err
	}
	h := Host{Provider: p}
	switch p {
	case GoogleMeet:
		h.UserID = r.text("sub")
		if string(r["email_verified"]) == "true" {
			h.Email = r.text("email")
		}
	case Zoom:
		if r["status"] != nil && r.text("status") != "active" {
			return Host{}, ErrForbidden
		}
		h.OrganizationID, h.UserID, h.Email = r.text("account_id"), r.text("id"), r.text("email")
	case Teams:
		h.UserID, h.Email = r.text("id"), r.text("mail")
		if h.Email == "" {
			h.Email = r.text("userPrincipalName")
		}
		if !hostID.MatchString(h.UserID) {
			return Host{}, ErrIdentity
		}
		// Delegated User.Read also permits the basic organisation ID.
		// A refresh token may be usable in more than one tenant.
		org, _, err := c.call(ctx, http.MethodGet, graph+"organization?$select=id", token, nil, http.StatusOK)
		if err != nil {
			return Host{}, err
		}
		var rows []json.RawMessage
		if json.Unmarshal(org["value"], &rows) != nil || len(rows) != 1 || org["@odata.nextLink"] != nil {
			return Host{}, ErrIdentity
		}
		row, err := decodeReply(rows[0])
		if err != nil {
			return Host{}, ErrIdentity
		}
		h.OrganizationID = row.text("id")
	case Webex:
		h.OrganizationID, h.UserID = r.text("orgId"), r.text("id")
		var emails []string
		if json.Unmarshal(r["emails"], &emails) == nil && len(emails) > 0 {
			h.Email = emails[0]
		}
	}
	if !h.valid() || strings.Contains(h.UserID, token) || strings.Contains(h.OrganizationID, token) {
		return Host{}, ErrIdentity
	}
	if len(h.Email) > 320 || strings.Contains(h.Email, token) {
		h.Email = ""
	}
	if h.Email != "" {
		if addr, err := mail.ParseAddress(h.Email); err != nil || addr.Address != h.Email {
			h.Email = ""
		}
	}
	return h, nil
}
