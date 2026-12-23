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

// call signs the exact encoded query on the wire. BigBlueButton's API
// checksum covers the operation, raw query and shared secret, in order.
// https://docs.bigbluebutton.org/development/api/
func (c *Client) call(ctx context.Context, action, room string, q url.Values) (reply, error) {
	if !identifier(room) {
		return nil, errors.New("invalid BigBlueButton room")
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("meetingID", room)
	raw, checksum, err := c.fetch(ctx, action, q, 1<<20)
	if err != nil {
		return nil, err
	}
	r := make(reply)
	d := xml.NewDecoder(bytes.NewReader(raw))
	if d.Decode(&r) != nil || len(bytes.TrimSpace(raw[d.InputOffset():])) != 0 ||
		r["session_token"] == checksum || (r["meetingID"] != "" && r["meetingID"] != room) {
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
		}
		return nil, errors.New("BigBlueButton refused " + action)
	}
	return nil, errReply
}

// fetch makes one signed request and gives its answer, at most limit
// bytes, and the checksum it was signed with.
func (c *Client) fetch(ctx context.Context, action string, q url.Values, limit int64) (raw []byte, checksum string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	query := q.Encode()
	sum := sha256.Sum256([]byte(action + query + c.secret))
	checksum = hex.EncodeToString(sum[:])
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.origin+"/bigbluebutton/api/"+action+"?"+query+"&checksum="+checksum, nil)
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
	return raw, checksum, nil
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
