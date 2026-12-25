package mailadmin

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/textproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mail"
	"hearth/internal/mailprov"
)

// Outgoing mail (Administration, Mailboxes, Outgoing mail): whether people's mail
// goes from Hearth Mail straight to each recipient's server or through an
// SMTP relay (Amazon SES, Mailgun, a provider's server), for every sending
// domain or for chosen ones. As with Limits, nothing is kept in Hearth:
// the page reads and writes Hearth Mail's own objects.
//
// Hearth Mail picks a route (x:MtaRoute) for each recipient with the
// expression x:MtaOutboundStrategy route. This page's is: mail to a
// mailbox here stays here; then one rule per chosen domain, naming its
// relay by the sender's domain; then, for everything else, the relay for
// all domains, or the server's own delivery. A relay is one route, named
// relayPrefix and a number. An expression of any other shape was written
// by hand: it is shown, and replaced only when the admin says so.

// relayPrefix starts the names of the routes this page makes on Hearth
// Mail; relayTLS names the TLS strategy they share.
const (
	relayPrefix = "hearth-relay-"
	relayTLS    = "hearth-relay"
)

// maxRelays is how many relays the page keeps.
const maxRelays = 20

// MailRelay is a relay as the page shows it: never its password, only
// whether one is saved.
type MailRelay struct {
	// Name is the relay's own on the mail server, which a save gives back.
	Name   string `json:"name"`
	Server string `json:"server"`
	Port   int    `json:"port"`
	// Security: starttls (port 587), or tls from the first byte (465).
	Security    string `json:"security" enum:"starttls,tls"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
	// AllDomains: every sending domain no other relay names.
	AllDomains bool `json:"allDomains"`
	// Domains are the sending domains that go through it, without
	// AllDomains.
	Domains []string `json:"domains"`
}

// MailOutgoing is how people's mail leaves the server.
type MailOutgoing struct {
	// Relays: none, and all mail goes directly.
	Relays []MailRelay `json:"relays"`
	// Domains are the server's own, to choose from.
	Domains []string `json:"domains"`
	// Rules is the server's routing when it was set by hand in another
	// shape, a line for each rule; the relays are not read then.
	Rules []string `json:"rules,omitempty"`
}

// MailRelayServer is a relay's connection as typed.
type MailRelayServer struct {
	Server   string `json:"server" maxLength:"255"`
	Port     int    `json:"port"`
	Security string `json:"security" enum:"starttls,tls"`
	Username string `json:"username,omitempty" maxLength:"512"`
	// Password: empty keeps the saved one.
	Password string `json:"password,omitempty" maxLength:"4096"`
}

// MailRelayInput is a relay as typed.
type MailRelayInput struct {
	MailRelayServer
	// Name of a saved relay; empty for a new one.
	Name       string   `json:"name,omitempty" maxLength:"64"`
	AllDomains bool     `json:"allDomains"`
	Domains    []string `json:"domains,omitempty" maxItems:"1000"`
}

// MailOutgoingChange is what Save sends: every relay there shall be.
type MailOutgoingChange struct {
	Relays []MailRelayInput `json:"relays" maxItems:"20"`
	// Replace agrees to replace routing set by hand.
	Replace bool `json:"replace,omitempty"`
}

// MailRelayTest is what Test connection found.
type MailRelayTest struct {
	// Connected: the relay answered over TLS, and took the login if one was
	// tried.
	Connected bool `json:"connected"`
	// SignedIn: a login was tried and taken. It is not tried without a
	// password typed: the server never gives the saved one back.
	SignedIn bool `json:"signedIn"`
	// Error is why not, in plain words.
	Error string `json:"error,omitempty"`
}

// expression is one of Hearth Mail's: rules in order, then the value when
// none matches.
type expression struct {
	Match map[string]rule `json:"match"`
	Else  string          `json:"else"`
}

type rule struct {
	If   string `json:"if"`
	Then string `json:"then"`
}

// expr is the expression with these rules.
func expr(otherwise string, rules ...rule) expression {
	e := expression{map[string]rule{}, otherwise}
	for i, r := range rules {
		e.Match[strconv.Itoa(i)] = r
	}
	return e
}

func (e expression) equal(o expression) bool { return slices.Equal(e.lines(), o.lines()) }

// lines is the expression to read: a line for each rule, in order, and one
// for the rest.
func (e expression) lines() []string {
	out := []string{}
	for i := range len(e.Match) {
		r := e.Match[strconv.Itoa(i)]
		out = append(out, r.If+": "+r.Then)
	}
	return append(out, "else: "+e.Else)
}

// Hearth Mail's default rules and values (its MtaOutboundStrategy).
var (
	localRule   = rule{"is_local_domain(rcpt_domain)", "'local'"}
	retryRule   = rule{"retry_num > 0 && last_error == 'tls'", "'invalid-tls'"}
	directRoute = "'mx'"
	directTLS   = expr("'default'", retryRule)
)

// senderRe is this page's rule for one sending domain.
var senderRe = regexp.MustCompile(`^sender_domain == '([^']+)'$`)

// routeFor is the route expression for these relays; none is the server's
// default.
func routeFor(relays []MailRelay) expression {
	rules, otherwise := []rule{localRule}, directRoute
	for _, r := range relays {
		if r.AllDomains {
			otherwise = "'" + r.Name + "'"
		}
		for _, d := range r.Domains {
			rules = append(rules, rule{"sender_domain == '" + d + "'", "'" + r.Name + "'"})
		}
	}
	return expr(otherwise, rules...)
}

// tlsFor is the TLS expression beside a route expression of this page's:
// what goes to a relay uses relayTLS, which takes no unencrypted link and
// no certificate that does not check. The default, made for other people's
// servers, falls back to both, and a relay is sent a password.
func tlsFor(route expression) expression {
	if route.Else != directRoute {
		return expr("'" + relayTLS + "'")
	}
	rules := []rule{}
	for i := 1; i < len(route.Match); i++ {
		rules = append(rules, rule{route.Match[strconv.Itoa(i)].If, "'" + relayTLS + "'"})
	}
	return expr(directTLS.Else, append(rules, retryRule)...)
}

// routing is what the server holds of all this.
type routing struct {
	route, tls expression
	// routes are the server's routes with relayPrefix, by name.
	routes map[string]routeObject
	// tlsID is the TLS strategy named relayTLS, "" for none.
	tlsID string
	// domains are the server's own, their aliases too, sorted.
	domains []string
}

type routeObject struct {
	ID          string  `json:"id"`
	Type        string  `json:"@type"`
	Name        string  `json:"name"`
	Address     string  `json:"address"`
	Port        int     `json:"port"`
	ImplicitTLS bool    `json:"implicitTls"`
	Username    *string `json:"authUsername"`
	Secret      struct {
		Type string `json:"@type"`
	} `json:"authSecret"`
}

func (o routeObject) hasPassword() bool { return o.Secret.Type != "" && o.Secret.Type != "None" }

// relays reads the route expression back as this page's relays, by name;
// ok is false for one it did not write.
func (r routing) relays() (out []MailRelay, ok bool) {
	if r.route.Match["0"] != localRule {
		return nil, false
	}
	byName := map[string]*MailRelay{}
	relay := func(then string) *MailRelay {
		name := strings.Trim(then, "'")
		o, known := r.routes[name]
		if !known || o.Type != "Relay" {
			return nil
		}
		if byName[name] == nil {
			m := MailRelay{Name: name, Server: o.Address, Port: o.Port, Security: mail.TLSStartTLS, HasPassword: o.hasPassword(), Domains: []string{}}
			if o.ImplicitTLS {
				m.Security = mail.TLSImplicit
			}
			if o.Username != nil {
				m.Username = *o.Username
			}
			byName[name] = &m
		}
		return byName[name]
	}
	for i := 1; i < len(r.route.Match); i++ {
		x := r.route.Match[strconv.Itoa(i)]
		domain, m := senderRe.FindStringSubmatch(x.If), relay(x.Then)
		if domain == nil || m == nil {
			return nil, false
		}
		m.Domains = append(m.Domains, domain[1])
	}
	if r.route.Else != directRoute {
		m := relay(r.route.Else)
		if m == nil {
			return nil, false
		}
		m.AllDomains = true
	}
	out = []MailRelay{}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		out = append(out, *byName[name])
	}
	// A shape this page does not write (a relay for all domains with a rule
	// of its own as well) reads as set by hand.
	for _, m := range out {
		if m.AllDomains && len(m.Domains) > 0 {
			return nil, false
		}
	}
	return out, true
}

func readRouting(ctx context.Context, c *mailprov.Client) (routing, error) {
	out := routing{routes: map[string]routeObject{}, domains: []string{}}
	r, err := c.Batch(ctx,
		mailprov.Invocation{Method: "x:MtaOutboundStrategy/get", ID: "s", Args: map[string]any{"ids": []string{"singleton"}, "properties": []string{"route", "tls"}}},
		mailprov.Invocation{Method: "x:MtaRoute/get", ID: "r", Args: map[string]any{"ids": nil}},
		mailprov.Invocation{Method: "x:MtaTlsStrategy/get", ID: "t", Args: map[string]any{"ids": nil}},
		mailprov.Invocation{Method: "x:Domain/get", ID: "d", Args: map[string]any{"ids": nil, "properties": []string{"name", "aliases"}}})
	if err != nil {
		return out, err
	}
	var strategies struct {
		List []struct{ Route, TLS expression }
	}
	var routes, tls struct{ List []routeObject }
	var domains struct {
		List []struct {
			Name    string
			Aliases map[string]bool
		}
	}
	if err := errors.Join(json.Unmarshal(r["s"], &strategies), json.Unmarshal(r["r"], &routes), json.Unmarshal(r["t"], &tls), json.Unmarshal(r["d"], &domains)); err != nil {
		return out, err
	}
	if len(strategies.List) != 1 {
		return out, errors.New("x:MtaOutboundStrategy: no singleton")
	}
	out.route, out.tls = strategies.List[0].Route, strategies.List[0].TLS
	for _, x := range routes.List {
		if strings.HasPrefix(x.Name, relayPrefix) {
			out.routes[x.Name] = x
		}
	}
	for _, x := range tls.List {
		if x.Name == relayTLS {
			out.tlsID = x.ID
		}
	}
	for _, d := range domains.List {
		out.domains = append(append(out.domains, d.Name), slices.Collect(maps.Keys(d.Aliases))...)
	}
	slices.Sort(out.domains)
	return out, nil
}

// Outgoing reads how people's mail leaves the server.
func (s *Service) Outgoing(ctx context.Context) (MailOutgoing, error) {
	c, err := s.client()
	if err != nil {
		return MailOutgoing{}, err
	}
	now, err := readRouting(ctx, c)
	if err != nil {
		return MailOutgoing{}, s.refusal(ctx, err)
	}
	relays, ok := now.relays()
	if !ok {
		return MailOutgoing{Relays: []MailRelay{}, Domains: now.domains, Rules: now.route.lines()}, nil
	}
	return MailOutgoing{Relays: relays, Domains: now.domains}, nil
}

var errCustomRoute = fault.Conflict("mail_route_custom", "The mail server's routing was set by hand")

// SetOutgoing changes how people's mail leaves the server, at once: every
// relay there shall be, none for all mail directly.
func (s *Service) SetOutgoing(ctx context.Context, actor audit.Actor, in MailOutgoingChange) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	for i := range in.Relays {
		if err := checkRelay(&in.Relays[i].MailRelayServer); err != nil {
			return err
		}
	}
	now, err := readRouting(ctx, c)
	if err != nil {
		return s.refusal(ctx, err)
	}
	if _, ok := now.relays(); !ok && !in.Replace {
		return errCustomRoute
	}
	if err := checkRelays(in.Relays, now); err != nil {
		return err
	}
	why, err := writeRouting(ctx, c, now, in.Relays)
	if err != nil {
		return s.refusal(ctx, err)
	}
	saved := []map[string]any{}
	for _, r := range in.Relays {
		saved = append(saved, map[string]any{"server": r.Server, "port": r.Port, "security": r.Security, "username": r.Username,
			"passwordChanged": r.Password != "", "allDomains": r.AllDomains, "domains": r.Domains})
	}
	if err := s.record(ctx, actor, "outgoing.set", "outgoing", map[string]any{"relays": saved}); err != nil {
		return err
	}
	if why != "" {
		return fault.New(502, "mail_not_applied", why)
	}
	return nil
}

// checkRelays checks the relays beside each other and against what the
// server holds, and names the new ones.
func checkRelays(relays []MailRelayInput, now routing) error {
	if len(relays) > maxRelays {
		return fault.Invalid("relays", fmt.Sprintf("At most %d relays", maxRelays))
	}
	taken, all := map[string]bool{}, false
	names := map[string]bool{}
	for i := range relays {
		r := &relays[i]
		saved, known := now.routes[r.Name]
		if r.Name != "" && (!known || saved.Type != "Relay" || names[r.Name]) {
			return fault.Conflict("mail_relay_gone", "The relays changed meanwhile: open Outgoing mail again")
		}
		names[r.Name] = true
		if r.Username != "" && r.Password == "" {
			if !saved.hasPassword() {
				return fault.Invalid("password", "Password: needed with a user name")
			}
			// The saved password belongs to the server it was typed for.
			if r.Server != saved.Address {
				return fault.Invalid("password", "Password: type it again for the new server")
			}
		}
		if r.AllDomains {
			if all {
				return fault.Invalid("domains", "Only one relay can take all domains")
			}
			all, r.Domains = true, nil
			continue
		}
		if len(r.Domains) == 0 {
			return fault.Invalid("domains", "Choose the domains of "+r.Server)
		}
		for j, d := range r.Domains {
			d = strings.ToLower(strings.TrimSpace(d))
			r.Domains[j] = d
			switch {
			case !slices.Contains(now.domains, d):
				return fault.Invalid("domains", "Not a domain of the mail server: "+d)
			case taken[d]:
				return fault.Invalid("domains", d+" is chosen twice")
			}
			taken[d] = true
		}
	}
	n := 1
	for i := range relays {
		for relays[i].Name == "" {
			name := relayPrefix + strconv.Itoa(n)
			if _, used := now.routes[name]; !used {
				relays[i].Name = name
			}
			n++
		}
	}
	return nil
}

// writeRouting makes the server's objects those of relays, in three
// requests: the relays, then the expressions that name them, then the
// removal of relays gone, so the routing never names a relay the server
// refused or lost. The answer is why the settings are not running, ""
// when they are.
func writeRouting(ctx context.Context, c *mailprov.Client, now routing, relays []MailRelayInput) (string, error) {
	const made = "Set in Hearth (Outgoing mail)"
	create, update := map[string]any{}, map[string]any{}
	keep, want := map[string]bool{}, []MailRelay{}
	for _, r := range relays {
		keep[r.Name] = true
		want = append(want, MailRelay{Name: r.Name, AllDomains: r.AllDomains, Domains: r.Domains})
		o := map[string]any{"address": r.Server, "port": r.Port, "implicitTls": r.Security == mail.TLSImplicit}
		switch {
		case r.Username == "":
			o["authUsername"], o["authSecret"] = nil, map[string]any{"@type": "None"}
		case r.Password != "":
			o["authUsername"], o["authSecret"] = r.Username, map[string]any{"@type": "Value", "secret": r.Password}
		default:
			o["authUsername"] = r.Username
		}
		if saved, known := now.routes[r.Name]; known {
			update[saved.ID] = o
		} else {
			o["@type"], o["name"], o["description"] = "Relay", r.Name, made
			create[r.Name] = o
		}
	}
	first, last := []mailprov.Invocation{}, []mailprov.Invocation{}
	if len(relays) > 0 {
		first = append(first, mailprov.Invocation{Method: "x:MtaRoute/set", ID: "r", Args: map[string]any{"create": create, "update": update}})
		if now.tlsID == "" {
			first = append(first, mailprov.Invocation{Method: "x:MtaTlsStrategy/set", ID: "t", Args: map[string]any{"create": map[string]any{"t": map[string]any{
				"name": relayTLS, "description": made, "startTls": "require", "allowInvalidCerts": false}}}})
		}
	} else if now.tlsID != "" {
		last = append(last, mailprov.Invocation{Method: "x:MtaTlsStrategy/set", ID: "t", Args: map[string]any{"destroy": []string{now.tlsID}}})
	}
	gone := []string{}
	for name, o := range now.routes {
		if !keep[name] {
			gone = append(gone, o.ID)
		}
	}
	if len(gone) > 0 {
		last = append(last, mailprov.Invocation{Method: "x:MtaRoute/set", ID: "r", Args: map[string]any{"destroy": gone}})
	}
	// TLS rules written by hand (neither the default nor this page's) are
	// left as they are.
	route := routeFor(want)
	patch := map[string]any{"route": route}
	if now.tls.equal(directTLS) || now.tls.equal(tlsFor(now.route)) {
		patch["tls"] = tlsFor(route)
	}
	middle := []mailprov.Invocation{{Method: "x:MtaOutboundStrategy/set", ID: "s", Args: map[string]any{"update": map[string]any{"singleton": patch}}}}
	why := ""
	for _, calls := range [][]mailprov.Invocation{first, middle, last} {
		if len(calls) == 0 {
			continue
		}
		r, err := c.Batch(ctx, calls...)
		if err != nil {
			return "", err
		}
		if why == "" {
			why = notApplied(r)
		}
	}
	return why, nil
}

// hostRe is a server's name; an IP address is taken too.
var hostRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$`)

// checkRelay tidies what was typed and refuses what cannot be a relay,
// naming the field.
func checkRelay(r *MailRelayServer) error {
	r.Server = strings.ToLower(strings.TrimSpace(r.Server))
	r.Username = strings.TrimSpace(r.Username)
	switch {
	case !hostRe.MatchString(r.Server) && net.ParseIP(r.Server) == nil:
		return fault.Invalid("server", "Server: a name such as smtp.example.org")
	case r.Port < 1 || r.Port > 65535:
		return fault.Invalid("port", "Port: from 1 to 65535")
	case r.Security != mail.TLSStartTLS && r.Security != mail.TLSImplicit:
		return fault.Invalid("security", "Security: STARTTLS or TLS")
	case strings.ContainsAny(r.Username+r.Password, "\r\n\x00"):
		return fault.Invalid("username", "User name and password: one line each")
	case r.Username == "" && r.Password != "":
		return fault.Invalid("username", "User name: needed with a password")
	}
	return nil
}

// TestOutgoing connects to a relay from Hearth's server and signs in,
// sending nothing.
func (s *Service) TestOutgoing(ctx context.Context, in MailRelayServer) (MailRelayTest, error) {
	if _, err := s.client(); err != nil {
		return MailRelayTest{}, err
	}
	if err := checkRelay(&in); err != nil {
		return MailRelayTest{}, err
	}
	cfg := mail.Config{Host: in.Server, Port: in.Port, TLS: in.Security, Timeout: 15 * time.Second}
	if in.Password != "" {
		cfg.Username, cfg.Password = in.Username, in.Password
	}
	if err := mail.New(cfg).SignIn(ctx); err != nil {
		return MailRelayTest{Error: relayFailure(in, err)}, nil
	}
	return MailRelayTest{Connected: true, SignedIn: cfg.Username != ""}, nil
}

// relayFailure is a failed connection in plain words.
func relayFailure(in MailRelayServer, err error) string {
	at := fmt.Sprintf("%s on port %d", in.Server, in.Port)
	var (
		dns   *net.DNSError
		cert  *tls.CertificateVerificationError
		plain tls.RecordHeaderError
		said  *textproto.Error
		slow  net.Error
	)
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return "No server is called " + in.Server
	case errors.Is(err, mail.ErrNoStartTLS):
		return at + " does not offer STARTTLS"
	case errors.Is(err, mail.ErrNoLogin):
		return at + " takes no user name and password"
	case errors.As(err, &cert):
		return "The certificate of " + in.Server + " is not valid: " + cert.Err.Error()
	case errors.As(err, &plain):
		return at + " does not start with TLS"
	case errors.As(err, &said):
		words := fmt.Sprintf("%d %s", said.Code, strings.ReplaceAll(said.Msg, "\n", " "))
		if said.Code == 535 || said.Code == 534 {
			return "The user name or password was refused: " + words
		}
		return in.Server + " answered: " + words
	case errors.Is(err, syscall.ECONNREFUSED):
		return at + " refused the connection"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &slow) && slow.Timeout(), errors.Is(err, net.ErrClosed):
		return at + " did not answer"
	}
	return "Could not connect to " + at
}
