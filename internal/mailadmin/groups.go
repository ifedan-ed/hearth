package mailadmin

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// Group mailboxes and mailing lists. A group's members are user accounts
// whose memberGroupIds name it: membership lives on the members, so
// changing it changes their accounts (one request for all of them).

// NewHostedGroup is a group mailbox to make.
type NewHostedGroup struct {
	Name     string `json:"name" maxLength:"64"`
	FullName string `json:"fullName" maxLength:"128"`
	QuotaMB  int64  `json:"quotaMb" minimum:"0" maximum:"10485760"`
}

// CreateGroup makes a group mailbox on the domain.
func (s *Service) CreateGroup(ctx context.Context, actor audit.Actor, domainID string, in NewHostedGroup) (HostedGroup, error) {
	c, err := s.client()
	if err != nil {
		return HostedGroup{}, err
	}
	name, err := localPart(in.Name)
	if err != nil {
		return HostedGroup{}, err
	}
	d, err := s.domain(ctx, c, domainID)
	if err != nil {
		return HostedGroup{}, err
	}
	id, err := s.create(ctx, c, "x:Account/set", map[string]any{"@type": "Group", "name": name, "domainId": domainID,
		"description": description(in.FullName), "quotas": quotaMap(in.QuotaMB), "aliases": map[string]any{}})
	if err != nil {
		return HostedGroup{}, err
	}
	addr := name + "@" + strings.ToLower(d.Name)
	if err := s.record(ctx, actor, "group.add", addr, map[string]any{"quotaMb": in.QuotaMB}); err != nil {
		return HostedGroup{}, err
	}
	return HostedGroup{ID: id, Address: addr, Name: strings.TrimSpace(in.FullName), QuotaMB: in.QuotaMB, Aliases: []HostedAlias{}}, nil
}

// HostedMember is one of a group's members.
type HostedMember struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

// members are a group's members, by address.
func (s *Service) members(ctx context.Context, c *mailprov.Client, groupID string) ([]HostedMember, error) {
	list, err := c.GroupMembers(ctx, groupID)
	if err != nil {
		return nil, s.refusal(ctx, err)
	}
	out := make([]HostedMember, 0, len(list))
	for _, m := range list {
		out = append(out, HostedMember{ID: m.ID, Address: m.Address})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out, nil
}

// membersChanged passes on whose group mailboxes changed (Deps).
func (s *Service) membersChanged(ctx context.Context, addresses []string) {
	if s.d.MembersChanged != nil && len(addresses) > 0 {
		s.d.MembersChanged(ctx, addresses)
	}
}

// GroupMembers are a group's members.
func (s *Service) GroupMembers(ctx context.Context, groupID string) ([]HostedMember, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}
	if _, err := s.account(ctx, c, groupID, "Group"); err != nil {
		return nil, err
	}
	return s.members(ctx, c, groupID)
}

// SetGroupMembers makes the group's members the user mailboxes at these
// addresses (on any hosted domain): those added get the group, those
// left out lose it. A member the server refuses is the answer; the others
// are changed, told and recorded.
func (s *Service) SetGroupMembers(ctx context.Context, actor audit.Actor, groupID string, addresses []string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	g, err := s.account(ctx, c, groupID, "Group")
	if err != nil {
		return err
	}
	have, err := s.members(ctx, c, groupID)
	if err != nil {
		return err
	}
	want, err := s.usersAt(ctx, c, addresses)
	if err != nil {
		return err
	}
	update := map[string]map[string]any{}
	for id := range want {
		update[id] = map[string]any{"memberGroupIds/" + groupID: true}
	}
	for _, m := range have {
		if _, ok := want[m.ID]; ok {
			delete(update, m.ID) // already a member
		} else {
			update[m.ID] = map[string]any{"memberGroupIds/" + groupID: nil}
		}
	}
	if len(update) == 0 {
		return nil
	}
	refused, err := c.Update(ctx, update)
	if err != nil {
		return s.refusal(ctx, err)
	}
	// Those added and those left out: the group mailbox comes to, or
	// goes from, their open Mail screens now.
	changed := make([]string, 0, len(update))
	list := make([]string, 0, len(want))
	for id, addr := range want {
		if refused[id] != nil {
			continue
		}
		list = append(list, addr)
		if update[id] != nil {
			changed = append(changed, addr)
		}
	}
	for _, m := range have {
		switch _, ok := want[m.ID]; {
		case ok:
		case refused[m.ID] != nil:
			list = append(list, m.Address)
		default:
			changed = append(changed, m.Address)
		}
	}
	if len(changed) > 0 {
		s.membersChanged(ctx, changed)
		sort.Strings(list)
		if err := s.record(ctx, actor, "group.members", g.Address, map[string]any{"members": list}); err != nil {
			return err
		}
	}
	for _, se := range refused {
		return s.refusal(ctx, se)
	}
	return nil
}

// callsAtOnce is how many method calls go in one request here: the mail
// server refuses a request with more than 16 whole.
const callsAtOnce = 16

// usersAt finds the user mailboxes at these addresses (id to address),
// callsAtOnce to a request; an address with none is refused by name.
func (s *Service) usersAt(ctx context.Context, c *mailprov.Client, addresses []string) (map[string]string, error) {
	names, err := s.domainNames(ctx, c)
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for id, n := range names {
		ids[n] = id
	}
	var calls []mailprov.Invocation
	asked := map[string]string{}
	for _, raw := range addresses {
		local, dom, err := splitAddress(raw)
		if err != nil {
			return nil, err
		}
		domID, ok := ids[dom]
		if !ok {
			return nil, fault.Invalid("members", "No mailbox here: "+local+"@"+dom)
		}
		callID := "q" + strconv.Itoa(len(calls))
		asked[callID] = local + "@" + dom
		calls = append(calls, mailprov.Invocation{Method: "x:Account/query", ID: callID,
			Args: map[string]any{"filter": map[string]any{"name": local, "domainId": domID, "@type": "User"}}})
	}
	out := map[string]string{}
	for part := range slices.Chunk(calls, callsAtOnce) {
		r, err := c.Batch(ctx, part...)
		if err != nil {
			return nil, s.refusal(ctx, err)
		}
		for _, call := range part {
			var q struct{ IDs []string }
			if err := json.Unmarshal(r[call.ID], &q); err != nil {
				return nil, err
			}
			if len(q.IDs) == 0 {
				return nil, fault.Invalid("members", "No mailbox here: "+asked[call.ID])
			}
			out[q.IDs[0]] = asked[call.ID]
		}
	}
	return out, nil
}

// DeleteGroup deletes a group mailbox: its members lose it first, then
// it goes with its mail.
func (s *Service) DeleteGroup(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	g, err := s.account(ctx, c, id, "Group")
	if err != nil {
		return err
	}
	have, err := s.members(ctx, c, id)
	if err != nil {
		return err
	}
	update := map[string]map[string]any{}
	for _, m := range have {
		update[m.ID] = map[string]any{"memberGroupIds/" + id: nil}
	}
	refused, err := c.Update(ctx, update)
	if err != nil {
		return s.refusal(ctx, err)
	}
	for _, se := range refused {
		return s.refusal(ctx, se)
	}
	if err := c.Call(ctx, "x:Account/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	gone := make([]string, len(have))
	for i, m := range have {
		gone[i] = m.Address
	}
	s.membersChanged(ctx, gone)
	return s.record(ctx, actor, "group.remove", g.Address, nil)
}

// NewHostedList is a mailing list to make.
type NewHostedList struct {
	Name       string   `json:"name" maxLength:"64"`
	FullName   string   `json:"fullName" maxLength:"128"`
	Recipients []string `json:"recipients" maxItems:"5000"`
}

// HostedListChange is a list's whole editable state.
type HostedListChange struct {
	FullName   string   `json:"fullName" maxLength:"128"`
	Aliases    []string `json:"aliases" maxItems:"100"`
	Recipients []string `json:"recipients" maxItems:"5000"`
}

// recipients checks a list's recipients and keeps each once.
func recipients(in []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, a := range in {
		if strings.TrimSpace(a) == "" {
			continue
		}
		addr, err := recipient(a)
		if err != nil {
			return nil, err
		}
		out[addr] = true
	}
	return out, nil
}

// CreateList makes a mailing list on the domain.
func (s *Service) CreateList(ctx context.Context, actor audit.Actor, domainID string, in NewHostedList) (HostedList, error) {
	c, err := s.client()
	if err != nil {
		return HostedList{}, err
	}
	name, err := localPart(in.Name)
	if err != nil {
		return HostedList{}, err
	}
	rcpt, err := recipients(in.Recipients)
	if err != nil {
		return HostedList{}, err
	}
	d, err := s.domain(ctx, c, domainID)
	if err != nil {
		return HostedList{}, err
	}
	id, err := s.create(ctx, c, "x:MailingList/set", map[string]any{"name": name, "domainId": domainID,
		"description": description(in.FullName), "aliases": map[string]any{}, "recipients": rcpt})
	if err != nil {
		return HostedList{}, err
	}
	addr := name + "@" + strings.ToLower(d.Name)
	if err := s.record(ctx, actor, "list.add", addr, map[string]any{"recipients": len(rcpt)}); err != nil {
		return HostedList{}, err
	}
	list := make([]string, 0, len(rcpt))
	for a := range rcpt {
		list = append(list, a)
	}
	sort.Strings(list)
	return HostedList{ID: id, Address: addr, Name: strings.TrimSpace(in.FullName), Aliases: []HostedAlias{}, Recipients: list}, nil
}

// list reads one mailing list.
func (s *Service) list(ctx context.Context, c *mailprov.Client, id string) (listJSON, error) {
	var r struct{ List []listJSON }
	if err := c.Call(ctx, "x:MailingList/get", map[string]any{"ids": []string{id}}, &r); err != nil {
		return listJSON{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 {
		return listJSON{}, errNotFound
	}
	return r.List[0], nil
}

// UpdateList changes a list's name, aliases and recipients.
func (s *Service) UpdateList(ctx context.Context, actor audit.Actor, id string, in HostedListChange) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	l, err := s.list(ctx, c, id)
	if err != nil {
		return err
	}
	rcpt, err := recipients(in.Recipients)
	if err != nil {
		return err
	}
	names, err := s.domainNames(ctx, c)
	if err != nil {
		return err
	}
	aliases, err := mergeAliases(l.Aliases, in.Aliases, names, l.Address)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "x:MailingList/set", map[string]any{"update": map[string]any{id: map[string]any{
		"description": description(in.FullName), "aliases": aliases, "recipients": rcpt}}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "list.change", l.Address, map[string]any{"recipients": len(rcpt), "aliases": in.Aliases})
}

// DeleteList deletes a mailing list.
func (s *Service) DeleteList(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	l, err := s.list(ctx, c, id)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "x:MailingList/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "list.remove", l.Address, nil)
}
