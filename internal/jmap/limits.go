package jmap

import (
	"encoding/json"
	"math"
	"strconv"
)

// The limits a JMAP server states for what one message may carry, read
// from its session (RFC 8620 2, RFC 8621 1.3.1 and 1.3.2). The web
// composer reads the same three figures from the same session
// (web/src/screens/mail/core/attachments.ts attachLimits); both decide
// "attach or link" by them, so a file that the server would refuse is
// sent as a link before anything is submitted, never refused at Send.

// WireFactor is how much larger attachments are on the wire than on disk:
// base64 turns 3 bytes into 4, plus line breaks. The web uses the same
// figure (WIRE_FACTOR).
const WireFactor = 1.37

// AttachLimits are a session's stated limits, in bytes; 0 where the
// server states none.
type AttachLimits struct {
	// Upload is core's maxSizeUpload: the largest single blob.
	Upload int64
	// PerMessage is mail's maxSizeAttachmentsPerEmail: all attachments of
	// one message together, decoded. Hearth Mail states its
	// maxAttachmentSize setting here.
	PerMessage int64
	// Wire is submission's SIZE extension: the whole message on the wire.
	Wire int64
}

// Limits reads the session's attachment limits for its mail account.
func (s *Session) Limits() AttachLimits {
	var out AttachLimits
	var core struct {
		MaxSizeUpload int64 `json:"maxSizeUpload"`
	}
	if raw, ok := s.Capabilities[CapCore]; ok && json.Unmarshal(raw, &core) == nil {
		out.Upload = max(core.MaxSizeUpload, 0)
	}
	acct, ok := s.Accounts[s.MailAccount()]
	if !ok {
		return out
	}
	var mail struct {
		MaxSizeAttachmentsPerEmail int64 `json:"maxSizeAttachmentsPerEmail"`
	}
	if raw, ok := acct.AccountCapabilities[CapMail]; ok && json.Unmarshal(raw, &mail) == nil {
		out.PerMessage = max(mail.MaxSizeAttachmentsPerEmail, 0)
	}
	var sub struct {
		SubmissionExtensions map[string][]string `json:"submissionExtensions"`
	}
	if raw, ok := acct.AccountCapabilities[CapSubmission]; ok && json.Unmarshal(raw, &sub) == nil {
		if v := sub.SubmissionExtensions["SIZE"]; len(v) > 0 {
			if n, err := strconv.ParseInt(v[0], 10, 64); err == nil && n > 0 {
				out.Wire = n
			}
		}
	}
	return out
}

// Cap is the most that can be attached to one message, all files
// together; 0 when the server states no limit at all.
func (l AttachLimits) Cap() int64 {
	limit := int64(0)
	take := func(n int64) {
		if n > 0 && (limit == 0 || n < limit) {
			limit = n
		}
	}
	take(l.PerMessage)
	if l.Wire > 0 {
		take(int64(math.Floor(float64(l.Wire) / WireFactor)))
	}
	return limit
}
