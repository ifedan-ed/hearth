package readaudit

import "encoding/json"

// On says whether any policy audits reads now (as of the last flush):
// callers that must parse something to know what was read do so only
// then.
func (s *Service) On() bool { return s != nil && s.on.Load() }

// OpenedMessage is one message a JMAP answer opens: its id (a blob's, for a
// message read from one), and the JMAP account the answer names (the
// person's own mailbox, or a group mailbox of the same sign-in).
type OpenedMessage struct{ Account, ID string }

// OpenedMessages are the messages whose bodies a JMAP answer carries:
// those of Email/get and Email/parse that come with bodyValues (RFC 8621
// 4.1.4; empty for a message that is only an attachment), and the contents
// Blob/get gives (RFC 9404). A list's previews have none of them, so
// scrolling a mailbox is no read.
//
// It reads the answer, not the request: a request may name its messages
// through another call's result, in ways the mail server and Hearth could
// read differently, or name thousands that do not exist.
func OpenedMessages(answer []byte) []OpenedMessage {
	var r struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if json.Unmarshal(answer, &r) != nil {
		return nil
	}
	type email struct {
		ID         string          `json:"id"`
		BodyValues json.RawMessage `json:"bodyValues"`
		Text       *string         `json:"data:asText"`
		Base64     *string         `json:"data:asBase64"`
	}
	given := func(v json.RawMessage) bool { return len(v) > 0 && string(v) != "null" }
	var out []OpenedMessage
	for _, call := range r.MethodResponses {
		var name string
		if len(call) < 2 || json.Unmarshal(call[0], &name) != nil {
			continue
		}
		var a struct {
			Account string           `json:"accountId"`
			List    []email          `json:"list"`
			Parsed  map[string]email `json:"parsed"`
		}
		switch name {
		case "Email/get", "Email/parse", "Blob/get":
			if json.Unmarshal(call[1], &a) != nil {
				continue
			}
		}
		for _, m := range a.List {
			if given(m.BodyValues) || m.Text != nil || m.Base64 != nil {
				out = append(out, OpenedMessage{Account: a.Account, ID: m.ID})
			}
		}
		for blob, m := range a.Parsed {
			if given(m.BodyValues) {
				out = append(out, OpenedMessage{Account: a.Account, ID: blob})
			}
		}
	}
	return out
}
