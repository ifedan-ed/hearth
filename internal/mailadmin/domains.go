package mailadmin

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"hearth/internal/audit"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// HostedOverview is the top of Administration, Mailboxes: whether Hearth Mail
// is connected, whether its console opens from here, and the domains it
// hosts.
type HostedOverview struct {
	Connected bool `json:"connected"`
	// Console: the mail server's own console opens through Hearth
	// (POST /admin/mail-console/open). It rides here so the page needs no
	// request of its own to know.
	Console bool           `json:"console"`
	Domains []HostedDomain `json:"domains"`
	// DNSProviders: the provider accounts the server publishes DNS
	// records through; DNSKinds: the providers that can be connected
	// here. Both ride here: the page asks once.
	DNSProviders []DNSProvider `json:"dnsProviders"`
	DNSKinds     []string      `json:"dnsKinds"`
}

// HostedDomain is one domain the mail server hosts, as the admin needs it day
// to day. The server keeps more (certificates, catch-all, branding):
// that is its console's.
type HostedDomain struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// DKIM: the server makes and rotates the signing keys (automatic) or
	// an admin does (manual); DKIMKeys: the keys signing now.
	DKIM     string `json:"dkim" enum:"automatic,manual"`
	DKIMKeys int    `json:"dkimKeys"`
	// DNS: the server publishes the domain's records itself through a DNS
	// provider (automatic), or someone adds them by hand (manual).
	DNS string `json:"dns" enum:"automatic,manual"`
	// DNSProvider: the provider account that publishes them (automatic).
	DNSProvider string `json:"dnsProvider,omitempty"`
	// Publish is where automatic publishing stands: published (nothing
	// waiting), pending (waiting or being tried again), failed (with
	// PublishError, the server's reason); manual for manual DNS.
	Publish      string `json:"publish" enum:"manual,published,pending,failed"`
	PublishError string `json:"publishError,omitempty"`
	// Hearth: Hearth members' mailboxes are on it, new members get theirs
	// on it, or Hearth's key's account is: never switched off or removed
	// here.
	Hearth bool `json:"hearth"`
}

// HostedRecord is one DNS record a domain needs, from the server's zone file.
type HostedRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// HostedRecords are a domain's DNS records: each one, and the whole zone file
// for pasting into a DNS provider that takes one.
type HostedRecords struct {
	Records []HostedRecord `json:"records"`
	Zone    string         `json:"zone"`
}

// domainJSON is x:Domain as read here.
type domainJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsEnabled bool   `json:"isEnabled"`
	DKIM      struct {
		Type string `json:"@type"`
	} `json:"dkimManagement"`
	DNS struct {
		Type     string `json:"@type"`
		ServerID string `json:"dnsServerId"`
	} `json:"dnsManagement"`
}

// taskJSON is an x:Task of type DnsManagement: the domain it publishes
// and where it stands.
type taskJSON struct {
	DomainID string `json:"domainId"`
	Status   struct {
		Type   string `json:"@type"`
		Reason string `json:"failureReason"`
	} `json:"status"`
}

// Overview reads the domains with their DKIM keys and DNS publishing in
// one request to the server (domains, signatures, the key's account, and
// the publishing tasks waiting and failed).
func (s *Service) Overview(ctx context.Context) (HostedOverview, error) {
	out := HostedOverview{Connected: s.d.Client != nil, Console: s.d.Console, Domains: []HostedDomain{}, DNSProviders: []DNSProvider{}, DNSKinds: dnsKinds}
	c, err := s.client()
	if err != nil {
		return out, nil
	}
	key, err := c.KeyAccount(ctx)
	if err != nil {
		return out, s.refusal(ctx, err)
	}
	ref := func(id, method string) map[string]any {
		return map[string]any{"resultOf": id, "name": method, "path": "/ids"}
	}
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Domain/get", ID: "d", Args: map[string]any{"ids": nil,
			"properties": []string{"name", "isEnabled", "dkimManagement", "dnsManagement"}}},
		mailprov.Invocation{Method: "x:DkimSignature/get", ID: "k", Args: map[string]any{"ids": nil, "properties": []string{"domainId", "stage"}}},
		mailprov.Invocation{Method: "x:Account/get", ID: "a", Args: map[string]any{"ids": []string{key}, "properties": []string{"domainId"}}},
		mailprov.Invocation{Method: "x:DnsServer/get", ID: "p", Args: map[string]any{"ids": nil, "properties": dnsServerProps}},
		mailprov.Invocation{Method: "x:Task/query", ID: "tq", Args: map[string]any{"filter": map[string]any{"@type": "DnsManagement"}}},
		mailprov.Invocation{Method: "x:Task/get", ID: "t", Args: map[string]any{"#ids": ref("tq", "x:Task/query")}},
		mailprov.Invocation{Method: "x:Task/query", ID: "fq", Args: map[string]any{"filter": map[string]any{"@type": "DnsManagement", "status": "Failed"}}},
		mailprov.Invocation{Method: "x:Task/get", ID: "f", Args: map[string]any{"#ids": ref("fq", "x:Task/query")}},
	)
	if err != nil {
		return out, s.refusal(ctx, err)
	}
	var doms struct{ List []domainJSON }
	var keys struct {
		List []struct {
			DomainID string `json:"domainId"`
			Stage    string `json:"stage"`
		}
	}
	var keyAcct struct {
		List []struct {
			DomainID string `json:"domainId"`
		}
	}
	var tasks, failed struct{ List []taskJSON }
	var servers struct{ List []dnsServerJSON }
	for id, into := range map[string]any{"d": &doms, "k": &keys, "a": &keyAcct, "t": &tasks, "f": &failed, "p": &servers} {
		if err := json.Unmarshal(r[id], into); err != nil {
			return out, err
		}
	}
	out.DNSProviders = providersOf(servers.List)
	signing := map[string]int{}
	for _, k := range keys.List {
		if k.Stage == "active" {
			signing[k.DomainID]++
		}
	}
	inUse, err := s.hearthDomains(ctx)
	if err != nil {
		return out, err
	}
	for _, a := range keyAcct.List {
		inUse.ids[a.DomainID] = true
	}
	for _, d := range doms.List {
		dom := HostedDomain{ID: d.ID, Name: d.Name, Enabled: d.IsEnabled, DKIM: strings.ToLower(d.DKIM.Type), DKIMKeys: signing[d.ID],
			DNS: strings.ToLower(d.DNS.Type), DNSProvider: d.DNS.ServerID, Hearth: inUse.ids[d.ID] || inUse.names[strings.ToLower(d.Name)]}
		dom.Publish, dom.PublishError = publishState(dom.DNS, d.ID, tasks.List, failed.List)
		out.Domains = append(out.Domains, dom)
	}
	sort.Slice(out.Domains, func(i, j int) bool { return out.Domains[i].Name < out.Domains[j].Name })
	return out, nil
}

// publishState is where a domain's automatic DNS publishing stands, from
// the server's DnsManagement tasks: a failed one wins (with its reason),
// then one waiting or being retried; none left means published.
func publishState(dns, domainID string, waiting, failed []taskJSON) (string, string) {
	if dns != "automatic" {
		return "manual", ""
	}
	for _, t := range failed {
		if t.DomainID == domainID {
			return "failed", t.Status.Reason
		}
	}
	for _, t := range waiting {
		if t.DomainID == domainID {
			return "pending", ""
		}
	}
	return "published", ""
}

// inUse are the domains Hearth's own mailboxes need, by id (the key's
// account) and by name (members' mailboxes, new members' domain).
type inUse struct {
	ids   map[string]bool
	names map[string]bool
}

// hearthDomains are the domains Hearth members' own mailboxes are on and
// the domain new members' mailboxes are made on.
func (s *Service) hearthDomains(ctx context.Context) (inUse, error) {
	q := store.New(s.d.Pool)
	out := inUse{ids: map[string]bool{}, names: map[string]bool{}}
	names, err := q.NativeDomains(ctx)
	if err != nil {
		return out, err
	}
	for _, n := range names {
		out.names[n] = true
	}
	prov, err := q.MailProvisioning(ctx)
	if err != nil {
		return out, err
	}
	for _, p := range prov {
		out.names[p.Domain] = true
	}
	return out, nil
}

// domain reads one domain's name (and that it exists).
func (s *Service) domain(ctx context.Context, c *mailprov.Client, id string) (domainJSON, error) {
	var r struct{ List []domainJSON }
	if err := c.Call(ctx, "x:Domain/get", map[string]any{"ids": []string{id}, "properties": []string{"name", "isEnabled", "dkimManagement", "dnsManagement"}}, &r); err != nil {
		return domainJSON{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 {
		return domainJSON{}, errNotFound
	}
	return r.List[0], nil
}

// domainHearth is whether Hearth's own mailboxes need the domain.
func (s *Service) domainHearth(ctx context.Context, c *mailprov.Client, d domainJSON) (bool, error) {
	used, err := s.hearthDomains(ctx)
	if err != nil {
		return false, err
	}
	if used.names[strings.ToLower(d.Name)] {
		return true, nil
	}
	key, err := c.KeyAccount(ctx)
	if err != nil {
		return false, s.refusal(ctx, err)
	}
	var r struct {
		List []struct {
			DomainID string `json:"domainId"`
		}
	}
	if err := c.Call(ctx, "x:Account/get", map[string]any{"ids": []string{key}, "properties": []string{"domainId"}}, &r); err != nil {
		return false, s.refusal(ctx, err)
	}
	return len(r.List) == 1 && r.List[0].DomainID == d.ID, nil
}

var errDomainHearth = fault.Conflict("mail_domain_hearth", "Hearth members' mailboxes need this domain")

// AddDomain adds a domain to the server with its defaults (DKIM keys made
// and rotated by the server, DNS records added by hand).
func (s *Service) AddDomain(ctx context.Context, actor audit.Actor, name string) (HostedDomain, error) {
	c, err := s.client()
	if err != nil {
		return HostedDomain{}, err
	}
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	var r struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	if err := c.Call(ctx, "x:Domain/set", map[string]any{"create": map[string]any{"d": map[string]any{"name": name}}}, &r); err != nil {
		return HostedDomain{}, s.refusal(ctx, err)
	}
	id := r.Created["d"].ID
	if err := s.record(ctx, actor, "domain.add", name, nil); err != nil {
		return HostedDomain{}, err
	}
	o, err := s.Overview(ctx)
	if err != nil {
		return HostedDomain{}, err
	}
	for _, d := range o.Domains {
		if d.ID == id {
			return d, nil
		}
	}
	return HostedDomain{}, errNotFound
}

// SetDomainEnabled switches a domain on or off (off: the server takes no
// mail for it). A domain Hearth's own mailboxes need is never switched
// off here.
func (s *Service) SetDomainEnabled(ctx context.Context, actor audit.Actor, id string, enabled bool) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	d, err := s.domain(ctx, c, id)
	if err != nil {
		return err
	}
	if !enabled {
		if used, err := s.domainHearth(ctx, c, d); err != nil {
			return err
		} else if used {
			return errDomainHearth
		}
	}
	if err := c.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{id: map[string]any{"isEnabled": enabled}}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "domain.enabled", d.Name, map[string]any{"enabled": enabled})
}

var errDomainNotEmpty = fault.Conflict("mail_domain_not_empty", "Remove the domain's mailboxes, groups and lists first")

// RemoveDomain removes a domain that holds nothing any more: no account
// and no list on it. Its DKIM keys belong to it and go first; anything
// else still naming it (an alias on another domain's mailbox) is the
// server's refusal.
func (s *Service) RemoveDomain(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	d, err := s.domain(ctx, c, id)
	if err != nil {
		return err
	}
	if used, err := s.domainHearth(ctx, c, d); err != nil {
		return err
	} else if used {
		return errDomainHearth
	}
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Account/query", ID: "a", Args: map[string]any{"filter": map[string]any{"domainId": id}, "limit": 1}},
		mailprov.Invocation{Method: "x:MailingList/get", ID: "l", Args: map[string]any{"ids": nil, "properties": []string{"domainId"}}},
		mailprov.Invocation{Method: "x:DkimSignature/query", ID: "k", Args: map[string]any{"filter": map[string]any{"domainId": id}}},
	)
	if err != nil {
		return s.refusal(ctx, err)
	}
	var accts, keys struct{ IDs []string }
	var lists struct {
		List []struct {
			DomainID string `json:"domainId"`
		}
	}
	for k, into := range map[string]any{"a": &accts, "l": &lists, "k": &keys} {
		if err := json.Unmarshal(r[k], into); err != nil {
			return err
		}
	}
	if len(accts.IDs) > 0 {
		return errDomainNotEmpty
	}
	for _, l := range lists.List {
		if l.DomainID == id {
			return errDomainNotEmpty
		}
	}
	calls := []mailprov.Invocation{}
	if len(keys.IDs) > 0 {
		calls = append(calls, mailprov.Invocation{Method: "x:DkimSignature/set", ID: "k", Args: map[string]any{"destroy": keys.IDs}})
	}
	calls = append(calls, mailprov.Invocation{Method: "x:Domain/set", ID: "d", Args: map[string]any{"destroy": []string{id}}})
	if _, err := c.Batch(ctx, calls...); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "domain.remove", d.Name, nil)
}

// DomainRecords are the DNS records the server says the domain needs (its
// dnsZoneFile: MX, SPF, DKIM keys, DMARC, the service records).
func (s *Service) DomainRecords(ctx context.Context, id string) (HostedRecords, error) {
	c, err := s.client()
	if err != nil {
		return HostedRecords{}, err
	}
	var r struct {
		List []struct {
			Zone string `json:"dnsZoneFile"`
		}
	}
	if err := c.Call(ctx, "x:Domain/get", map[string]any{"ids": []string{id}, "properties": []string{"dnsZoneFile"}}, &r); err != nil {
		return HostedRecords{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 {
		return HostedRecords{}, errNotFound
	}
	return HostedRecords{Records: ParseZone(r.List[0].Zone), Zone: r.List[0].Zone}, nil
}

// ParseZone reads the records of a BIND zone file as the mail server
// writes it: one "name IN TYPE value" a line, a long TXT value split in
// quoted parts inside parentheses over several lines. A TXT record's
// parts are joined into the one value a DNS provider's form takes.
func ParseZone(zone string) []HostedRecord {
	out := []HostedRecord{}
	var pending strings.Builder
	open := false
	for _, line := range strings.Split(zone, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		if open {
			pending.WriteString(" " + line)
		} else {
			pending.Reset()
			pending.WriteString(line)
		}
		open = strings.Count(pending.String(), "(") > strings.Count(pending.String(), ")")
		if open {
			continue
		}
		if rec, ok := parseRecord(pending.String()); ok {
			out = append(out, rec)
		}
	}
	return out
}

// parseRecord reads one record's line (parentheses already joined).
func parseRecord(line string) (HostedRecord, bool) {
	f := strings.Fields(line)
	if len(f) < 4 || !strings.EqualFold(f[1], "IN") {
		return HostedRecord{}, false
	}
	name, typ := strings.TrimSuffix(f[0], "."), strings.ToUpper(f[2])
	// The value is what follows the third field, spaces inside it kept.
	rest := line
	for range 3 {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		rest = rest[strings.IndexFunc(rest, unicode.IsSpace):]
	}
	rest = strings.TrimSpace(rest)
	rest = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(rest, "("), ")"))
	if typ == "TXT" {
		// "part one" "part two": one value.
		var b strings.Builder
		in := false
		for _, r := range rest {
			switch {
			case r == '"':
				in = !in
			case in:
				b.WriteRune(r)
			}
		}
		rest = b.String()
	}
	return HostedRecord{Name: name, Type: typ, Value: rest}, true
}
