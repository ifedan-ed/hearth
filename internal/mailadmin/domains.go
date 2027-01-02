package mailadmin

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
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
	// DNSRemovals: removed domains whose published records are being
	// taken out of their zones, or were left there (dnsremoval.go).
	DNSRemovals []DNSRemoval `json:"dnsRemovals"`
}

// HostedDomain is one domain the mail server hosts, as the admin needs it day
// to day. The server keeps more (certificates, branding), which its
// management API alone changes.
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
	// CatchAll is the mailbox that gets mail to the domain's unknown
	// addresses; empty: such mail is refused.
	CatchAll string `json:"catchAll,omitempty"`
}

// HostedRecord is one DNS record a domain needs, from the server's zone file.
type HostedRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// HostedRecords are a domain's DNS records: each one, and the whole zone file
// for pasting into a DNS provider that takes one; and the records the
// server itself put in the zone through a DNS provider.
type HostedRecords struct {
	Records []HostedRecord `json:"records"`
	Zone    string         `json:"zone"`
	// Published: the records the server published itself (Hearth Mail's
	// publishedRecords). With manual DNS they stay in the zone, the
	// admin's to keep.
	Published []HostedRecord `json:"published"`
	// RemovedWithDomain: removing the domain takes Published out of the
	// zone (automatic DNS and something published). Otherwise removing it
	// leaves every record where it is.
	RemovedWithDomain bool `json:"removedWithDomain"`
	// TracksPublished: the mail server keeps the list of what it
	// published (Hearth Mail). Without it there is no list to show and
	// removing a domain asks only the plain question.
	TracksPublished bool `json:"tracksPublished"`
	// Confirm names what removing the domain does to its records now
	// (dnsremoval.go confirmation); the removal sends it back and is
	// refused if that changed in between. Empty without TracksPublished.
	Confirm string `json:"confirm,omitempty"`
}

// domainJSON is x:Domain as read here.
type domainJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsEnabled bool   `json:"isEnabled"`
	CatchAll  string `json:"catchAllAddress"`
	DKIM      struct {
		Type string `json:"@type"`
	} `json:"dkimManagement"`
	DNS struct {
		Type     string `json:"@type"`
		ServerID string `json:"dnsServerId"`
	} `json:"dnsManagement"`
}

// taskJSON is an x:Task of type DnsManagement: the domain it publishes
// and where it stands. A removal (after its domain went) also names the
// domain, its provider account and the records still in the zone.
type taskJSON struct {
	ID       string `json:"id"`
	DomainID string `json:"domainId"`
	Status   struct {
		Type   string `json:"@type"`
		Reason string `json:"failureReason"`
	} `json:"status"`
	DomainName    string                   `json:"domainName"`
	DNSServerID   string                   `json:"dnsServerId"`
	RemoveRecords map[string]publishedJSON `json:"removeRecords"`
}

// Overview reads the domains with their DKIM keys and DNS publishing in
// one request to the server (domains, signatures, the key's account, and
// the publishing tasks waiting and failed).
func (s *Service) Overview(ctx context.Context) (HostedOverview, error) {
	out := HostedOverview{Connected: s.d.Client != nil, Console: s.d.Console, Domains: []HostedDomain{}, DNSProviders: []DNSProvider{}, DNSKinds: dnsKinds, DNSRemovals: []DNSRemoval{}}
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
			"properties": []string{"name", "isEnabled", "dkimManagement", "dnsManagement", "catchAllAddress"}}},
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
	out.DNSRemovals = removalsOf(failed.List, tasks.List)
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
			DNS: strings.ToLower(d.DNS.Type), DNSProvider: d.DNS.ServerID, Hearth: inUse.ids[d.ID] || inUse.names[strings.ToLower(d.Name)], CatchAll: d.CatchAll}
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
			return "failed", publishReason(t.Status.Reason)
		}
	}
	for _, t := range waiting {
		if t.DomainID == domainID {
			return "pending", ""
		}
	}
	return "published", ""
}

// publishReason makes the server's reason for a failed publish short
// enough to read. The server writes one sentence per record it could not
// publish, joined with "; ", each ending in the provider's whole answer,
// so one wrong token came as fifteen copies of the same JSON (seen with
// Cloudflare on 2026-12-05). Here each distinct cause is kept once, in the
// provider's own words where its answer carries them (errors[].message,
// with the innermost error_chain message), followed by how many records
// it stopped. When the causes differ, each also names the first record it
// stopped, so the admin knows which records each one is about. A reason of
// another shape is kept as it is, cut at 300 characters.
func publishReason(raw string) string {
	const apiMark = "API error: "
	type cause struct {
		text, first string
		n           int
	}
	var causes []*cause
	byText := map[string]*cause{}
	for _, part := range sentences(raw) {
		text, first := strings.TrimSpace(part), ""
		if i := strings.LastIndex(text, apiMark); i >= 0 {
			first = recordOf(text[:i])
			text = providerMessage(text[i+len(apiMark):])
		}
		if text == "" {
			continue
		}
		c := byText[text]
		if c == nil {
			c = &cause{text: text, first: first}
			byText[text] = c
			causes = append(causes, c)
		}
		c.n++
	}
	out := make([]string, len(causes))
	for i, c := range causes {
		var notes []string
		if len(causes) > 1 && c.first != "" {
			notes = append(notes, c.first)
		}
		if c.n > 1 {
			notes = append(notes, fmt.Sprintf("%d records", c.n))
		}
		out[i] = c.text
		if len(notes) > 0 {
			out[i] += " (" + strings.Join(notes, ", ") + ")"
		}
	}
	reason := strings.Join(out, "; ")
	if r := []rune(reason); len(r) > 300 {
		reason = string(r[:299]) + "…"
	}
	return reason
}

// sentences splits the server's reason at the "; " that joins its
// sentences, never at one inside a provider's JSON answer (a message
// there may hold "; " itself; split there, half a JSON answer was read as
// a cause of its own). Quotes count only inside braces or brackets: plain
// words may hold a lone quote mark. An answer cut short, its "{" never
// closed, would hide every sentence after it inside its own: that one
// sentence ends at the first "; " after the "{" that never closed, and
// the rest is read again from the start, so the answers after it keep
// their own "; " whole.
func sentences(raw string) []string {
	var parts []string
	depth, quoted, escaped, from, opened := 0, false, false, 0, 0
	for i := 0; i < len(raw); i++ {
		switch ch := raw[i]; {
		case quoted && escaped:
			escaped = false
		case quoted && ch == '\\':
			escaped = true
		case quoted && ch == '"':
			quoted = false
		case quoted:
		case depth > 0 && ch == '"':
			quoted = true
		case ch == '{' || ch == '[':
			if depth == 0 {
				opened = i
			}
			depth++
		case (ch == '}' || ch == ']') && depth > 0:
			depth--
		case depth == 0 && ch == ';' && strings.HasPrefix(raw[i:], "; "):
			parts = append(parts, raw[from:i])
			from = i + 2
			i++
		}
	}
	if depth > 0 || quoted {
		cut := strings.Index(raw[opened:], "; ")
		if cut < 0 {
			return append(parts, raw[from:])
		}
		cut += opened
		return append(append(parts, raw[from:cut]), sentences(raw[cut+2:])...)
	}
	return append(parts, raw[from:])
}

// recordWords finds the record a sentence is about: "Failed to set DNS
// RRSet for a.example.test./CNAME: ..." or "Left the MX records for
// example.test. as they are: ...".
var recordWords = regexp.MustCompile(`\bfor (\S+?)(?:/([A-Za-z]+))?(?:: | as )`)

// recordOf is that record as "name TYPE" (or the name alone), or "".
func recordOf(sentence string) string {
	m := recordWords.FindStringSubmatch(sentence)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimSuffix(m[1], ".") + " " + m[2])
}

// providerMessage reads a provider's answer as the DNS library reports it
// ("BadRequest {json}", "HTTP 403: {json}", or plain words): the
// messages of its errors when the JSON has them, else the text as given.
func providerMessage(answer string) string {
	i := strings.Index(answer, "{")
	if i < 0 {
		return strings.TrimSpace(answer)
	}
	var body struct {
		Errors []struct {
			Message string `json:"message"`
			Chain   []struct {
				Message string `json:"message"`
			} `json:"error_chain"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(answer[i:]), &body) != nil || len(body.Errors) == 0 {
		return strings.TrimSpace(answer)
	}
	var msgs []string
	for _, e := range body.Errors {
		m := e.Message
		if n := len(e.Chain); n > 0 && e.Chain[n-1].Message != "" {
			m += ": " + e.Chain[n-1].Message
		}
		if m != "" {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) == 0 {
		return strings.TrimSpace(answer)
	}
	return strings.Join(msgs, ", ")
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
// and no list on it. Anything else still naming it (an alias on another
// domain's mailbox) is the server's refusal. Hearth Mail removes the
// domain's DKIM keys with it, and only when it goes; a server without that
// has them removed first here.
//
// On a mail server that keeps the list of the records it published,
// confirm is what the admin was shown (HostedRecords.Confirm): the
// domain's DNS is read again just before it goes, and the removal is
// refused with the records as they are now if that changed, or if records
// would be removed and nothing was confirmed. What it removed or left is
// in the audit log.
func (s *Service) RemoveDomain(ctx context.Context, actor audit.Actor, id, confirm string) error {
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
	dns, err := s.domainDNS(ctx, c, id)
	if err != nil {
		return err
	}
	if err := dns.confirmed(confirm); err != nil {
		return err
	}
	calls := []mailprov.Invocation{}
	// A server that keeps the list of what it published (Tracks) is a
	// Hearth Mail that removes the keys itself.
	if len(keys.IDs) > 0 && !dns.Tracks {
		calls = append(calls, mailprov.Invocation{Method: "x:DkimSignature/set", ID: "k", Args: map[string]any{"destroy": keys.IDs}})
	}
	calls = append(calls, mailprov.Invocation{Method: "x:Domain/set", ID: "d", Args: map[string]any{"destroy": []string{id}}})
	if _, err := c.Batch(ctx, calls...); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "domain.remove", d.Name, dns.auditDetails())
}

// DomainRecords are the DNS records the server says the domain needs (its
// dnsZoneFile: MX, SPF, DKIM keys, DMARC, the service records), and the
// ones it published itself (publishedRecords) with what removing the
// domain does to them.
func (s *Service) DomainRecords(ctx context.Context, id string) (HostedRecords, error) {
	c, err := s.client()
	if err != nil {
		return HostedRecords{}, err
	}
	d, err := s.domainDNS(ctx, c, id)
	if err != nil {
		return HostedRecords{}, err
	}
	return d.records(), nil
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
