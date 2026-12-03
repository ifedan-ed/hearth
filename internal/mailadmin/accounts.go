package mailadmin

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// HostedAlias is another address a mailbox, group or list receives mail at
// (and, for a mailbox, may send as: the server makes an identity for
// each). Enabled is the server's own switch, kept as it is when the
// aliases are changed here.
type HostedAlias struct {
	Address string `json:"address"`
	Enabled bool   `json:"enabled"`
}

// HostedMailbox is a user account on the mail server.
type HostedMailbox struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	// Name is the account's description, which the server shows as the
	// person's name.
	Name string `json:"name"`
	// QuotaMB is the disk quota (0: the server's own default);
	// UsedBytes what the mailbox holds.
	QuotaMB   int64         `json:"quotaMb"`
	UsedBytes int64         `json:"usedBytes"`
	Aliases   []HostedAlias `json:"aliases"`
	// Hearth names Hearth's own use of the mailbox; nil for one that is
	// the admin's alone.
	Hearth *HearthUse `json:"hearth,omitempty"`
}

// HearthUse is why a mailbox is Hearth's: a member's own mailbox, a deleted
// member's kept until KeptUntil, or the account Hearth's API key belongs
// to. Its password is never changed and it is never deleted here.
type HearthUse struct {
	Kind      string     `json:"kind" enum:"member,kept,key"`
	Person    string     `json:"person,omitempty"`
	KeptUntil *time.Time `json:"keptUntil,omitempty"`
}

// HostedGroup is a group mailbox: shared by its members (user accounts), with
// its own address, aliases and quota.
type HostedGroup struct {
	ID        string        `json:"id"`
	Address   string        `json:"address"`
	Name      string        `json:"name"`
	QuotaMB   int64         `json:"quotaMb"`
	UsedBytes int64         `json:"usedBytes"`
	Aliases   []HostedAlias `json:"aliases"`
}

// HostedList is a mailing list: mail to its address goes to every recipient.
type HostedList struct {
	ID         string        `json:"id"`
	Address    string        `json:"address"`
	Name       string        `json:"name"`
	Aliases    []HostedAlias `json:"aliases"`
	Recipients []string      `json:"recipients"`
}

// HostedContents are a domain's mailboxes, groups and lists, by address.
type HostedContents struct {
	Mailboxes []HostedMailbox `json:"mailboxes"`
	Groups    []HostedGroup   `json:"groups"`
	Lists     []HostedList    `json:"lists"`
}

// aliasJSON is an EmailAlias as the server keeps it.
type aliasJSON struct {
	Enabled     bool    `json:"enabled"`
	Name        string  `json:"name"`
	DomainID    string  `json:"domainId"`
	Description *string `json:"description"`
}

// accountJSON is x:Account (a User or a Group) as read here.
type accountJSON struct {
	ID          string               `json:"id"`
	Type        string               `json:"@type"`
	Name        string               `json:"name"`
	DomainID    string               `json:"domainId"`
	Address     string               `json:"emailAddress"`
	Description *string              `json:"description"`
	Quotas      map[string]int64     `json:"quotas"`
	Used        int64                `json:"usedDiskQuota"`
	Aliases     map[string]aliasJSON `json:"aliases"`
}

// listJSON is x:MailingList as read here.
type listJSON struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	DomainID    string               `json:"domainId"`
	Address     string               `json:"emailAddress"`
	Description *string              `json:"description"`
	Aliases     map[string]aliasJSON `json:"aliases"`
	Recipients  map[string]bool      `json:"recipients"`
}

var accountProps = []string{"@type", "name", "domainId", "emailAddress", "description", "quotas", "usedDiskQuota", "aliases"}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// inOrder is a server list ({"0": ..., "1": ...}) in its order.
func inOrder[T any](m map[string]T) []T {
	keys := make([]int, 0, len(m))
	for k := range m {
		n, _ := strconv.Atoi(k)
		keys = append(keys, n)
	}
	sort.Ints(keys)
	out := make([]T, 0, len(m))
	for _, k := range keys {
		out = append(out, m[strconv.Itoa(k)])
	}
	return out
}

// domainNames is every hosted domain's name by id, for alias addresses.
func (s *Service) domainNames(ctx context.Context, c *mailprov.Client) (map[string]string, error) {
	var r struct{ List []domainJSON }
	if err := c.Call(ctx, "x:Domain/get", map[string]any{"ids": nil, "properties": []string{"name"}}, &r); err != nil {
		return nil, s.refusal(ctx, err)
	}
	out := make(map[string]string, len(r.List))
	for _, d := range r.List {
		out[d.ID] = strings.ToLower(d.Name)
	}
	return out, nil
}

// aliasesOut are the server's aliases as addresses.
func aliasesOut(m map[string]aliasJSON, names map[string]string) []HostedAlias {
	out := []HostedAlias{}
	for _, a := range inOrder(m) {
		out = append(out, HostedAlias{Address: a.Name + "@" + names[a.DomainID], Enabled: a.Enabled})
	}
	return out
}

// Contents reads a domain's accounts and lists in one request; which
// mailboxes are Hearth's comes from Hearth's own rows.
func (s *Service) Contents(ctx context.Context, domainID string) (HostedContents, error) {
	out := HostedContents{Mailboxes: []HostedMailbox{}, Groups: []HostedGroup{}, Lists: []HostedList{}}
	c, err := s.client()
	if err != nil {
		return out, err
	}
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Domain/get", ID: "d", Args: map[string]any{"ids": nil, "properties": []string{"name"}}},
		mailprov.Invocation{Method: "x:Account/query", ID: "q", Args: map[string]any{"filter": map[string]any{"domainId": domainID}}},
		mailprov.Invocation{Method: "x:Account/get", ID: "a", Args: map[string]any{"#ids": map[string]any{"resultOf": "q", "name": "x:Account/query", "path": "/ids"},
			"properties": accountProps}},
		mailprov.Invocation{Method: "x:MailingList/get", ID: "l", Args: map[string]any{"ids": nil}},
	)
	if err != nil {
		return out, s.refusal(ctx, err)
	}
	var doms struct{ List []domainJSON }
	var accts struct{ List []accountJSON }
	var lists struct{ List []listJSON }
	for k, into := range map[string]any{"d": &doms, "a": &accts, "l": &lists} {
		if err := json.Unmarshal(r[k], into); err != nil {
			return out, err
		}
	}
	names := map[string]string{}
	found := false
	for _, d := range doms.List {
		names[d.ID] = strings.ToLower(d.Name)
		found = found || d.ID == domainID
	}
	if !found {
		return out, errNotFound
	}
	for _, a := range accts.List {
		switch a.Type {
		case "User":
			out.Mailboxes = append(out.Mailboxes, HostedMailbox{ID: a.ID, Address: a.Address, Name: str(a.Description), QuotaMB: a.Quotas["maxDiskQuota"] >> 20,
				UsedBytes: a.Used, Aliases: aliasesOut(a.Aliases, names)})
		case "Group":
			out.Groups = append(out.Groups, HostedGroup{ID: a.ID, Address: a.Address, Name: str(a.Description), QuotaMB: a.Quotas["maxDiskQuota"] >> 20,
				UsedBytes: a.Used, Aliases: aliasesOut(a.Aliases, names)})
		}
	}
	for _, l := range lists.List {
		if l.DomainID != domainID {
			continue
		}
		rcpt := make([]string, 0, len(l.Recipients))
		for a, on := range l.Recipients {
			if on {
				rcpt = append(rcpt, a)
			}
		}
		sort.Strings(rcpt)
		out.Lists = append(out.Lists, HostedList{ID: l.ID, Address: l.Address, Name: str(l.Description), Aliases: aliasesOut(l.Aliases, names), Recipients: rcpt})
	}
	if err := s.markHearth(ctx, c, out.Mailboxes); err != nil {
		return out, err
	}
	sort.Slice(out.Mailboxes, func(i, j int) bool { return out.Mailboxes[i].Address < out.Mailboxes[j].Address })
	sort.Slice(out.Groups, func(i, j int) bool { return out.Groups[i].Address < out.Groups[j].Address })
	sort.Slice(out.Lists, func(i, j int) bool { return out.Lists[i].Address < out.Lists[j].Address })
	return out, nil
}

// markHearth sets Hearth on the mailboxes that are Hearth's: the key's
// account, those Hearth made (a member's, or a deleted member's kept),
// and any Hearth member's own mailbox connected by hand.
func (s *Service) markHearth(ctx context.Context, c *mailprov.Client, list []HostedMailbox) error {
	if len(list) == 0 {
		return nil
	}
	key, err := c.KeyAccount(ctx)
	if err != nil {
		return s.refusal(ctx, err)
	}
	ids, addrs := make([]string, len(list)), make([]string, len(list))
	for i, m := range list {
		ids[i], addrs[i] = m.ID, strings.ToLower(m.Address)
	}
	q := store.New(s.d.Pool)
	made, err := q.ProvisionedByRemote(ctx, ids)
	if err != nil {
		return err
	}
	owners, err := q.NativeOwners(ctx, addrs)
	if err != nil {
		return err
	}
	byID := map[string]store.ProvisionedByRemoteRow{}
	for _, p := range made {
		byID[p.RemoteID] = p
	}
	byAddr := map[string]store.NativeOwnersRow{}
	for _, o := range owners {
		byAddr[o.Address] = o
	}
	for i := range list {
		m := &list[i]
		if m.ID == key {
			m.Hearth = &HearthUse{Kind: "key"}
			continue
		}
		if o, ok := byAddr[strings.ToLower(m.Address)]; ok {
			m.Hearth = &HearthUse{Kind: "member", Person: personName(o)}
			continue
		}
		if p, ok := byID[m.ID]; ok {
			if p.DeleteAt != nil {
				m.Hearth = &HearthUse{Kind: "kept", KeptUntil: p.DeleteAt}
			} else {
				m.Hearth = &HearthUse{Kind: "member"}
			}
		}
	}
	return nil
}

func personName(o store.NativeOwnersRow) string {
	if o.DisplayName != "" {
		return o.DisplayName
	}
	return o.Username
}

// account reads one account, of the kind asked for ("User", "Group").
func (s *Service) account(ctx context.Context, c *mailprov.Client, id, kind string) (accountJSON, error) {
	var r struct{ List []accountJSON }
	if err := c.Call(ctx, "x:Account/get", map[string]any{"ids": []string{id}, "properties": accountProps}, &r); err != nil {
		return accountJSON{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 || r.List[0].Type != kind {
		return accountJSON{}, errNotFound
	}
	return r.List[0], nil
}

// hearthOf is Hearth's use of one mailbox (nil: none).
func (s *Service) hearthOf(ctx context.Context, c *mailprov.Client, a accountJSON) (*HearthUse, error) {
	list := []HostedMailbox{{ID: a.ID, Address: a.Address}}
	if err := s.markHearth(ctx, c, list); err != nil {
		return nil, err
	}
	return list[0].Hearth, nil
}

// The refusals for Hearth's own mailboxes.
var (
	errKeyAccount   = fault.Conflict("mail_hearth_key", "Hearth signs in to the mail server with this account")
	errMemberBox    = fault.Conflict("mail_hearth_member", "A Hearth member's own mailbox: it goes when the member is deleted in Users")
	errMemberSecret = fault.Conflict("mail_hearth_member", "Hearth signs in to this member's mailbox: its password stays Hearth's")
	errKeptBox      = fault.Conflict("mail_hearth_kept", "Kept for a deleted member: it is deleted when its time is up")
)

// NewHostedMailbox is a user mailbox to make.
type NewHostedMailbox struct {
	// Name is the address's local part.
	Name     string `json:"name" maxLength:"64"`
	FullName string `json:"fullName" maxLength:"128"`
	Password string `json:"password" minLength:"8" maxLength:"256"`
	QuotaMB  int64  `json:"quotaMb" minimum:"0" maximum:"10485760"`
}

// CreateMailbox makes a user mailbox on the domain.
func (s *Service) CreateMailbox(ctx context.Context, actor audit.Actor, domainID string, in NewHostedMailbox) (HostedMailbox, error) {
	c, err := s.client()
	if err != nil {
		return HostedMailbox{}, err
	}
	name, err := localPart(in.Name)
	if err != nil {
		return HostedMailbox{}, err
	}
	d, err := s.domain(ctx, c, domainID)
	if err != nil {
		return HostedMailbox{}, err
	}
	acc := map[string]any{"@type": "User", "name": name, "domainId": domainID, "description": description(in.FullName),
		"credentials": map[string]any{"0": map[string]any{"@type": "Password", "secret": in.Password}},
		"quotas":      quotaMap(in.QuotaMB), "aliases": map[string]any{}, "memberGroupIds": map[string]any{}}
	id, err := s.create(ctx, c, "x:Account/set", acc)
	if err != nil {
		return HostedMailbox{}, err
	}
	addr := name + "@" + strings.ToLower(d.Name)
	if err := s.record(ctx, actor, "mailbox.add", addr, map[string]any{"quotaMb": in.QuotaMB}); err != nil {
		return HostedMailbox{}, err
	}
	return HostedMailbox{ID: id, Address: addr, Name: strings.TrimSpace(in.FullName), QuotaMB: in.QuotaMB, Aliases: []HostedAlias{}}, nil
}

// create makes one object and returns its id.
func (s *Service) create(ctx context.Context, c *mailprov.Client, method string, obj map[string]any) (string, error) {
	var r struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	if err := c.Call(ctx, method, map[string]any{"create": map[string]any{"n": obj}}, &r); err != nil {
		return "", s.refusal(ctx, err)
	}
	return r.Created["n"].ID, nil
}

// HostedAccountChange is what an admin changes on a mailbox or group: its
// name, quota and aliases, all at once (the editor's whole state).
type HostedAccountChange struct {
	FullName string   `json:"fullName" maxLength:"128"`
	QuotaMB  int64    `json:"quotaMb" minimum:"0" maximum:"10485760"`
	Aliases  []string `json:"aliases" maxItems:"100"`
}

// UpdateMailbox changes a mailbox's name, quota and aliases. Hearth's own
// mailboxes may be changed so too: none of these is how Hearth signs in.
func (s *Service) UpdateMailbox(ctx context.Context, actor audit.Actor, id string, in HostedAccountChange) error {
	return s.updateAccount(ctx, actor, id, "User", "mailbox.change", in)
}

// UpdateGroup changes a group mailbox's name, quota and aliases.
func (s *Service) UpdateGroup(ctx context.Context, actor audit.Actor, id string, in HostedAccountChange) error {
	return s.updateAccount(ctx, actor, id, "Group", "group.change", in)
}

func (s *Service) updateAccount(ctx context.Context, actor audit.Actor, id, kind, op string, in HostedAccountChange) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	a, err := s.account(ctx, c, id, kind)
	if err != nil {
		return err
	}
	names, err := s.domainNames(ctx, c)
	if err != nil {
		return err
	}
	aliases, err := mergeAliases(a.Aliases, in.Aliases, names, a.Address)
	if err != nil {
		return err
	}
	// Only the disk quota is Hearth's to set: any other quota the console
	// set stays.
	var quota any
	if in.QuotaMB > 0 {
		quota = in.QuotaMB << 20
	}
	patch := map[string]any{"description": description(in.FullName), "quotas/maxDiskQuota": quota, "aliases": aliases}
	if err := c.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{id: patch}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, op, a.Address, map[string]any{"quotaMb": in.QuotaMB, "aliases": in.Aliases})
}

// mergeAliases is the server's alias list for the addresses given, in
// that order: an alias already there keeps its own switch and
// description, a new one is on. Each address must be on a hosted domain
// and must not be the account's own.
func mergeAliases(have map[string]aliasJSON, want []string, names map[string]string, own string) (map[string]any, error) {
	ids := map[string]string{}
	for id, n := range names {
		ids[n] = id
	}
	old := map[string]aliasJSON{}
	for _, a := range have {
		old[a.Name+"@"+names[a.DomainID]] = a
	}
	out := map[string]any{}
	seen := map[string]bool{}
	for _, addr := range want {
		local, dom, err := splitAddress(addr)
		if err != nil {
			return nil, err
		}
		full := local + "@" + dom
		if seen[full] || strings.EqualFold(full, own) {
			continue
		}
		seen[full] = true
		domID, ok := ids[dom]
		if !ok {
			return nil, fault.Invalid("aliases", "Not a domain of this mail server: "+dom)
		}
		a, ok := old[full]
		if !ok {
			a = aliasJSON{Enabled: true, Name: local, DomainID: domID}
		}
		out[strconv.Itoa(len(out))] = a
	}
	return out, nil
}

// SetPassword gives a mailbox a new password, keeping its app passwords
// and keys: the password credential is replaced in place. Hearth's own
// mailboxes are refused: Hearth signs in to them.
func (s *Service) SetPassword(ctx context.Context, actor audit.Actor, id, password string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	a, err := s.account(ctx, c, id, "User")
	if err != nil {
		return err
	}
	if h, err := s.hearthOf(ctx, c, a); err != nil {
		return err
	} else if h != nil {
		switch h.Kind {
		case "key":
			return errKeyAccount
		case "kept":
			return errKeptBox
		default:
			return errMemberSecret
		}
	}
	var r struct {
		List []struct {
			Credentials map[string]struct {
				Type string `json:"@type"`
			} `json:"credentials"`
		}
	}
	if err := c.Call(ctx, "x:Account/get", map[string]any{"ids": []string{id}, "properties": []string{"credentials"}}, &r); err != nil {
		return s.refusal(ctx, err)
	}
	// The password's place in the list; a mailbox without one (signed in
	// to only through a directory) gets one at the end.
	slot := ""
	if len(r.List) == 1 {
		for k, cr := range r.List[0].Credentials {
			if cr.Type == "Password" {
				slot = k
			}
		}
		if slot == "" {
			slot = strconv.Itoa(len(r.List[0].Credentials))
		}
	}
	if slot == "" {
		return errNotFound
	}
	if err := c.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{id: map[string]any{
		"credentials/" + slot: map[string]any{"@type": "Password", "secret": password}}}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "mailbox.password", a.Address, nil)
}

// DeleteMailbox deletes a mailbox and its mail. Hearth's own are
// refused: a member's goes with the member (and is kept for the
// retention period), the key's account is Hearth's way in.
func (s *Service) DeleteMailbox(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	a, err := s.account(ctx, c, id, "User")
	if err != nil {
		return err
	}
	if h, err := s.hearthOf(ctx, c, a); err != nil {
		return err
	} else if h != nil {
		switch h.Kind {
		case "key":
			return errKeyAccount
		case "kept":
			return errKeptBox
		default:
			return errMemberBox
		}
	}
	if err := c.Call(ctx, "x:Account/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "mailbox.remove", a.Address, nil)
}
