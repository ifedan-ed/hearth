package mailadmin

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// Blocked addresses (Administration, Mailboxes, Mail flow): the network
// addresses the mail server shuts out (its x:BlockedIp objects: too many
// wrong passwords, unknown recipients, scanning) and the ones it never
// shuts out (x:AllowedIp). The server applies a change at once.

// BlockedAddresses is who is shut out and who never is.
type BlockedAddresses struct {
	Blocked []BlockedAddress `json:"blocked"`
	Allowed []AllowedAddress `json:"allowed"`
}

// BlockedAddress is one address, or network, that is shut out.
type BlockedAddress struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	// Reason: recipients (it wrote to too many unknown addresses),
	// password (too many wrong passwords), idle (it held connections open
	// without using them), scanning (it looked for weak spots), manual (an
	// administrator), other.
	Reason string    `json:"reason" enum:"recipients,password,idle,scanning,manual,other"`
	Since  time.Time `json:"since"`
	// Until is when it is let in again by itself; absent: never.
	Until *time.Time `json:"until,omitempty"`
}

// AllowedAddress is one address, or network, that is never shut out.
type AllowedAddress struct {
	ID      string     `json:"id"`
	Address string     `json:"address"`
	Note    string     `json:"note,omitempty"`
	Until   *time.Time `json:"until,omitempty"`
}

// blockReasons are the server's reasons in the page's names.
var blockReasons = map[string]string{"rcptToFailure": "recipients", "authFailure": "password", "loitering": "idle", "portScanning": "scanning", "manual": "manual"}

// ipJSON is x:BlockedIp and x:AllowedIp as read here.
type ipJSON struct {
	ID        string     `json:"id"`
	Address   string     `json:"address"`
	Reason    string     `json:"reason"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

// Blocked lists the addresses shut out now, the newest first, and the
// ones always allowed. A block that has run out is left out: the server
// keeps its record a while longer and no longer acts on it.
func (s *Service) Blocked(ctx context.Context) (BlockedAddresses, error) {
	c, err := s.client()
	if err != nil {
		return BlockedAddresses{}, err
	}
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:BlockedIp/get", ID: "b", Args: map[string]any{"ids": nil}},
		mailprov.Invocation{Method: "x:AllowedIp/get", ID: "a", Args: map[string]any{"ids": nil}},
	)
	if err != nil {
		return BlockedAddresses{}, s.refusal(ctx, err)
	}
	var blocked, allowed struct{ List []ipJSON }
	if err := json.Unmarshal(r["b"], &blocked); err != nil {
		return BlockedAddresses{}, err
	}
	if err := json.Unmarshal(r["a"], &allowed); err != nil {
		return BlockedAddresses{}, err
	}
	out := BlockedAddresses{Blocked: []BlockedAddress{}, Allowed: []AllowedAddress{}}
	now := time.Now()
	for _, b := range blocked.List {
		if b.ExpiresAt != nil && !b.ExpiresAt.After(now) {
			continue
		}
		reason := blockReasons[b.Reason]
		if reason == "" {
			reason = "other"
		}
		out.Blocked = append(out.Blocked, BlockedAddress{ID: b.ID, Address: b.Address, Reason: reason, Since: b.CreatedAt, Until: b.ExpiresAt})
	}
	for _, a := range allowed.List {
		if a.ExpiresAt == nil || a.ExpiresAt.After(now) {
			out.Allowed = append(out.Allowed, AllowedAddress{ID: a.ID, Address: a.Address, Note: a.Reason, Until: a.ExpiresAt})
		}
	}
	slices.SortFunc(out.Blocked, func(a, b BlockedAddress) int { return b.Since.Compare(a.Since) })
	slices.SortFunc(out.Allowed, func(a, b AllowedAddress) int { return strings.Compare(a.Address, b.Address) })
	return out, nil
}

// LetIn ends a block: the address may connect again at once.
func (s *Service) LetIn(ctx context.Context, actor audit.Actor, id string) error {
	return s.removeIP(ctx, actor, "x:BlockedIp", id, "address.letin")
}

// Disallow takes an address off the always-allowed list: it is judged
// like any other again.
func (s *Service) Disallow(ctx context.Context, actor audit.Actor, id string) error {
	return s.removeIP(ctx, actor, "x:AllowedIp", id, "address.disallow")
}

func (s *Service) removeIP(ctx context.Context, actor audit.Actor, object, id, op string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	var r struct{ List []ipJSON }
	if err := c.Call(ctx, object+"/get", map[string]any{"ids": []string{id}}, &r); err != nil {
		return s.refusal(ctx, err)
	}
	if len(r.List) != 1 {
		return errNotFound
	}
	if err := c.Call(ctx, object+"/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, op, r.List[0].Address, nil)
}

var errNetwork = fault.Invalid("address", "Enter an IP address, or a network such as 192.0.2.0/24")

// network reads an IP address or a network, as the server takes it.
func network(text string) (string, error) {
	text = strings.TrimSpace(text)
	if a, err := netip.ParseAddr(text); err == nil && a.Zone() == "" {
		return a.Unmap().String(), nil
	}
	p, err := netip.ParsePrefix(text)
	// A network of every address would switch the server's protection off.
	if err != nil || p.Bits() < 8 {
		return "", errNetwork
	}
	return p.Masked().String(), nil
}

// AlwaysAllow puts an address or a network on the list the server never
// shuts out, and ends a block of that same address.
func (s *Service) AlwaysAllow(ctx context.Context, actor audit.Actor, address, note string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	address, err = network(address)
	if err != nil {
		return err
	}
	now, err := s.Blocked(ctx)
	if err != nil {
		return err
	}
	allow := map[string]any{"address": address}
	if note = strings.TrimSpace(note); note != "" {
		allow["reason"] = note
	}
	calls := []mailprov.Invocation{{Method: "x:AllowedIp/set", ID: "a", Args: map[string]any{"create": map[string]any{"a": allow}}}}
	for _, b := range now.Blocked {
		if b.Address == address {
			calls = append(calls, mailprov.Invocation{Method: "x:BlockedIp/set", ID: "b", Args: map[string]any{"destroy": []string{b.ID}}})
		}
	}
	if _, err := c.Batch(ctx, calls...); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "address.allow", address, nil)
}
