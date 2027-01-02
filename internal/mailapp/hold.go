package mailapp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/jmap"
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
	if !(bytes.Contains(bytes.ToUpper(request), []byte("DESTROY")) || bytes.Contains(request, []byte(`\u`))) || !destroysMail(request) {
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
// onSuccessDestroyEmail, Email/copy's onSuccessDestroyOriginal). What
// cannot be read here counts as destroying: the mail server may read it
// more loosely. For the same reason a key counts in any letter case,
// beside its usual spelling too.
func destroysMail(request []byte) bool {
	calls, err := jmap.MethodCalls(request)
	if err != nil {
		return true
	}
	for _, c := range calls {
		if len(c) < 2 {
			continue
		}
		var name string
		var args map[string]json.RawMessage
		if json.Unmarshal(c[0], &name) != nil || json.Unmarshal(c[1], &args) != nil {
			return true
		}
		var ids, sent []json.RawMessage
		var some, withMail, copied bool
		for k, v := range args {
			var err error
			switch {
			case strings.EqualFold(k, "destroy"):
				err = json.Unmarshal(v, &ids)
				some = some || len(ids) > 0
			case strings.EqualFold(k, "#destroy"):
				some = true
			case strings.EqualFold(k, "onDestroyRemoveEmails"):
				withMail, err = orTrue(withMail, v)
			case strings.EqualFold(k, "onSuccessDestroyEmail"):
				err = json.Unmarshal(v, &ids)
				sent = append(sent, ids...)
			case strings.EqualFold(k, "onSuccessDestroyOriginal"):
				copied, err = orTrue(copied, v)
			}
			if err != nil {
				return true
			}
		}
		switch {
		case name == "Email/set" && some:
			return true
		case name == "Mailbox/set" && some && withMail:
			return true
		case name == "EmailSubmission/set" && len(sent) > 0, name == "Email/copy" && copied:
			return true
		}
	}
	return false
}

// orTrue is was, or the JSON boolean v.
func orTrue(was bool, v json.RawMessage) (bool, error) {
	var b bool
	err := json.Unmarshal(v, &b)
	return was || b, err
}
