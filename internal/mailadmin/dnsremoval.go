package mailadmin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// What happens to a domain's DNS records when it goes (docs/decisions.md,
// 2026-12-05; Hearth Mail's side in its own decisions of that day). Hearth
// Mail keeps the list of the records it published itself through a DNS
// provider (x:Domain publishedRecords). Removing a domain with automatic
// DNS takes exactly those out of the zone, in a task that runs after the
// domain is gone; with manual DNS (or nothing listed) everything stays and
// is the admin's to keep or delete. Switching to manual deletes nothing:
// mail keeps flowing. A removal that cannot finish keeps the records it
// left (removeRecords) and the reason on its x:Task until an admin runs it
// again or puts it away.

// publishedJSON is one record of the server's lists (publishedRecords,
// removeRecords).
type publishedJSON struct {
	Name  string `json:"name"`
	Type  string `json:"recordType"`
	Value string `json:"value"`
}

// recordsOf reads one of those lists. The server's list type is a JSON
// object keyed by position ("0", "1", ... "10"), not an array: the
// records are put back in that order, numerically (a string sort would put
// "10" before "2").
func recordsOf(list map[string]publishedJSON) []HostedRecord {
	keys := make([]string, 0, len(list))
	for k := range list {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, errA := strconv.Atoi(keys[i])
		b, errB := strconv.Atoi(keys[j])
		if errA != nil || errB != nil {
			return keys[i] < keys[j]
		}
		return a < b
	})
	out := make([]HostedRecord, 0, len(keys))
	for _, k := range keys {
		r := list[k]
		out = append(out, HostedRecord{Name: r.Name, Type: r.Type, Value: r.Value})
	}
	return out
}

// domainDNS is a domain's DNS as removing it would find it now: the
// records it needs (the zone file) and, on a mail server that keeps it,
// the list of what the server published and whether removing the domain
// takes those out (automatic DNS) or leaves them.
type domainDNS struct {
	Zone string
	// Tracks: the server answered a publishedRecords list at all (an
	// empty one included). A server without the feature leaves the
	// property out; that is the one check, made here.
	Tracks    bool
	Removes   bool
	Published []HostedRecord
	Provider  string
}

// domainDNS reads it. The domain is asked for every property, not a list
// of them: a server without the list refuses publishedRecords by name.
func (s *Service) domainDNS(ctx context.Context, c *mailprov.Client, id string) (domainDNS, error) {
	var r struct {
		List []struct {
			Zone string `json:"dnsZoneFile"`
			DNS  struct {
				Type     string `json:"@type"`
				ServerID string `json:"dnsServerId"`
			} `json:"dnsManagement"`
			Published *map[string]publishedJSON `json:"publishedRecords"`
		}
	}
	if err := c.Call(ctx, "x:Domain/get", map[string]any{"ids": []string{id}}, &r); err != nil {
		return domainDNS{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 {
		return domainDNS{}, errNotFound
	}
	d := r.List[0]
	out := domainDNS{Zone: d.Zone, Tracks: d.Published != nil, Published: []HostedRecord{}}
	if out.Tracks {
		out.Published = recordsOf(*d.Published)
		out.Removes = d.DNS.Type == "Automatic" && len(out.Published) > 0
	}
	if out.Removes {
		out.Provider = d.DNS.ServerID
	}
	return out, nil
}

// records is the domain's records as the page shows them.
func (d domainDNS) records() HostedRecords {
	return HostedRecords{Records: ParseZone(d.Zone), Zone: d.Zone, Published: d.Published, RemovedWithDomain: d.Removes,
		TracksPublished: d.Tracks, Confirm: d.confirmation()}
}

// confirmation names what removing the domain does to its records: which
// way they go, through which provider account (a removal runs through the
// domain's account at the moment it goes; switched to another, the same
// list would go elsewhere) and which records. The same answer twice means
// nothing changed in between. Empty on a server without the list.
func (d domainDNS) confirmation() string {
	if !d.Tracks {
		return ""
	}
	h := sha256.New()
	way := "left\n"
	if d.Removes {
		way = "removed\n" + d.Provider + "\n"
	}
	h.Write([]byte(way))
	for _, r := range d.Published {
		h.Write([]byte(r.Name + "\t" + r.Type + "\t" + r.Value + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

var errRecordsChanged = fault.Conflict("mail_dns_records_changed", "The domain's DNS records changed")

// confirmed refuses a removal the admin did not see as it is now: a
// confirmation that no longer matches, or none where records would be
// removed. The refusal carries the records as they are now. A server
// without the list removes nothing, so there is nothing to confirm.
func (d domainDNS) confirmed(confirm string) error {
	if !d.Tracks || confirm == d.confirmation() || (confirm == "" && !d.Removes) {
		return nil
	}
	return errRecordsChanged.With(d.records())
}

// auditDetails say what removing the domain did to its records: removed
// (with the provider account they were removed through) or left, and
// which. Nothing on a server without the list.
func (d domainDNS) auditDetails() map[string]any {
	if !d.Tracks {
		return nil
	}
	if d.Removes {
		return map[string]any{"dns": "removed", "provider": d.Provider, "records": auditRecords(d.Published)}
	}
	return map[string]any{"dns": "left", "records": auditRecords(d.Published)}
}

// auditRecords are records as the audit log keeps them: name, type and
// value. They are public DNS data; no secret is among them.
func auditRecords(list []HostedRecord) []map[string]string {
	out := make([]map[string]string, 0, len(list))
	for _, r := range list {
		out = append(out, map[string]string{"name": r.Name, "type": r.Type, "value": r.Value})
	}
	return out
}

// DNSRemoval is a removed domain's records being taken out of its zone, or
// left there by a removal that gave up.
type DNSRemoval struct {
	ID     string `json:"id"`
	Domain string `json:"domain"`
	// State: pending (waiting, or to be tried again), failed (given up:
	// Left stays in the zone until someone acts).
	State string `json:"state" enum:"pending,failed"`
	// Reason: why the last run failed, in one short line.
	Reason string `json:"reason,omitempty"`
	// Left: the records still in the zone.
	Left []HostedRecord `json:"left"`
}

// isRemoval tells a removal from a publish: only a removal names its
// domain (the domain is gone, so its id resolves to nothing).
func (t taskJSON) isRemoval() bool { return t.DomainName != "" }

// removalsOf are the removal tasks among the server's DnsManagement tasks,
// each once (the waiting and the failed lists may both hold one), by
// domain name.
func removalsOf(lists ...[]taskJSON) []DNSRemoval {
	out := []DNSRemoval{}
	seen := map[string]bool{}
	for _, list := range lists {
		for _, t := range list {
			if !t.isRemoval() || seen[t.ID] {
				continue
			}
			seen[t.ID] = true
			r := DNSRemoval{ID: t.ID, Domain: t.DomainName, State: "pending", Reason: shortReason(t.Status.Reason), Left: recordsOf(t.RemoveRecords)}
			if t.Status.Type == "Failed" {
				r.State = "failed"
			}
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Domain < out[j].Domain })
	return out
}

// providerSentences start the lines of a reason that end in the record
// sets they hit (Hearth Mail's task_manager/dns/failure.rs).
var providerSentences = []string{"The DNS provider ", "Left as it is"}

// maxReason is the longest reason shown in the list.
const maxReason = 160

// shortReason is a removal's reason in one short line. The server's text is
// "<N> DNS records of <domain> were left in the zone", then one line per
// cause ending in the record sets it hit, then "Not tried after that: ...".
// The count and the record sets are in the list already, so the line
// shown is the first cause without them: "The DNS provider refused the
// credentials (HTTP 403: Invalid access token)".
func shortReason(reason string) string {
	lines := strings.Split(strings.TrimSpace(reason), "\n")
	line := lines[0]
	if len(lines) > 1 && strings.HasSuffix(line, " were left in the zone") {
		line = lines[1]
	}
	for _, s := range providerSentences {
		if !strings.HasPrefix(line, s) {
			continue
		}
		// "<sentence> (<detail>): <records>" or "<sentence>: <records>".
		if i := strings.LastIndex(line, "): "); i >= 0 {
			line = line[:i+1]
		} else if i := strings.Index(line, ": "); i >= 0 {
			line = line[:i]
		}
		break
	}
	if r := []rune(line); len(r) > maxReason {
		line = string(r[:maxReason-1]) + "…"
	}
	return line
}

// dnsRemoval reads one removal task.
func (s *Service) dnsRemoval(ctx context.Context, c *mailprov.Client, id string) (taskJSON, error) {
	var r struct{ List []taskJSON }
	if err := c.Call(ctx, "x:Task/get", map[string]any{"ids": []string{id}}, &r); err != nil {
		return taskJSON{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 || !r.List[0].isRemoval() {
		return taskJSON{}, errNotFound
	}
	return r.List[0], nil
}

var errRemovalRunning = fault.Conflict("mail_dns_removal_running", "Not failed")

// failedRemoval reads a removal that gave up: only those are run again or
// put away here (a waiting one runs on its own).
func (s *Service) failedRemoval(ctx context.Context, c *mailprov.Client, id string) (taskJSON, error) {
	t, err := s.dnsRemoval(ctx, c, id)
	if err != nil {
		return t, err
	}
	if t.Status.Type != "Failed" {
		return t, errRemovalRunning
	}
	return t, nil
}

// RetryDNSRemoval runs a failed removal again now, for the records it
// left (say, after the provider's token was fixed).
func (s *Service) RetryDNSRemoval(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	t, err := s.failedRemoval(ctx, c, id)
	if err != nil {
		return err
	}
	due := time.Now().UTC().Format(time.RFC3339)
	if err := c.Call(ctx, "x:Task/set", map[string]any{"update": map[string]any{id: map[string]any{
		"status": map[string]any{"@type": "Pending", "due": due}}}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "dns.removal.retry", t.DomainName, map[string]any{"provider": t.DNSServerID,
		"records": auditRecords(recordsOf(t.RemoveRecords)), "reason": shortReason(t.Status.Reason)})
}

// DismissDNSRemoval puts a failed removal away: its records stay in the
// zone, for the admin to delete by hand.
func (s *Service) DismissDNSRemoval(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	t, err := s.failedRemoval(ctx, c, id)
	if err != nil {
		return err
	}
	if err := c.Call(ctx, "x:Task/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	// What stays in the zone for good, and why: the admin deletes it by hand.
	return s.record(ctx, actor, "dns.removal.dismiss", t.DomainName, map[string]any{"provider": t.DNSServerID,
		"left": auditRecords(recordsOf(t.RemoveRecords)), "reason": shortReason(t.Status.Reason)})
}

var errProviderRemoving = fault.Conflict("mail_dns_removing", "Records are still being removed through it")

// removingThrough is whether a removal that has not given up still needs
// the provider account: without it the removal fails for good with every
// record left behind.
func removingThrough(tasks []taskJSON, provider string) bool {
	return slices.ContainsFunc(tasks, func(t taskJSON) bool {
		return t.isRemoval() && t.DNSServerID == provider && t.Status.Type != "Failed"
	})
}

// dnsTasks are the server's DnsManagement tasks, every state.
func (s *Service) dnsTasks(ctx context.Context, c *mailprov.Client) ([]taskJSON, error) {
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:Task/query", ID: "q", Args: map[string]any{"filter": map[string]any{"@type": "DnsManagement"}}},
		mailprov.Invocation{Method: "x:Task/get", ID: "t", Args: map[string]any{"#ids": map[string]any{"resultOf": "q", "name": "x:Task/query", "path": "/ids"}}},
	)
	if err != nil {
		return nil, s.refusal(ctx, err)
	}
	var tasks struct{ List []taskJSON }
	if err := json.Unmarshal(r["t"], &tasks); err != nil {
		return nil, err
	}
	return tasks.List, nil
}
