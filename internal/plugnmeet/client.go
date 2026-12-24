// Package plugnmeet creates temporary sessions and issues short-lived links
// for the full plugNmeet web client. Hearth keeps the permanent invitation.
package plugnmeet

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"hearth/internal/netguard"
)

// Client signs requests to one administrator-configured server. It is
// shared across requests so simultaneous joins can share room creation.
type Client struct {
	origin, key, secret string
	http                *http.Client
	// files downloads recordings: the same transport, bounded by the
	// caller's context instead of the API's ten seconds.
	files  *http.Client
	starts singleflight.Group
}

// New takes the administrator's HTTPS origin, never a guest-supplied URL.
func New(origin, key, secret string) (*Client, error) {
	return NewWithRoots(origin, key, secret, nil)
}

// NewWithRoots confines a private CA bundle to this provider's API.
// Browser clients still need to trust the provider's HTTPS certificate.
func NewWithRoots(origin, key, secret string, roots *x509.CertPool) (*Client, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.EscapedPath() != "/" && u.EscapedPath() != "") || strings.ContainsAny(origin, "?#") ||
		strings.HasSuffix(u.Host, ":") || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") ||
		strings.TrimSpace(secret) == "" {
		return nil, errors.New("invalid plugNmeet configuration")
	}
	if u.Port() != "" {
		if n, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid plugNmeet port")
		}
	}
	hc := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	if roots != nil {
		hc.Transport = &http.Transport{
			DialContext: netguard.Dialer(10 * time.Second).DialContext,
			Proxy:       http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
			IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots.Clone()},
		}
	}
	files := &http.Client{Transport: hc.Transport, CheckRedirect: hc.CheckRedirect}
	return &Client{
		origin: "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443"), key: key, secret: secret,
		http: hc, files: files,
	}, nil
}

// object holds an outgoing JSON object. No response map or raw metadata
// leaves this package.
type object = map[string]any

// reply reads only the fields needed for one operation. Numeric status
// codes and is_running occur in the protocol alongside JSON enum names
// and booleans. Participant lists and meeting metadata are never decoded.
type reply struct {
	Status bool            `json:"status"`
	Token  string          `json:"token"`
	Active *bool           `json:"is_active"`
	Code   json.RawMessage `json:"status_code"`
	Room   struct {
		Info struct {
			ID      string          `json:"room_id"`
			SID     string          `json:"sid"`
			Running json.RawMessage `json:"is_running"`
		} `json:"room_info"`
	} `json:"room"`
	// Result lists recordings (recording/fetch) without their metadata.
	Result struct {
		Recordings []Recorded `json:"recordings_list"`
	} `json:"result"`
}

// post signs the exact bytes sent and bounds the response, even on errors.
func (c *Client) post(ctx context.Context, action string, body object) (reply, error) {
	return c.call(ctx, "room/"+action, body)
}

// call is post for any of the API's groups ("room/create", "recording/fetch").
func (c *Client) call(ctx context.Context, action string, body object) (reply, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return reply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+"/auth/"+action, bytes.NewReader(b))
	if err != nil {
		return reply{}, err
	}
	mac := hmac.New(sha256.New, []byte(c.secret))
	mac.Write(b)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("API-KEY", c.key)
	req.Header.Set("HASH-SIGNATURE", hex.EncodeToString(mac.Sum(nil)))
	res, err := c.http.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer res.Body.Close()
	var out reply
	const maxReply = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReply+1))
	if err != nil || res.StatusCode != http.StatusOK || len(raw) > maxReply || json.Unmarshal(raw, &out) != nil {
		return reply{}, errors.New("plugNmeet refused " + action)
	}
	if !out.Status {
		if c := string(out.Code); c == `"NOT_FOUND"` || c == "3" {
			return reply{}, errNotFound
		}
		return reply{}, errors.New("plugNmeet refused " + action)
	}
	return out, nil
}

// errNotFound is the provider's answer for nothing to list or delete
// (StatusCode NOT_FOUND): an empty list, or a recording already gone.
var errNotFound = errors.New("plugNmeet found nothing")

// Preset selects the room controls the organiser approved.
type Preset string

const (
	Meeting   Preset = "meeting"
	Classroom Preset = "classroom"
	Webinar   Preset = "webinar"
	Private   Preset = "private"
)

func checkRoom(id, title string, preset Preset, limit int, recorder bool) error {
	switch preset {
	case Meeting, Classroom, Webinar, Private:
	default:
		return errors.New("unknown meeting preset")
	}
	if id == "" || title == "" || limit < 1 || (preset == Private && recorder) {
		return errors.New("invalid meeting settings")
	}
	return nil
}

// mayBeRecorded begins the title of a room whose organiser allows recording.
const mayBeRecorded = "May be recorded: "

// Create is for a new session only. The caller supplies its participant cap
// and whether a recorder is available and permitted for this session.
func (c *Client) Create(ctx context.Context, id, title string, preset Preset, limit int, recorder bool) error {
	if err := checkRoom(id, title, preset, limit, recorder); err != nil {
		return err
	}
	private, webinar := preset == Private, preset == Webinar
	moderated := webinar || preset == Classroom
	features := object{
		"allow_webcams": true, "mute_on_start": moderated, "allow_screen_share": true,
		"admin_only_webcams": webinar, "allow_view_other_webcams": true,
		"allow_view_other_users_list": !webinar, "allow_virtual_bg": true,
		// Also disable analytics on the server. Protocol v1.6.3 can
		// replace false with its default when merging scalar fields.
		"allow_raise_hand": true, "enable_analytics": moderated,
		// Hearth already checks the Meeting lobby before issuing each link.
		// A provider lobby would require a second admission for every guest.
		"waiting_room_features": object{"is_active": preset != Meeting},
		"recording_features": object{
			"is_allow": recorder, "is_allow_cloud": recorder, "is_allow_local": false,
			"enable_auto_cloud_recording": false,
		},
		"chat_features":                  object{"is_allow": true, "is_allow_file_upload": !private && !webinar},
		"whiteboard_features":            object{"is_allow": true},
		"shared_note_pad_features":       object{"is_allow": !private && !webinar},
		"polls_features":                 object{"is_allow": !private},
		"external_media_player_features": object{"is_allow": !private},
		"display_external_link_features": object{"is_allow": !private},
		"breakout_room_features": object{
			"is_allow": !private && !webinar, "allowed_number_rooms": 8,
			"allow_return_to_main_room": true, "allow_self_select": false,
		},
		"end_to_end_encryption_features": object{
			"is_enabled": private, "enabled_self_insert_encryption_key": private,
			"included_chat_messages": private, "included_whiteboard": private,
		},
		// The provider enables these integrations by default. No Hearth
		// preset grants access to external streams, dial-in or meeting AI.
		"external_broadcasting_features": object{"is_allow": false},
		"ingress_features":               object{"is_allow": false},
		"sip_dial_in_features":           object{"is_allow": false},
		"insights_features":              object{"is_allow": false},
	}
	// The provider's client says that a recording runs only in a message
	// that goes away, and never to someone joining later. The title stays
	// on screen for everyone; the notice comes first, so a long title cut
	// on a phone still shows it.
	if recorder {
		title = mayBeRecorded + title
	}
	_, err := c.post(ctx, "create", object{
		"room_id": id, "max_participants": limit,
		"metadata": object{
			"room_title": title, "room_features": features,
			"default_lock_settings": object{
				"lock_microphone": webinar, "lock_screen_sharing": moderated,
				"lock_whiteboard": moderated, "lock_shared_notepad": moderated,
			},
		},
	})
	return err
}

// joinURL is private so only Service.Join can grant moderator rights.
// The caller redirects immediately and never logs or persists the URL.
func (c *Client) joinURL(ctx context.Context, room, user, name string, moderator bool) (string, error) {
	if room == "" || user == "" || name == "" {
		return "", errors.New("missing meeting or participant")
	}
	result, err := c.post(ctx, "getJoinToken", object{
		"room_id":   room,
		"user_info": object{"user_id": user, "name": name, "is_admin": moderator, "user_metadata": object{}},
	})
	if err != nil {
		return "", err
	}
	if result.Token == "" {
		return "", errors.New("missing plugNmeet join token")
	}
	return c.origin + "/?access_token=" + url.QueryEscape(result.Token), nil
}

// tellModerators shows a short notice, with a sound, to the moderators in
// a running room (the API's room/broadcastToRoom). Nobody else sees it.
func (c *Client) tellModerators(ctx context.Context, room, text string) error {
	// The provider's client looks a notice up as a translation, which cuts
	// what stands before a colon.
	text = strings.ReplaceAll(text, ":", " ")
	_, err := c.post(ctx, "broadcastToRoom", object{
		"room_id": room, "only_to_admins": true,
		"notification_msg": object{"text": text, "with_sound": true},
	})
	return err
}

// Active distinguishes an inactive room from a failed lookup. Protobuf
// responses can omit false; accept that only with an explicit room code.
func (c *Client) Active(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, errors.New("missing room ID")
	}
	r, err := c.post(ctx, "isRoomActive", object{"room_id": id})
	if err != nil {
		return false, err
	}
	// StatusCode in the provider protocol also has a numeric encoding.
	switch string(r.Code) {
	case `"ROOM_NOT_FOUND"`, `"ROOM_NOT_ACTIVE"`, "10", "14":
		if r.Active != nil && *r.Active {
			return false, errors.New("conflicting plugNmeet room status")
		}
		return false, nil
	}
	if r.Active != nil {
		return *r.Active, nil
	}
	return false, errors.New("missing plugNmeet room status")
}

// sessionID pins the current provider session to this occurrence before
// issuing a token. A room id can be reused after its participants leave.
func (c *Client) sessionID(ctx context.Context, room string) (string, error) {
	r, err := c.post(ctx, "getActiveRoomInfo", object{"room_id": room})
	if err != nil {
		return "", err
	}
	i := r.Room.Info
	if i.ID != room || !validID(i.SID) || (string(i.Running) != "true" && string(i.Running) != "1") {
		return "", errors.New("missing or inactive plugNmeet session")
	}
	return i.SID, nil
}

// EnsureRoom coalesces first joins for one immutable Hearth occurrence.
// Never share the visitor's join token. A timeout or another server may
// have created the room already: reconcile before reporting failure.
func (c *Client) EnsureRoom(ctx context.Context, id, title string, preset Preset, limit int, recorder bool) error {
	if err := checkRoom(id, title, preset, limit, recorder); err != nil {
		return err
	}
	// A browser closing can cancel the request that won the first
	// lookup. Let the other visitors share one fresh attempt, starting
	// with Active in case the provider already accepted the create.
	// Keep the leader's cancellation separate from provider timeouts.
	start := func() (any, error) {
		err := c.ensureRoom(ctx, id, title, preset, limit, recorder)
		return ctx.Err(), err
	}
	for retry := false; ; retry = true {
		result := c.starts.DoChan(id, start)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-result:
			if err := ctx.Err(); err != nil {
				return err
			}
			if retry || r.Err == nil || r.Val == nil {
				return r.Err
			}
		}
	}
}

// ensureRoom reconciles an uncertain create on the same connection.
func (c *Client) ensureRoom(ctx context.Context, id, title string, preset Preset, limit int, recorder bool) error {
	active, err := c.Active(ctx, id)
	if err != nil || active {
		return err
	}
	err = c.Create(ctx, id, title, preset, limit, recorder)
	if err != nil && ctx.Err() == nil {
		if active, check := c.Active(ctx, id); check == nil && active {
			return nil
		}
	}
	return err
}

// End closes an occurrence after Hearth has stopped issuing invitations.
// Repeated cancellation of an already-ended room is a success.
func (c *Client) End(ctx context.Context, id string) error {
	active, err := c.Active(ctx, id)
	if err != nil || !active {
		return err
	}
	_, err = c.post(ctx, "endRoom", object{"room_id": id})
	if err != nil && ctx.Err() == nil {
		if active, check := c.Active(ctx, id); check == nil && !active {
			return nil
		}
	}
	return err
}

// probeRoom is a room id Hearth never creates. Asking whether it is
// active is a signed, read-only call that opens and changes nothing.
const probeRoom = "hearth-connection-test"

// Ping makes one signed, read-only call (isRoomActive on a room that
// never exists): it fails when the server cannot be reached, its
// certificate is not trusted or it refuses the API key or signature.
// Administration, Meetings' connection test.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.Active(ctx, probeRoom)
	return err
}

// Origin is the server's HTTPS origin: no credential is part of it.
func (c *Client) Origin() string { return c.origin }
