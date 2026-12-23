package bigbluebutton

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
)

// Keep server messages, credentials, checksums and signed URLs out of
// errors. Only explicit absence and uncertain delivery allow reconciliation.
var (
	errReply       = errors.New("invalid BigBlueButton response")
	errMissing     = errors.New("BigBlueButton meeting not found")
	errClosing     = errors.New("BigBlueButton meeting is still closing")
	errUnavailable = errors.New("BigBlueButton unavailable")
)

// apiPath is where every BigBlueButton API call goes.
const apiPath = "/bigbluebutton/api/"

// call makes one signed request about a room and reads its answer.
func (c *Client) call(ctx context.Context, action, room string, q url.Values) (reply, error) {
	raw, checksum, location, err := c.ask(ctx, action, room, q)
	if err != nil {
		return nil, err
	}
	if location != "" {
		return nil, errReply
	}
	return parse(action, raw, checksum, room)
}

// join is call for a join, which a balancer sends on to another server
// (follow). It also gives the origin of the server that answered.
func (c *Client) join(ctx context.Context, room string, q url.Values) (reply, string, error) {
	raw, checksum, location, err := c.ask(ctx, "join", room, q)
	if err != nil {
		return nil, "", err
	}
	if location != "" {
		return c.follow(ctx, location, room)
	}
	r, err := parse("join", raw, checksum, room)
	return r, c.origin, err
}

func (c *Client) ask(ctx context.Context, action, room string, q url.Values) (raw []byte, checksum, location string, err error) {
	if !identifier(room) {
		return nil, "", "", errors.New("invalid BigBlueButton room")
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("meetingID", room)
	return c.fetch(ctx, action, q, 1<<20)
}

// parse reads an answer about room. checksum is what the request was signed
// with, which must not come back as a session.
func parse(action string, raw []byte, checksum, room string) (reply, error) {
	r := make(reply)
	d := xml.NewDecoder(bytes.NewReader(raw))
	if d.Decode(&r) != nil || len(bytes.TrimSpace(raw[d.InputOffset():])) != 0 ||
		(checksum != "" && r["session_token"] == checksum) || (r["meetingID"] != "" && r["meetingID"] != room) {
		return nil, errReply
	}
	switch r["returncode"] {
	case "SUCCESS":
		return r, nil
	case "FAILED":
		if r["running"] != "" || r["internalMeetingID"] != "" {
			return nil, errReply
		}
		switch r["messageKey"] {
		case "notFound", "invalidMeetingIdentifier", "meetingNotFound":
			return nil, errMissing
		case "internalError", "serverTagUnavailable":
			// A balancer without a server for a new meeting.
			if action == "create" {
				return nil, errBusy
			}
		}
		return nil, errors.New("BigBlueButton refused " + action)
	}
	return nil, errReply
}

// fetch signs the exact encoded query on the wire: BigBlueButton's API
// checksum covers the operation, raw query and shared secret, in order.
// https://docs.bigbluebutton.org/development/api/
// It gives the answer, at most limit bytes, and the checksum.
func (c *Client) fetch(ctx context.Context, action string, q url.Values, limit int64) (raw []byte, checksum, location string, err error) {
	query := q.Encode()
	sum := sha256.Sum256([]byte(action + query + c.secret))
	checksum = hex.EncodeToString(sum[:])
	raw, location, err = c.get(ctx, c.origin+apiPath+action+"?"+query+"&checksum="+checksum, limit)
	return raw, checksum, location, err
}

// get makes one request, never following a redirect: it gives where one
// leads instead of an answer.
func (c *Client) get(ctx context.Context, address string, limit int64) (raw []byte, location string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, "", errReply
	}
	req.Header.Set("Accept", "application/xml")
	req.Header.Set("Cache-Control", "no-store")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", errUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, "", errUnavailable
	}
	switch resp.StatusCode {
	case http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect:
		if location = resp.Header.Get("Location"); location != "" {
			return nil, location, nil
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", errReply
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err != nil {
		return nil, "", errUnavailable
	}
	if int64(len(raw)) > limit {
		return nil, "", errReply
	}
	return raw, "", nil
}

// reply accepts a single XML envelope. Passwords, user lists and meeting
// metadata are skipped. Conflicting fields are never resolved by order.
type reply map[string]string

func (r reply) UnmarshalXML(d *xml.Decoder, root xml.StartElement) error {
	if root.Name != (xml.Name{Local: "response"}) {
		return errReply
	}
	for {
		token, err := d.Token()
		if err != nil {
			return errReply
		}
		switch t := token.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			name := t.Name.Local
			switch name {
			case "returncode", "messageKey", "meetingID", "internalMeetingID", "createTime",
				"running", "endTime", "hasBeenForciblyEnded", "meeting_id", "session_token", "url":
				_, duplicate := r[name]
				var value string
				if duplicate || t.Name.Space != "" || d.DecodeElement(&value, &t) != nil {
					return errReply
				}
				r[name] = value
			default:
				if d.Skip() != nil {
					return errReply
				}
			}
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return errReply
			}
		}
	}
}
