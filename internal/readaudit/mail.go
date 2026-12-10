package readaudit

import (
	"encoding/json"
	"errors"

	"hearth/internal/jmap"
)

// On says whether any policy audits reads now (as of the last flush):
// callers that must parse something to know what was read do so only
// then.
func (s *Service) On() bool { return s != nil && s.on.Load() }

// OpenedMessage is one message a JMAP request opens: its id, and the
// JMAP account the call names (the person's own mailbox, or a group
// mailbox of the same sign-in).
type OpenedMessage struct{ Account, ID string }

// OpenedMessages are the messages a JMAP request opens: the ids of its
// Email/get calls that fetch bodies (RFC 8621 4.2: fetchTextBodyValues,
// fetchHTMLBodyValues, fetchAllBodyValues, or bodyValues asked for). A
// list's previews ask for none of them, so scrolling a mailbox is no
// read. A request it cannot read opens nothing.
//
// It reads the request as the mail server does: exactly "methodCalls",
// and each argument by its exact name (jmap.MethodCalls). encoding/json
// alone matches keys in any letter case and keeps the last of a repeated
// key, so a reader could make Hearth see no read the server serves
// ("methodcalls": [] beside the real calls, "IDS": [] after "ids"). A
// request read differently by the two is refused before it is passed on
// while the audit is on (httpapi, mail-jmap: Ambiguous), so here it
// simply opens nothing.
func OpenedMessages(raw []byte) []OpenedMessage {
	calls, err := jmap.MethodCalls(raw)
	if err != nil {
		return nil
	}
	var out []OpenedMessage
	for _, call := range calls {
		if len(call) < 2 {
			continue
		}
		var name string
		if json.Unmarshal(call[0], &name) != nil || name != "Email/get" {
			continue
		}
		var args map[string]json.RawMessage
		if json.Unmarshal(call[1], &args) != nil {
			continue
		}
		var account string
		var ids, properties []string
		var text, html, all bool
		_ = json.Unmarshal(args["accountId"], &account)
		_ = json.Unmarshal(args["ids"], &ids)
		_ = json.Unmarshal(args["fetchTextBodyValues"], &text)
		_ = json.Unmarshal(args["fetchHTMLBodyValues"], &html)
		_ = json.Unmarshal(args["fetchAllBodyValues"], &all)
		_ = json.Unmarshal(args["properties"], &properties)
		body := text || html || all
		for _, p := range properties {
			body = body || p == "bodyValues"
		}
		if body {
			for _, id := range ids {
				out = append(out, OpenedMessage{Account: account, ID: id})
			}
		}
	}
	return out
}

// Ambiguous says whether a JMAP request could be read differently by
// OpenedMessages and the mail server (jmap.ErrAmbiguousRequest); such a
// request is refused while reads are audited.
func Ambiguous(raw []byte) bool {
	_, err := jmap.MethodCalls(raw)
	return errors.Is(err, jmap.ErrAmbiguousRequest)
}
