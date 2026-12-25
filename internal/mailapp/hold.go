package mailapp

import (
	"bytes"
	"context"
	"encoding/json"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// A person under a legal hold (docs/plans/organisations.md, O7) destroys
// no mail through Hearth, in any of their mailboxes: a JMAP request that
// would (Email/set's destroy, Mailbox/set's destroy with its messages) is
// refused whole before it reaches the mail server. Moving to Trash and
// every other change still work. A Hearth Mail mailbox Hearth made is
// also held on the mail server itself (internal/mailprov holds.go), which
// covers other mail clients; other servers are held through Hearth only.

// ErrHeld refuses a destroy under a legal hold.
var ErrHeld = fault.New(403, "legal_hold", "Your organisation keeps your mail: it cannot be deleted for good")

// refuseHeldDestroy refuses a request that destroys mail while the person
// is held. Only a request naming "destroy" (in any letter case:
// onSuccessDestroyEmail), or holding an escaped character that could spell
// it, is parsed and asks; others cost nothing.
func (s *Service) refuseHeldDestroy(ctx context.Context, u User, request []byte) error {
	if !(bytes.Contains(bytes.ToLower(request), []byte("destroy")) || bytes.Contains(request, []byte(`\u`))) || !destroysMail(request) {
		return nil
	}
	held, err := store.New(s.pool).UserHeld(ctx, u.ID)
	switch {
	case err != nil:
		return err
	case held:
		return ErrHeld
	}
	return nil
}

// destroysMail says whether a JMAP request destroys messages: an
// Email/set with destroy (ids or a back-reference), or a Mailbox/set
// destroying mailboxes with onDestroyRemoveEmails, or one of the two that
// destroy a message as they succeed (EmailSubmission/set's
// onSuccessDestroyEmail, Email/copy's onSuccessDestroyOriginal). A request
// that does not parse is left to the server to refuse.
func destroysMail(request []byte) bool {
	var req struct {
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	if json.Unmarshal(request, &req) != nil {
		return false
	}
	for _, c := range req.MethodCalls {
		if len(c) < 2 {
			continue
		}
		var name string
		var args struct {
			Destroy      json.RawMessage `json:"destroy"`
			DestroyRef   json.RawMessage `json:"#destroy"`
			RemoveEmails bool            `json:"onDestroyRemoveEmails"`
			AfterSend    []string        `json:"onSuccessDestroyEmail"`
			AfterCopy    bool            `json:"onSuccessDestroyOriginal"`
		}
		if json.Unmarshal(c[0], &name) != nil || json.Unmarshal(c[1], &args) != nil {
			continue
		}
		some := len(args.DestroyRef) > 0 || (len(args.Destroy) > 0 && !bytes.Equal(bytes.TrimSpace(args.Destroy), []byte("null")) &&
			!bytes.Equal(bytes.ReplaceAll(args.Destroy, []byte(" "), nil), []byte("[]")))
		switch {
		case name == "Email/set" && some:
			return true
		case name == "Mailbox/set" && some && args.RemoveEmails:
			return true
		case name == "EmailSubmission/set" && len(args.AfterSend) > 0, name == "Email/copy" && args.AfterCopy:
			return true
		}
	}
	return false
}
