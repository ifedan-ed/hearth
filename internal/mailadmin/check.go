package mailadmin

import (
	"context"

	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"hearth/internal/mailprov"
)

// Will others accept our mail (Administration, Mailboxes, Mail flow): one
// press asks what the rest of the internet sees of a domain. The domain's
// DNS records are looked up here and compared with what the mail server
// says they must be (its dnsZoneFile); what only the sending server can
// ask (its own address's reverse name, whether SPF allows it, the block
// lists, its certificate, the MTA-STS policy as others fetch it) comes
// from the server's own check of itself (hearth-mail:DeliverabilityReport),
// run anew by the press. Each point gets a plain verdict, and the records
// to set where one is wrong or missing.

// DomainCheck is what one press found.
type DomainCheck struct {
	Domain string       `json:"domain"`
	At     time.Time    `json:"at"`
	Points []CheckPoint `json:"points"`
	// ServerAt is when the mail server last looked at itself: it does so
	// at most every ten minutes, so it may be older than the press.
	ServerAt *time.Time `json:"serverAt,omitempty"`
}

// CheckPoint is one thing others look at before they accept mail.
type CheckPoint struct {
	Point string `json:"point" enum:"mx,spf,dkim,dmarc,reverse,certificate,mtasts,autoconfig,blocklists"`
	// Verdict: ok; warn (mail is accepted, something could be better); bad
	// (mail may be refused or go to spam); unknown (could not be asked).
	Verdict string `json:"verdict" enum:"ok,warn,bad,unknown"`
	Text    string `json:"text"`
	// Set are the DNS records to set, exactly as they must be.
	Set []HostedRecord `json:"set"`
	// Lists are the block lists the server or the domain is on.
	Lists []BlockListing `json:"lists"`
}

// BlockListing is one block list that names the server or the domain.
type BlockListing struct {
	List    string `json:"list"`
	What    string `json:"what"`
	Meaning string `json:"meaning,omitempty"`
	// Lookup is the list's own page, where a removal is asked for.
	Lookup string `json:"lookup,omitempty"`
}

// reportJSON is hearth-mail:DeliverabilityReport as read here: one
// sending server's last look at itself.
type reportJSON struct {
	CheckedAt time.Time `json:"checkedAt"`
	Addresses []struct {
		IP      string        `json:"ip"`
		Ehlo    string        `json:"ehlo"`
		PTR     []string      `json:"ptr"`
		Forward bool          `json:"forwardConfirmed"`
		Matches bool          `json:"ehloMatches"`
		Error   *string       `json:"ptrError"`
		Lists   []listingJSON `json:"listings"`
	} `json:"addresses"`
	Domains      []domainReportJSON `json:"domains"`
	Certificates []struct {
		Name    string `json:"name"`
		Covered bool   `json:"covered"`
	} `json:"certificates"`
}

type domainReportJSON struct {
	Domain string `json:"domain"`
	SPF    []struct {
		IP     string `json:"ip"`
		Result string `json:"result"`
	} `json:"spf"`
	MTASTS struct {
		RecordID   *string  `json:"recordId"`
		Fetched    bool     `json:"fetched"`
		Error      *string  `json:"error"`
		Mode       *string  `json:"mode"`
		NotCovered []string `json:"mxNotCovered"`
	} `json:"mtaSts"`
	Lists []listingJSON `json:"listings"`
}

type listingJSON struct {
	List    string  `json:"list"`
	State   string  `json:"state"`
	Meaning *string `json:"meaning"`
}

// How long a press waits for the server's look at itself, and for one DNS
// lookup of ours.
const (
	selfCheckWait = 25 * time.Second
	lookupWait    = 6 * time.Second
)

// CheckDomain looks at everything others look at for one domain, now.
func (s *Service) CheckDomain(ctx context.Context, id string) (DomainCheck, error) {
	c, err := s.client()
	if err != nil {
		return DomainCheck{}, err
	}
	d, err := s.domain(ctx, c, id)
	if err != nil {
		return DomainCheck{}, err
	}
	dns, err := s.domainDNS(ctx, c, id)
	if err != nil {
		return DomainCheck{}, err
	}
	relay, err := s.relayOf(ctx, d.Name)
	if err != nil {
		return DomainCheck{}, err
	}
	ck := &checker{domain: strings.ToLower(d.Name), want: ParseZone(dns.Zone), relay: relay, ask: s.resolver}
	if ck.ask == nil {
		ck.ask = net.DefaultResolver
	}
	// The server's own look and ours at the same time.
	var wg sync.WaitGroup
	wg.Go(func() { ck.report, ck.lookups, ck.certs, ck.reportErr = s.selfCheck(ctx, c) })
	points := []func(context.Context) CheckPoint{ck.mx, ck.dkim, ck.dmarc, ck.autoconfig}
	own := make([]CheckPoint, len(points))
	for i, p := range points {
		wg.Go(func() { own[i] = p(ctx) })
	}
	var spf []string
	var spfErr error
	wg.Go(func() { spf, spfErr = ck.txt(ctx, ck.domain, "v=spf1") })
	wg.Wait()
	if errors.Is(ck.reportErr, mailprov.ErrUnavailable) {
		return DomainCheck{}, s.refusal(ctx, ck.reportErr)
	}
	if ck.reportErr != nil {
		s.d.Log.WarnContext(ctx, "mailadmin: the mail server's own check is not available", "err", ck.reportErr)
	}
	out := DomainCheck{Domain: d.Name, At: time.Now(), Points: []CheckPoint{own[0], ck.spf(spf, spfErr), own[1], own[2], ck.reverse(), ck.certificate(time.Now()), ck.mtaSTS(ctx), own[3], ck.blocklists()}}
	if ck.report != nil {
		out.ServerAt = &ck.report.CheckedAt
	}
	for i := range out.Points {
		if out.Points[i].Set == nil {
			out.Points[i].Set = []HostedRecord{}
		}
		if out.Points[i].Lists == nil {
			out.Points[i].Lists = []BlockListing{}
		}
	}
	return out, nil
}

// relayOf is the relay a domain's mail leaves through, "" for straight to
// each recipient's server.
func (s *Service) relayOf(ctx context.Context, domain string) (string, error) {
	o, err := s.Outgoing(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range o.Relays {
		if slices.Contains(r.Domains, domain) {
			return r.Server, nil
		}
	}
	for _, r := range o.Relays {
		if r.AllDomains {
			return r.Server, nil
		}
	}
	return "", nil
}

// selfCheck has the server look at itself and waits for what it found;
// with it the lists' own pages and the certificates the server holds. A
// server that looked less than ten minutes ago keeps that answer, and one
// that is slow to finish is answered with its last.
func (s *Service) selfCheck(ctx context.Context, c *mailprov.Client) (*reportJSON, map[string]string, []certJSON, error) {
	acct, err := c.KeyAccount(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	var asked struct {
		Created map[string]struct {
			CheckedAt *time.Time `json:"checkedAt"`
		} `json:"created"`
	}
	if err := c.CallOwn(ctx, "DeliverabilityReport/set", map[string]any{"accountId": acct, "create": map[string]any{"c": map[string]any{}}}, &asked); err != nil {
		return nil, nil, nil, err
	}
	last := asked.Created["c"].CheckedAt
	fresh := last != nil && time.Since(*last) < 10*time.Minute
	newest := func() (*reportJSON, error) {
		var r struct{ List []reportJSON }
		if err := c.CallOwn(ctx, "DeliverabilityReport/get", map[string]any{"accountId": acct, "ids": nil}, &r); err != nil {
			return nil, err
		}
		if len(r.List) == 0 {
			return nil, nil
		}
		// A server replaced by another left its last report behind.
		n := slices.MaxFunc(r.List, func(a, b reportJSON) int { return a.CheckedAt.Compare(b.CheckedAt) })
		return &n, nil
	}
	rep, err := newest()
	for deadline := time.Now().Add(selfCheckWait); err == nil && !fresh && time.Now().Before(deadline); {
		if rep != nil && (last == nil || rep.CheckedAt.After(*last)) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, nil, nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		rep, err = newest()
	}
	if err != nil {
		return nil, nil, nil, err
	}
	var settings struct {
		List []struct {
			Lists []struct {
				Name   string `json:"name"`
				Lookup string `json:"lookup"`
			} `json:"lists"`
		}
	}
	if err := c.CallOwn(ctx, "DeliverabilitySettings/get", map[string]any{"accountId": acct, "ids": nil}, &settings); err != nil {
		return nil, nil, nil, err
	}
	lookups := map[string]string{}
	for _, st := range settings.List {
		for _, l := range st.Lists {
			lookups[l.Name] = l.Lookup
		}
	}
	certs, err := certificates(ctx, c)
	return rep, lookups, certs, err
}

// certJSON is x:Certificate as read here: the names it is for and when it
// ends, never its key.
type certJSON struct {
	Names map[string]bool `json:"subjectAlternativeNames"`
	Until time.Time       `json:"notValidAfter"`
}

func certificates(ctx context.Context, c *mailprov.Client) ([]certJSON, error) {
	var r struct{ List []certJSON }
	err := c.Call(ctx, "x:Certificate/get", map[string]any{"ids": nil, "properties": []string{"subjectAlternativeNames", "notValidAfter"}}, &r)
	return r.List, err
}

// certUntil is when the last certificate for name ends, false for none:
// a renewed one stands beside the one it replaces.
func certUntil(certs []certJSON, name string) (time.Time, bool) {
	var until time.Time
	_, parent, _ := strings.Cut(name, ".")
	for _, c := range certs {
		if (c.Names[name] || c.Names["*."+parent]) && c.Until.After(until) {
			until = c.Until
		}
	}
	return until, !until.IsZero()
}

// checker holds one press's findings while its points are judged.
type checker struct {
	domain string
	// want are the records the domain needs, relay the server its mail
	// leaves through ("": none).
	want  []HostedRecord
	relay string
	ask   *net.Resolver

	report    *reportJSON
	reportErr error
	lookups   map[string]string
	certs     []certJSON
}

// wanted are the needed records of a type whose name ok takes.
func (ck *checker) wanted(typ string, ok func(name string) bool) []HostedRecord {
	out := []HostedRecord{}
	for _, r := range ck.want {
		if r.Type == typ && ok(strings.ToLower(r.Name)) {
			out = append(out, r)
		}
	}
	return out
}

func (ck *checker) named(typ, name string) []HostedRecord {
	return ck.wanted(typ, func(n string) bool { return n == name })
}

// absent says whether a lookup's error means there is no such record, and
// not that the question went unanswered.
func absent(err error) bool {
	var d *net.DNSError
	return errors.As(err, &d) && d.IsNotFound
}

// unanswered is the verdict for a point whose DNS questions got no answer.
func unanswered(point string) CheckPoint {
	return CheckPoint{Point: point, Verdict: "unknown", Text: "The DNS did not answer"}
}

// txt are a name's TXT records that start with prefix.
func (ck *checker) txt(ctx context.Context, name, prefix string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupWait)
	defer cancel()
	all, err := ck.ask.LookupTXT(ctx, name+".")
	if err != nil && !absent(err) {
		return nil, err
	}
	out := []string{}
	for _, t := range all {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), strings.ToLower(prefix)) {
			out = append(out, t)
		}
	}
	return out, nil
}

func host(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

// mxHost is an MX record's server ("10 mail.example.org." without the
// priority).
func mxHost(value string) string {
	f := strings.Fields(value)
	if len(f) == 0 {
		return ""
	}
	return host(f[len(f)-1])
}

func (ck *checker) mx(ctx context.Context) CheckPoint {
	ctx, cancel := context.WithTimeout(ctx, lookupWait)
	defer cancel()
	want := ck.named("MX", ck.domain)
	got, err := ck.ask.LookupMX(ctx, ck.domain+".")
	if err != nil && !absent(err) {
		return unanswered("mx")
	}
	found := []string{}
	for _, m := range got {
		found = append(found, host(m.Host))
	}
	missing := slices.DeleteFunc(slices.Clone(want), func(r HostedRecord) bool { return slices.Contains(found, mxHost(r.Value)) })
	switch {
	case len(found) == 0:
		return CheckPoint{Point: "mx", Verdict: "bad", Text: "No MX record: mail for this domain reaches nobody", Set: want}
	case slices.Equal(found, []string{""}):
		return CheckPoint{Point: "mx", Verdict: "bad", Text: "The MX record says that this domain takes no mail", Set: want}
	case len(missing) == len(want) && len(want) > 0:
		return CheckPoint{Point: "mx", Verdict: "bad", Text: "Mail for this domain goes to " + strings.Join(found, ", "), Set: want}
	case len(missing) > 0:
		return CheckPoint{Point: "mx", Verdict: "warn", Text: "One of its servers is missing", Set: missing}
	}
	return CheckPoint{Point: "mx", Verdict: "ok", Text: strings.Join(found, ", ")}
}

// spf judges the domain's SPF records with what the server says they mean
// for the addresses it sends from.
func (ck *checker) spf(found []string, err error) CheckPoint {
	if err != nil {
		return unanswered("spf")
	}
	want := []HostedRecord{}
	for _, r := range ck.named("TXT", ck.domain) {
		if strings.HasPrefix(strings.ToLower(r.Value), "v=spf1") {
			want = append(want, r)
		}
	}
	switch {
	case len(found) == 0:
		return CheckPoint{Point: "spf", Verdict: "bad", Text: "No SPF record", Set: want}
	case len(found) > 1:
		return CheckPoint{Point: "spf", Verdict: "bad", Text: "More than one SPF record: others then ignore them all", Set: want}
	case ck.relay != "":
		return CheckPoint{Point: "spf", Verdict: "ok", Text: "Mail leaves through " + ck.relay + ", which this record must name: " + found[0]}
	}
	d := ck.domainReport()
	if d == nil || len(d.SPF) == 0 {
		return CheckPoint{Point: "spf", Verdict: "unknown", Text: "The mail server has not checked it yet: " + found[0]}
	}
	for _, r := range d.SPF {
		switch r.Result {
		case "pass":
		case "tempError", "permError":
			return CheckPoint{Point: "spf", Verdict: "bad", Text: "The SPF record cannot be read: " + found[0], Set: want}
		default:
			return CheckPoint{Point: "spf", Verdict: "bad", Text: "The SPF record does not allow " + r.IP, Set: want}
		}
	}
	return CheckPoint{Point: "spf", Verdict: "ok", Text: found[0]}
}

func (ck *checker) domainReport() *domainReportJSON {
	if ck.report == nil {
		return nil
	}
	for i := range ck.report.Domains {
		if strings.EqualFold(ck.report.Domains[i].Domain, ck.domain) {
			return &ck.report.Domains[i]
		}
	}
	return nil
}

// tag is one tag's value of a DKIM or DMARC record ("p" of "v=DMARC1;
// p=reject"), spaces taken out.
func tag(record, name string) string {
	for _, part := range strings.Split(record, ";") {
		k, v, ok := strings.Cut(part, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), name) {
			return strings.Join(strings.Fields(v), "")
		}
	}
	return ""
}

func (ck *checker) dkim(ctx context.Context) CheckPoint {
	keys := ck.wanted("TXT", func(n string) bool { return strings.HasSuffix(n, "._domainkey."+ck.domain) })
	if len(keys) == 0 {
		return CheckPoint{Point: "dkim", Verdict: "bad", Text: "No key signs this domain's mail"}
	}
	wrong, unasked, differs := []HostedRecord{}, 0, false
	for _, k := range keys {
		got, err := ck.txt(ctx, strings.ToLower(k.Name), "")
		if err != nil {
			unasked++
			continue
		}
		if !slices.ContainsFunc(got, func(t string) bool { return tag(t, "p") == tag(k.Value, "p") }) {
			wrong, differs = append(wrong, k), differs || len(got) > 0
		}
	}
	switch {
	case unasked > 0:
		return unanswered("dkim")
	case differs:
		return CheckPoint{Point: "dkim", Verdict: "bad", Text: "Another key is published than the one that signs", Set: wrong}
	case len(wrong) > 0:
		return CheckPoint{Point: "dkim", Verdict: "bad", Text: "The signing key is not published", Set: wrong}
	case len(keys) == 1:
		return CheckPoint{Point: "dkim", Verdict: "ok", Text: "1 key published"}
	}
	return CheckPoint{Point: "dkim", Verdict: "ok", Text: fmt.Sprintf("%d keys published", len(keys))}
}

func (ck *checker) dmarc(ctx context.Context) CheckPoint {
	name := "_dmarc." + ck.domain
	want := ck.named("TXT", name)
	if len(want) == 0 {
		want = []HostedRecord{{Name: name, Type: "TXT", Value: "v=DMARC1; p=quarantine"}}
	}
	found, err := ck.txt(ctx, name, "v=DMARC1")
	switch {
	case err != nil:
		return unanswered("dmarc")
	case len(found) == 0:
		return CheckPoint{Point: "dmarc", Verdict: "bad", Text: "No DMARC record", Set: want}
	case len(found) > 1:
		return CheckPoint{Point: "dmarc", Verdict: "bad", Text: "More than one DMARC record: others then ignore them all", Set: want}
	case tag(found[0], "p") == "":
		return CheckPoint{Point: "dmarc", Verdict: "bad", Text: "The DMARC record says no policy: " + found[0], Set: want}
	}
	return CheckPoint{Point: "dmarc", Verdict: "ok", Text: found[0]}
}

// reverse judges the names the server's own addresses carry (PTR), which
// whoever owns the addresses sets: the provider of the server.
func (ck *checker) reverse() CheckPoint {
	if ck.report == nil || len(ck.report.Addresses) == 0 {
		return CheckPoint{Point: "reverse", Verdict: "unknown", Text: "The mail server does not know the address it sends from"}
	}
	good := []string{}
	for _, a := range ck.report.Addresses {
		set := []HostedRecord{{Name: a.IP, Type: "PTR", Value: a.Ehlo}}
		switch {
		case a.Error != nil:
			return unanswered("reverse")
		case len(a.PTR) == 0:
			return CheckPoint{Point: "reverse", Verdict: "bad", Text: a.IP + " has no name. The server's provider sets it", Set: set}
		case !a.Forward:
			return CheckPoint{Point: "reverse", Verdict: "bad", Text: a.IP + " is named " + a.PTR[0] + ", which leads elsewhere. The server's provider sets it", Set: set}
		case !a.Matches:
			return CheckPoint{Point: "reverse", Verdict: "warn", Text: a.IP + " is named " + a.PTR[0] + ", and the server calls itself " + a.Ehlo, Set: set}
		}
		good = append(good, a.IP+" is "+host(a.PTR[0]))
	}
	return CheckPoint{Point: "reverse", Verdict: "ok", Text: strings.Join(good, ", ")}
}

// certSoon is how long before its end a certificate is a warning: they
// are renewed a month before, so one this close was not.
const certSoon = 14 * 24 * time.Hour

func (ck *checker) certificate(now time.Time) CheckPoint {
	if ck.report == nil || len(ck.report.Certificates) == 0 {
		return CheckPoint{Point: "certificate", Verdict: "unknown", Text: "The mail server has not checked it yet"}
	}
	good := []string{}
	for _, c := range ck.report.Certificates {
		until, known := certUntil(ck.certs, strings.ToLower(c.Name))
		switch {
		case !c.Covered || (known && until.Before(now)):
			return CheckPoint{Point: "certificate", Verdict: "bad", Text: "No valid certificate for " + c.Name}
		case known && until.Before(now.Add(certSoon)):
			return CheckPoint{Point: "certificate", Verdict: "warn", Text: "The certificate for " + c.Name + " ends on " + until.Format("2 January 2006")}
		case known:
			good = append(good, c.Name+" until "+until.Format("2 January 2006"))
		default:
			good = append(good, c.Name)
		}
	}
	return CheckPoint{Point: "certificate", Verdict: "ok", Text: strings.Join(good, ", ")}
}

// mtaSTS judges the policy that has others insist on encryption. Without
// one mail is accepted all the same: missing is a warning, a broken one
// is not.
func (ck *checker) mtaSTS(ctx context.Context) CheckPoint {
	want := append(ck.named("CNAME", "mta-sts."+ck.domain), ck.named("TXT", "_mta-sts."+ck.domain)...)
	d := ck.domainReport()
	if d != nil {
		switch p := d.MTASTS; {
		case p.RecordID != nil && !p.Fetched:
			text := "The policy at mta-sts." + ck.domain + " cannot be read"
			if p.Error != nil && *p.Error != "" {
				text += ": " + *p.Error
			}
			return CheckPoint{Point: "mtasts", Verdict: "bad", Text: text, Set: ck.named("CNAME", "mta-sts."+ck.domain)}
		case p.RecordID != nil && len(p.NotCovered) > 0:
			return CheckPoint{Point: "mtasts", Verdict: "bad", Text: "The policy leaves out " + strings.Join(p.NotCovered, ", ")}
		case p.RecordID != nil:
			mode := "on"
			if p.Mode != nil {
				mode = *p.Mode
			}
			return CheckPoint{Point: "mtasts", Verdict: "ok", Text: "Policy: " + mode}
		}
	}
	found, err := ck.txt(ctx, "_mta-sts."+ck.domain, "v=STSv1")
	switch {
	case err != nil:
		return unanswered("mtasts")
	case len(found) > 0:
		return CheckPoint{Point: "mtasts", Verdict: "ok", Text: "Published"}
	}
	return CheckPoint{Point: "mtasts", Verdict: "warn", Text: "Not published", Set: want}
}

// autoconfig judges the names mail programs ask for their settings.
func (ck *checker) autoconfig(ctx context.Context) CheckPoint {
	missing, unasked := []HostedRecord{}, false
	names := []string{}
	for _, label := range []string{"autoconfig.", "autodiscover."} {
		for _, r := range ck.named("CNAME", label+ck.domain) {
			names = append(names, r.Name)
			ok, err := ck.leadsTo(ctx, r.Name, host(r.Value))
			if err != nil {
				unasked = true
			} else if !ok {
				missing = append(missing, r)
			}
		}
	}
	switch {
	case unasked:
		return unanswered("autoconfig")
	case len(names) == 0:
		return CheckPoint{Point: "autoconfig", Verdict: "unknown", Text: "The mail server names none"}
	case len(missing) > 0:
		return CheckPoint{Point: "autoconfig", Verdict: "warn", Text: "Mail programs do not find their settings by themselves", Set: missing}
	}
	return CheckPoint{Point: "autoconfig", Verdict: "ok", Text: strings.Join(names, ", ")}
}

// leadsTo says whether name is an alias of target, or has one of its
// addresses (a DNS provider may flatten an alias).
func (ck *checker) leadsTo(ctx context.Context, name, target string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupWait)
	defer cancel()
	if alias, err := ck.ask.LookupCNAME(ctx, name+"."); err == nil && host(alias) == target {
		return true, nil
	}
	got, err := ck.ask.LookupHost(ctx, name+".")
	if absent(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	want, err := ck.ask.LookupHost(ctx, target+".")
	if err != nil && !absent(err) {
		return false, err
	}
	return slices.ContainsFunc(got, func(a string) bool { return slices.Contains(want, a) }), nil
}

// blocklists names the lists the server's addresses and the domain are
// on. A list that refuses to answer is neither good nor bad.
func (ck *checker) blocklists() CheckPoint {
	out := CheckPoint{Point: "blocklists", Lists: []BlockListing{}}
	silent, asked := []string{}, 0
	add := func(what string, lists []listingJSON) {
		for _, l := range lists {
			switch l.State {
			case "clean":
				asked++
			case "listed":
				asked++
				b := BlockListing{List: l.List, What: what, Lookup: ck.lookups[l.List]}
				if l.Meaning != nil {
					b.Meaning = *l.Meaning
				}
				out.Lists = append(out.Lists, b)
			case "refused", "error":
				silent = append(silent, l.List)
			}
		}
	}
	if ck.report != nil {
		for _, a := range ck.report.Addresses {
			add(a.IP, a.Lists)
		}
	}
	if d := ck.domainReport(); d != nil {
		add(ck.domain, d.Lists)
	}
	slices.Sort(silent)
	silent = slices.Compact(silent)
	switch {
	case len(out.Lists) > 0:
		out.Verdict, out.Text = "bad", "On a block list"
	case asked == 0 && len(silent) == 0:
		out.Verdict, out.Text = "unknown", "The mail server has not asked them yet"
	case asked == 0:
		out.Verdict, out.Text = "unknown", "No list answered"
	default:
		out.Verdict, out.Text = "ok", "On none"
		if len(silent) > 0 {
			out.Text += ". No answer from " + strings.Join(silent, ", ")
		}
	}
	return out
}
