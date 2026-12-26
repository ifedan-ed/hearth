package mailadmin

import (
	"context"
	"errors"
	"slices"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// Forwarding of a mailbox's mail to another address, here or elsewhere,
// with a copy kept or not (Administration, Mailboxes, a mailbox). It is
// the mail server's own (hearth-mail:MailForward), apart from what the
// person sorts with rules; the person sees it in their Mail settings. A
// Hearth Mail from before it has none, and the page then offers none.

// MailboxForward is where a mailbox's mail goes on to.
type MailboxForward struct {
	To       string `json:"to" maxLength:"320"`
	KeepCopy bool   `json:"keepCopy"`
}

// forwardJSON is hearth-mail:MailForward: its id is the account's.
type forwardJSON struct {
	ID       string `json:"id"`
	To       string `json:"to"`
	KeepCopy bool   `json:"keepCopy"`
}

var errNoForwarding = fault.Conflict("mail_no_forwarding", "This Hearth Mail cannot forward a mailbox")

// forwards reads the forwarding of these accounts (nil: every one), by
// account id. ok is false on a server that has none of it.
func forwards(ctx context.Context, c *mailprov.Client, ids []string) (map[string]MailboxForward, bool, error) {
	acct, err := c.KeyAccount(ctx)
	if err != nil {
		return nil, false, err
	}
	var r struct{ List []forwardJSON }
	args := map[string]any{"accountId": acct, "ids": ids}
	if ids == nil {
		args["ids"] = nil
	}
	if err := c.CallOwn(ctx, "MailForward/get", args, &r); errors.Is(err, mailprov.ErrUnknownMethod) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	out := map[string]MailboxForward{}
	for _, f := range r.List {
		out[f.ID] = MailboxForward{To: f.To, KeepCopy: f.KeepCopy}
	}
	return out, true, nil
}

// SetForward forwards a mailbox's mail; to empty ends it.
func (s *Service) SetForward(ctx context.Context, actor audit.Actor, id string, in MailboxForward) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	a, err := s.account(ctx, c, id, "User")
	if err != nil {
		return err
	}
	was, ok, err := forwards(ctx, c, []string{id})
	if err != nil {
		return s.refusal(ctx, err)
	}
	if !ok {
		return errNoForwarding
	}
	acct, err := c.KeyAccount(ctx)
	if err != nil {
		return s.refusal(ctx, err)
	}
	set, op, details := map[string]any{"accountId": acct}, "mailbox.forward", map[string]any{}
	if strings.TrimSpace(in.To) == "" {
		if len(was) == 0 {
			return nil
		}
		set["destroy"], op = []string{id}, "mailbox.forward.end"
	} else {
		to, err := recipient(in.To)
		if err != nil {
			return fault.Invalid("to", "Enter one address")
		}
		names, err := s.domainNames(ctx, c)
		if err != nil {
			return err
		}
		if strings.EqualFold(to, a.Address) || slices.ContainsFunc(aliasesOut(a.Aliases, names), func(al HostedAlias) bool { return strings.EqualFold(al.Address, to) }) {
			return fault.Invalid("to", "That is this mailbox's own address")
		}
		set["update"] = map[string]any{id: map[string]any{"to": to, "keepCopy": in.KeepCopy}}
		details["to"], details["keepCopy"] = to, in.KeepCopy
	}
	if err := c.CallOwn(ctx, "MailForward/set", set, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, op, a.Address, details)
}

// ForwardsOf is where these mailboxes of the mail server are forwarded,
// by address (lower case): what a person is shown of their own. Empty
// without Hearth Mail, on one that cannot forward, and for mailboxes that
// are not on it.
func (s *Service) ForwardsOf(ctx context.Context, addresses []string) (map[string]MailboxForward, error) {
	out := map[string]MailboxForward{}
	if s.d.Client == nil || len(addresses) == 0 {
		return out, nil
	}
	all, ok, err := forwards(ctx, s.d.Client, nil)
	if err != nil {
		return nil, s.refusal(ctx, err)
	}
	if !ok || len(all) == 0 {
		return out, nil
	}
	for _, addr := range addresses {
		local, domain, ok := strings.Cut(strings.ToLower(addr), "@")
		if !ok {
			continue
		}
		id, err := s.d.Client.AccountByAddress(ctx, local, domain)
		if err != nil {
			return nil, s.refusal(ctx, err)
		}
		if f, ok := all[id]; ok && id != "" {
			out[strings.ToLower(addr)] = f
		}
	}
	return out, nil
}

// SetCatchAll sends mail to a domain's unknown addresses to one mailbox,
// or refuses it again (address empty).
func (s *Service) SetCatchAll(ctx context.Context, actor audit.Actor, id, address string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	d, err := s.domain(ctx, c, id)
	if err != nil {
		return err
	}
	var to any
	if address = strings.ToLower(strings.TrimSpace(address)); address != "" {
		local, domain, err := splitAddress(address)
		if err != nil {
			return err
		}
		box, err := c.AccountByAddress(ctx, local, domain)
		if err != nil {
			return s.refusal(ctx, err)
		}
		if box == "" {
			return fault.Invalid("address", "Not a mailbox of this mail server: "+address)
		}
		to = address
	}
	if err := c.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{id: map[string]any{"catchAllAddress": to}}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "domain.catchall", d.Name, map[string]any{"to": address})
}
