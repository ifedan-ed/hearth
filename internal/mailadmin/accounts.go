package mailadmin

import (
	"context"
	"encoding/json"
	"errors"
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
	// NotLinked: it has no Hearth account: nobody's in Hearth, in no
	// one's Mail, left alone by the reconcile. An admin may assign it to
	// a person (Owner).
	NotLinked bool `json:"notLinked,omitempty"`
	// Forward is where its mail goes on to; nil: nowhere.
	Forward *MailboxForward `json:"forward,omitempty"`
}

// HearthUse is why a mailbox is Hearth's: a member's own mailbox, a deleted
// member's kept until KeptUntil, or the account Hearth's API key belongs
// to. Its password is never changed and it is never deleted here.
type HearthUse struct {
	Kind   string `json:"kind" enum:"member,kept,key"`
	Person string `json:"person,omitempty"`
	// UserID is the member who owns it, when Hearth records the mailbox
	// as theirs (0 for one connected by hand only): the admin may move it
	// to someone else or leave it unassigned. Assigned: an admin gave it
	// to them, as against their own mailbox made or linked for them.
	UserID    int64      `json:"userId,omitempty"`
	Assigned  bool       `json:"assigned,omitempty"`
	KeptUntil *time.Time `json:"keptUntil,omitempty"`
	// RenameTo: the address's local part offered for a member whose name
	// changed since the address was made (mailprov.RenameOffer).
	RenameTo string `json:"renameTo,omitempty"`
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
	// CanForward: the mail server can forward a mailbox (forward.go).
	CanForward bool `json:"canForward"`
}

// aliasJSON and accountJSON are the server's EmailAlias and x:Account as
// the directory lists them: one shape for the reconcile and these pages
// (mailprov directory.go).
type (
	aliasJSON   = mailprov.Alias
	accountJSON = mailprov.DirAccount
)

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

var accountProps = []string{"@type", "name", "domainId", "emailAddress", "description", "quotas", "usedDiskQuota", "aliases", "externalId"}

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

// Contents reads a domain's accounts and lists: the domains and lists in
// one request, the accounts in pages of the server's own size
// (mailprov.Client.Directory; asking for every account at once is
// refused by the server past its limit, 500). Which mailboxes are
// Hearth's comes from Hearth's own rows.
func (s *Service) Contents(ctx context.Context, domainID string) (HostedContents, error) {
	out := HostedContents{Mailboxes: []HostedMailbox{}, Groups: []HostedGroup{}, Lists: []HostedList{}}
	c, err := s.client()
	if err != nil {
		return out, err
	}
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Domain/get", ID: "d", Args: map[string]any{"ids": nil, "properties": []string{"name"}}},
		mailprov.Invocation{Method: "x:MailingList/get", ID: "l", Args: map[string]any{"ids": nil}},
	)
	if err != nil {
		return out, s.refusal(ctx, err)
	}
	var doms struct{ List []domainJSON }
	var accts struct{ List []accountJSON }
	var lists struct{ List []listJSON }
	for k, into := range map[string]any{"d": &doms, "l": &lists} {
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
	if accts.List, err = c.Directory(ctx, domainID); err != nil {
		return out, s.refusal(ctx, err)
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
	fwd, can, err := forwards(ctx, c, nil)
	if err != nil {
		return out, s.refusal(ctx, err)
	}
	out.CanForward = can
	for i := range out.Mailboxes {
		if f, ok := fwd[out.Mailboxes[i].ID]; ok {
			out.Mailboxes[i].Forward = &f
		}
	}
	// A mailbox that is no Hearth person's is marked: it has no Hearth
	// account until an admin assigns it.
	for i := range out.Mailboxes {
		out.Mailboxes[i].NotLinked = out.Mailboxes[i].Hearth == nil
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
	// The address pattern, for the rename offered when a member's name
	// changed (read only when one of these mailboxes is a member's).
	pattern := ""
	if len(made) > 0 {
		set, err := q.MailProvisioning(ctx)
		if err != nil {
			return err
		}
		if len(set) == 1 {
			pattern = set[0].Pattern
		}
	}
	for i := range list {
		m := &list[i]
		if m.ID == key {
			m.Hearth = &HearthUse{Kind: "key"}
			continue
		}
		p, isMade := byID[m.ID]
		if isMade && p.DeleteAt != nil {
			m.Hearth = &HearthUse{Kind: "kept", KeptUntil: p.DeleteAt}
			continue
		}
		// Hearth's own record of the owner first (the assignment is the
		// rule, mailapp owner.go), else a native mailbox connected by hand.
		if isMade {
			m.Hearth = &HearthUse{Kind: "member", Person: nameOr(p.DisplayName, p.Username), Assigned: p.Assigned}
			if p.UserID != nil {
				m.Hearth.UserID = *p.UserID
			}
		} else if o, ok := byAddr[strings.ToLower(m.Address)]; ok {
			m.Hearth = &HearthUse{Kind: "member", Person: personName(o)}
		}
		if isMade && p.UserID != nil && !p.Assigned && pattern != "" {
			local, _, _ := strings.Cut(m.Address, "@")
			m.Hearth.RenameTo = mailprov.RenameOffer(pattern, local, p.NamedFor, nameOr(p.DisplayName, p.Username), p.Username)
		}
	}
	return nil
}

func nameOr(name, username string) string {
	if name != "" {
		return name
	}
	return username
}

func personName(o store.NativeOwnersRow) string { return nameOr(o.DisplayName, o.Username) }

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
// A member's quota changed here is recorded as that person's own
// (mail_provisioned.quota_mb), so the reconcile keeps it; set to the
// settings' quota, the person follows the settings again. A save that
// leaves the quota as the mailbox had it (only an alias changed) records
// nothing: the quota shown may be one the reconcile has not yet moved
// to new settings, and must not be pinned as the person's own. A
// member's name is the person's in Hearth: the reconcile puts it back.
func (s *Service) UpdateMailbox(ctx context.Context, actor audit.Actor, id string, in HostedAccountChange) error {
	was, err := s.updateAccount(ctx, actor, id, "User", "mailbox.change", in)
	if err != nil {
		return err
	}
	if was.QuotaMB() == in.QuotaMB {
		return nil
	}
	q := store.New(s.d.Pool)
	set, err := q.MailProvisioning(ctx)
	if err != nil {
		return err
	}
	own := ptr(int32(in.QuotaMB))
	if len(set) == 1 && int64(set[0].QuotaMb) == in.QuotaMB {
		own = nil
	}
	_, err = q.SetProvisionedQuota(ctx, store.SetProvisionedQuotaParams{RemoteID: id, QuotaMb: own})
	return err
}

func ptr[T any](v T) *T { return &v }

// RenameMailbox gives a mailbox a new address (its local part; the
// domain stays) and keeps the old one as an alias, in one change on the
// mail server: mail to the old address keeps arriving, and the person
// may still send as it. A taken address leaves the mailbox as it is
// (mail_taken). A member's mailbox is followed by Hearth's own records
// (their native mailbox signs in under the new address). The account of
// Hearth's key and a kept mailbox are not renamed.
func (s *Service) RenameMailbox(ctx context.Context, actor audit.Actor, id, name string) (string, error) {
	c, err := s.client()
	if err != nil {
		return "", err
	}
	a, err := s.account(ctx, c, id, "User")
	if err != nil {
		return "", err
	}
	if h, err := s.hearthOf(ctx, c, a); err != nil {
		return "", err
	} else if h != nil && h.Kind == "key" {
		return "", errKeyAccount
	} else if h != nil && h.Kind == "kept" {
		return "", errKeptBox
	}
	local, err := localPart(name)
	if err != nil {
		return "", err
	}
	_, domain, _ := strings.Cut(strings.ToLower(a.Address), "@")
	address := local + "@" + domain
	if local == strings.ToLower(a.Name) {
		return address, nil
	}
	// The aliases it has, without the new address if that was one of
	// them, and the old address added.
	aliases := []aliasJSON{}
	for _, al := range inOrder(a.Aliases) {
		if al.DomainID == a.DomainID && strings.EqualFold(al.Name, local) {
			continue
		}
		aliases = append(aliases, al)
	}
	aliases = append(aliases, aliasJSON{Enabled: true, Name: a.Name, DomainID: a.DomainID})
	patch := map[string]any{"name": local, "aliases": mailprov.AliasList(aliases)}
	if err := c.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{id: patch}}, nil); err != nil {
		return "", s.refusal(ctx, err)
	}
	// The rename is done on the mail server: it is in the audit log
	// before anything else can fail.
	if err := s.record(ctx, actor, "mailbox.rename", address, map[string]any{"from": a.Address}); err != nil {
		return "", err
	}
	if s.d.Prov != nil {
		if err := s.d.Prov.Renamed(ctx, id, address); err != nil {
			// The mail server has the new address; the reconcile makes
			// Hearth's records follow if this did not.
			s.d.Log.ErrorContext(ctx, "mailadmin: Hearth's records did not follow a rename", "address", address, "err", err)
			return "", err
		}
	}
	return address, nil
}

// UpdateGroup changes a group mailbox's name, quota and aliases.
func (s *Service) UpdateGroup(ctx context.Context, actor audit.Actor, id string, in HostedAccountChange) error {
	_, err := s.updateAccount(ctx, actor, id, "Group", "group.change", in)
	return err
}

// It returns the account as it was before the change.
func (s *Service) updateAccount(ctx context.Context, actor audit.Actor, id, kind, op string, in HostedAccountChange) (accountJSON, error) {
	c, err := s.client()
	if err != nil {
		return accountJSON{}, err
	}
	a, err := s.account(ctx, c, id, kind)
	if err != nil {
		return a, err
	}
	names, err := s.domainNames(ctx, c)
	if err != nil {
		return a, err
	}
	aliases, err := mergeAliases(a.Aliases, in.Aliases, names, a.Address)
	if err != nil {
		return a, err
	}
	// Only the disk quota is Hearth's to set: any other quota the console
	// set stays.
	var quota any
	if in.QuotaMB > 0 {
		quota = in.QuotaMB << 20
	}
	patch := map[string]any{"description": description(in.FullName), "quotas/maxDiskQuota": quota, "aliases": aliases}
	if err := c.Call(ctx, "x:Account/set", map[string]any{"update": map[string]any{id: patch}}, nil); err != nil {
		return a, s.refusal(ctx, err)
	}
	return a, s.record(ctx, actor, op, a.Address, map[string]any{"quotaMb": in.QuotaMB, "aliases": in.Aliases})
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
	// Shut with the disabled person whose it was (mailprov access.go), it
	// opens to the new password.
	if err := c.SetSignIn(ctx, id, true); err != nil && !errors.Is(err, mailprov.ErrUnknownMethod) {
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
	if s.d.MailboxRemoved != nil {
		s.d.MailboxRemoved(ctx, a.Address)
	}
	return s.record(ctx, actor, "mailbox.remove", a.Address, nil)
}
