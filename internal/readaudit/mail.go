package readaudit

import "encoding/json"

// On says whether any policy audits reads now (as of the last flush):
// callers that must parse something to know what was read do so only
// then.
func (s *Service) On() bool { return s != nil && s.on.Load() }

// OpenedMessages are the messages a JMAP request opens: the ids of its
// Email/get calls that fetch bodies (RFC 8621 4.2: fetchTextBodyValues,
// fetchHTMLBodyValues, fetchAllBodyValues, or bodyValues asked for). A
// list's previews ask for none of them, so scrolling a mailbox is no
// read. A request it cannot read opens nothing.
func OpenedMessages(raw []byte) []string {
	var req struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	if json.Unmarshal(raw, &req) != nil {
		return nil
	}
	var out []string
	for _, call := range req.MethodCalls {
		if len(call) < 2 {
			continue
		}
		var name string
		if json.Unmarshal(call[0], &name) != nil || name != "Email/get" {
			continue
		}
		var args struct {
			IDs        []string `json:"ids"`
			Text       bool     `json:"fetchTextBodyValues"`
			HTML       bool     `json:"fetchHTMLBodyValues"`
			All        bool     `json:"fetchAllBodyValues"`
			Properties []string `json:"properties"`
		}
		if json.Unmarshal(call[1], &args) != nil {
			continue
		}
		body := args.Text || args.HTML || args.All
		for _, p := range args.Properties {
			body = body || p == "bodyValues"
		}
		if body {
			out = append(out, args.IDs...)
		}
	}
	return out
}
