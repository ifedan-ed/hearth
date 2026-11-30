package mailapp

import (
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Probe is what Hearth found out about an address someone typed when
// adding a mailbox, so the dialog can offer the right way to sign in.
type Probe struct {
	// Kind is jmap when a JMAP server answers, imap when only IMAP
	// settings were found, empty when nothing was.
	Kind string `json:"kind"`
	// Server is the JMAP base URL (kind jmap).
	Server string `json:"server"`
	// LoginHint is the address typed, to fill in the sign-in.
	LoginHint string `json:"loginHint"`
	// OAuth: the server's own sign-in page can be used.
	OAuth bool `json:"oauth"`
	// Provider: google or microsoft, whose OAuth Hearth can use for IMAP
	// when it has a client for them.
	Provider string `json:"provider,omitempty"`
	// IMAP are the servers found for kind imap (or offered as an
	// alternative for a known provider).
	IMAP *IMAPSettings `json:"imap,omitempty"`
}

var emailRe = regexp.MustCompile(`^[^\s@/]+@([A-Za-z0-9.-]+\.[A-Za-z]{2,})$`)

// presets are the big providers' IMAP and SMTP servers, which their own
// documentation gives; everything else is found by autoconfig.
var presets = map[string]struct {
	provider string
	imap     IMAPSettings
}{
	"gmail.com":      {"google", IMAPSettings{Host: "imap.gmail.com", Port: 993, Security: "tls", SMTPHost: "smtp.gmail.com", SMTPPort: 465, SMTPSecurity: "tls", FilesSent: true}},
	"googlemail.com": {"google", IMAPSettings{Host: "imap.gmail.com", Port: 993, Security: "tls", SMTPHost: "smtp.gmail.com", SMTPPort: 465, SMTPSecurity: "tls", FilesSent: true}},
	"outlook.com":    {"microsoft", IMAPSettings{Host: "outlook.office365.com", Port: 993, Security: "tls", SMTPHost: "smtp.office365.com", SMTPPort: 587, SMTPSecurity: "starttls", FilesSent: true}},
	"hotmail.com":    {"microsoft", IMAPSettings{Host: "outlook.office365.com", Port: 993, Security: "tls", SMTPHost: "smtp.office365.com", SMTPPort: 587, SMTPSecurity: "starttls", FilesSent: true}},
	"live.com":       {"microsoft", IMAPSettings{Host: "outlook.office365.com", Port: 993, Security: "tls", SMTPHost: "smtp.office365.com", SMTPPort: 587, SMTPSecurity: "starttls", FilesSent: true}},
	"icloud.com":     {"", IMAPSettings{Host: "imap.mail.me.com", Port: 993, Security: "tls", SMTPHost: "smtp.mail.me.com", SMTPPort: 587, SMTPSecurity: "starttls", FilesSent: true}},
	"me.com":         {"", IMAPSettings{Host: "imap.mail.me.com", Port: 993, Security: "tls", SMTPHost: "smtp.mail.me.com", SMTPPort: 587, SMTPSecurity: "starttls", FilesSent: true}},
	"yahoo.com":      {"", IMAPSettings{Host: "imap.mail.yahoo.com", Port: 993, Security: "tls", SMTPHost: "smtp.mail.yahoo.com", SMTPPort: 465, SMTPSecurity: "tls", FilesSent: true}},
}

// ProbeAddress works out how to reach the mailbox behind an email address
// or a server address: JMAP first (RFC 8620 2.2: the _jmap._tcp SRV
// record, else the domain itself), then IMAP from a known provider or
// autoconfig. Nothing is guessed beyond those.
func (s *Service) ProbeAddress(ctx context.Context, input string) (Probe, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return Probe{}, ErrBadAddress
	}
	var p Probe
	domain := ""
	if m := emailRe.FindStringSubmatch(input); m != nil {
		domain = strings.ToLower(m[1])
		p.LoginHint = input
		if pr, ok := presets[domain]; ok {
			im := pr.imap
			im.Username, im.Email = input, input
			p.Kind, p.Provider, p.IMAP = KindIMAP, pr.provider, &im
			return p, nil
		}
		p.Server = s.jmapFromDomain(ctx, domain)
	} else {
		base, err := s.baseURL(input)
		if err != nil {
			return Probe{}, err
		}
		p.Server = base
	}
	if s.isJMAP(ctx, p.Server) {
		p.Kind = KindJMAP
		if meta, err := s.metadata(ctx, p.Server); err == nil {
			_, err := s.clientChoice(ctx, meta)
			p.OAuth = err == nil
		}
		return p, nil
	}
	p.Server = ""
	if domain != "" {
		if im, ok := s.autoconfig(ctx, domain, input); ok {
			p.Kind, p.IMAP = KindIMAP, &im
		}
	}
	return p, nil
}

// baseURL reads a server address as typed: a host or URL, https only
// (http on private addresses for tests), without a pasted
// /.well-known/jmap.
func (s *Service) baseURL(input string) (string, error) {
	if !strings.Contains(input, "://") {
		input = "https://" + input
	}
	u, err := url.Parse(input)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && s.cfg.AllowPrivate)) {
		return "", ErrBadAddress
	}
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/.well-known/jmap")
	return u.Scheme + "://" + strings.ToLower(u.Host) + path, nil
}

// jmapFromDomain follows the domain's _jmap._tcp SRV record, else uses
// the domain.
func (s *Service) jmapFromDomain(ctx context.Context, domain string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, srvs, err := net.DefaultResolver.LookupSRV(ctx, "jmap", "tcp", domain)
	if err == nil && len(srvs) > 0 {
		sort.SliceStable(srvs, func(i, j int) bool {
			return srvs[i].Priority < srvs[j].Priority || (srvs[i].Priority == srvs[j].Priority && srvs[i].Weight > srvs[j].Weight)
		})
		target := strings.TrimSuffix(srvs[0].Target, ".")
		if target != "" {
			if srvs[0].Port != 443 {
				return "https://" + strings.ToLower(target) + ":" + strconv.Itoa(int(srvs[0].Port))
			}
			return "https://" + strings.ToLower(target)
		}
	}
	return "https://" + domain
}

// isJMAP asks for the session without signing in: a JMAP server answers
// 401 (or the session itself), anything else is not one.
func (s *Service) isJMAP(ctx context.Context, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/jmap", nil)
	if err != nil {
		return false
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusOK
}

// autoconfig reads Thunderbird's autoconfig format: the domain's own file
// first, then Mozilla's ISP database.
func (s *Service) autoconfig(ctx context.Context, domain, address string) (IMAPSettings, bool) {
	q := url.QueryEscape(address)
	for _, u := range []string{
		"https://autoconfig." + domain + "/mail/config-v1.1.xml?emailaddress=" + q,
		"https://" + domain + "/.well-known/autoconfig/mail/config-v1.1.xml?emailaddress=" + q,
		"https://autoconfig.thunderbird.net/v1.1/" + domain,
	} {
		if im, ok := s.fetchAutoconfig(ctx, u, address); ok {
			return im, true
		}
	}
	return IMAPSettings{}, false
}

type autoconfigDoc struct {
	Incoming []acServer `xml:"emailProvider>incomingServer"`
	Outgoing []acServer `xml:"emailProvider>outgoingServer"`
}

type acServer struct {
	Type     string `xml:"type,attr"`
	Host     string `xml:"hostname"`
	Port     int    `xml:"port"`
	Socket   string `xml:"socketType"`
	Username string `xml:"username"`
}

func (s *Service) fetchAutoconfig(ctx context.Context, u, address string) (IMAPSettings, bool) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return IMAPSettings{}, false
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return IMAPSettings{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return IMAPSettings{}, false
	}
	return parseAutoconfig(io.LimitReader(resp.Body, 256<<10), address)
}

// parseAutoconfig takes the first IMAP and SMTP servers of a document,
// with %EMAILADDRESS% and %EMAILLOCALPART% filled in.
func parseAutoconfig(r io.Reader, address string) (IMAPSettings, bool) {
	var doc autoconfigDoc
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return IMAPSettings{}, false
	}
	local, _, _ := strings.Cut(address, "@")
	fill := strings.NewReplacer("%EMAILADDRESS%", address, "%EMAILLOCALPART%", local)
	sec := func(socket string) string {
		switch strings.ToUpper(socket) {
		case "SSL":
			return "tls"
		case "STARTTLS":
			return "starttls"
		}
		return ""
	}
	im := IMAPSettings{Email: address}
	for _, in := range doc.Incoming {
		if in.Type == "imap" && sec(in.Socket) != "" {
			im.Host, im.Port, im.Security, im.Username = in.Host, in.Port, sec(in.Socket), fill.Replace(in.Username)
			break
		}
	}
	for _, out := range doc.Outgoing {
		if out.Type == "smtp" && sec(out.Socket) != "" {
			im.SMTPHost, im.SMTPPort, im.SMTPSecurity = out.Host, out.Port, sec(out.Socket)
			if u := fill.Replace(out.Username); u != im.Username {
				im.SMTPUsername = u
			}
			break
		}
	}
	return im, im.Host != "" && im.SMTPHost != ""
}
