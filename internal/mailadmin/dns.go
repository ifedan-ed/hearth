package mailadmin

import (
	"context"
	"slices"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/fault"
)

// Automatic DNS publishing from Administration, Mailboxes, Domains: the
// DNS providers the mail server may publish through (its x:DnsServer
// objects), and which one, if any, publishes a domain's records (the
// domain's dnsManagement). The provider's token goes to the mail server
// and stays there: Hearth never asks for it back, stores it, logs it or
// puts it in the audit log.

// DNSProvider is one DNS provider account the mail server publishes
// through. Its token is not part of it.
type DNSProvider struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// NewDNSProvider is a provider to connect: which one, a name to tell two
// accounts of the same provider apart, and its API token.
type NewDNSProvider struct {
	Kind  string `json:"kind" minLength:"1" maxLength:"32"`
	Name  string `json:"name" maxLength:"100"`
	Token string `json:"token" minLength:"1" maxLength:"2048"`
}

// dnsKinds are the providers offered here: every one the mail server
// reaches with a single API token and nothing else (its x:DnsServer
// kinds of that shape), Cloudflare first, then by name. Providers that
// need more than a token (a key pair, a region, an account id) are set
// up in the server's own console.
var dnsKinds = []string{"Cloudflare", "ArvanCloud", "Bunny", "Ddnss", "DeSEC", "DigitalOcean", "Dreamhost", "DuckDns", "Dynu",
	"FreeMyIp", "GandiV5", "Gcore", "Hetzner", "HostingDe", "Hostinger", "Infomaniak", "Ionos", "Ipv64", "Linode", "NameSilo",
	"Netlify", "Ns1", "Safedns", "Scaleway", "Vultr"}

// dnsServerJSON is x:DnsServer as read here: never its secret.
type dnsServerJSON struct {
	ID          string `json:"id"`
	Type        string `json:"@type"`
	Description string `json:"description"`
}

// dnsServerProps are the properties asked of x:DnsServer: the secret is
// not among them, so the server does not send it.
var dnsServerProps = []string{"@type", "description"}

func providersOf(list []dnsServerJSON) []DNSProvider {
	out := []DNSProvider{}
	for _, p := range list {
		out = append(out, DNSProvider{ID: p.ID, Kind: p.Type, Name: p.Description})
	}
	slices.SortFunc(out, func(a, b DNSProvider) int {
		return strings.Compare(strings.ToLower(a.Kind+" "+a.Name), strings.ToLower(b.Kind+" "+b.Name))
	})
	return out
}

var errDNSKind = fault.Invalid("mail_dns_kind", "Choose a DNS provider from the list")

// AddDNSProvider connects a DNS provider account on the mail server with
// its token. The token is in this one request to the server and nowhere
// else.
func (s *Service) AddDNSProvider(ctx context.Context, actor audit.Actor, in NewDNSProvider) (DNSProvider, error) {
	c, err := s.client()
	if err != nil {
		return DNSProvider{}, err
	}
	token, name := strings.TrimSpace(in.Token), strings.TrimSpace(in.Name)
	if !slices.Contains(dnsKinds, in.Kind) {
		return DNSProvider{}, errDNSKind
	}
	if token == "" {
		return DNSProvider{}, fault.Invalid("mail_dns_token", "Enter the provider's token")
	}
	var r struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	if err := c.Call(ctx, "x:DnsServer/set", map[string]any{"create": map[string]any{"p": map[string]any{
		"@type": in.Kind, "description": name, "secret": map[string]any{"@type": "Value", "secret": token}}}}, &r); err != nil {
		return DNSProvider{}, s.refusal(ctx, err)
	}
	out := DNSProvider{ID: r.Created["p"].ID, Kind: in.Kind, Name: name}
	return out, s.record(ctx, actor, "dns.provider.add", providerLabel(out), nil)
}

// RemoveDNSProvider removes a provider account from the mail server. One
// a domain still publishes through is the server's refusal (in use); one
// a removed domain's records are still being taken out through is
// refused here (the server would let it go, and the removal would then
// fail with every record left in the zone).
func (s *Service) RemoveDNSProvider(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	p, err := s.dnsProvider(ctx, id)
	if err != nil {
		return err
	}
	tasks, err := s.dnsTasks(ctx, c)
	if err != nil {
		return err
	}
	if removingThrough(tasks, id) {
		return errProviderRemoving
	}
	if err := c.Call(ctx, "x:DnsServer/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "dns.provider.remove", providerLabel(p), nil)
}

// dnsProvider reads one provider (and that it exists).
func (s *Service) dnsProvider(ctx context.Context, id string) (DNSProvider, error) {
	var r struct{ List []dnsServerJSON }
	if err := s.d.Client.Call(ctx, "x:DnsServer/get", map[string]any{"ids": []string{id}, "properties": dnsServerProps}, &r); err != nil {
		return DNSProvider{}, s.refusal(ctx, err)
	}
	if len(r.List) != 1 {
		return DNSProvider{}, errNotFound
	}
	return providersOf(r.List)[0], nil
}

// providerLabel names a provider in the audit log: its kind and name.
func providerLabel(p DNSProvider) string {
	return strings.TrimSpace(p.Kind + " " + p.Name)
}

// SetDomainDNS chooses how a domain's DNS records are published: by the
// mail server through one of its providers (provider is its id), or by
// hand (provider empty). With a provider the server publishes the
// records it publishes by default (DKIM, SPF, MX, DMARC, the service and
// autoconfiguration records) and keeps them current.
func (s *Service) SetDomainDNS(ctx context.Context, actor audit.Actor, id, provider string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	d, err := s.domain(ctx, c, id)
	if err != nil {
		return err
	}
	dns, details := map[string]any{"@type": "Manual"}, map[string]any{"dns": "manual"}
	if provider != "" {
		p, err := s.dnsProvider(ctx, provider)
		if err != nil {
			return err
		}
		dns, details = map[string]any{"@type": "Automatic", "dnsServerId": provider}, map[string]any{"dns": "automatic", "provider": providerLabel(p)}
	}
	if err := c.Call(ctx, "x:Domain/set", map[string]any{"update": map[string]any{id: map[string]any{"dnsManagement": dns}}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "domain.dns", d.Name, details)
}
