// Package mailclientcheck signs in to a Hearth Mail server the way mail
// programs do at setup and checks each protocol a person's devices use,
// with one password (in Hearth's setup: a Mail app password, which the
// mail server does not hold and asks Hearth about).
//
// The order is Thunderbird's at setup: find the settings from the address
// (autoconfig), then IMAP and SMTP with them; then what phones and Outlook
// use: Autodiscover, ActiveSync (FolderSync, Sync), JMAP, and the
// calendars and contacts (Hearth's CalDAV and CardDAV, and the mail
// server's bridge to them inside ActiveSync). A test message is sent to
// the person's own address over SMTP, and IMAP, ActiveSync and JMAP must
// each find it, so every protocol is shown to reach the same mailbox.
//
// It is a client only: it changes nothing on either server but the one
// message it sends to the mailbox it signs in to. scripts/mail-client-check
// runs it from the command line; TestMailClientCheck runs it against a
// throwaway Hearth and Hearth Mail.
package mailclientcheck

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"hearth/internal/netguard"
)

// Config says whom to sign in as and where. Only Address and Password are
// required: everything else is found from the address as a mail program
// finds it, and the fields below exist to point the check at a server
// whose public names are not where it can be reached (a throwaway one).
type Config struct {
	// Address is the mailbox's address, typed as its sign-in name.
	Address string
	// Password is the one password for every protocol.
	Password string

	// AutoconfigURLs are the autoconfig addresses tried in order. Empty:
	// Thunderbird's own two for the address's domain,
	// https://autoconfig.<domain>/mail/config-v1.1.xml?emailaddress=<address>
	// then https://<domain>/.well-known/autoconfig/mail/config-v1.1.xml.
	AutoconfigURLs []string
	// AutodiscoverURL is Autodiscover's JSON form. Empty:
	// https://autodiscover.<domain>/autodiscover/autodiscover.json/v1.0/<address>?Protocol=ActiveSync,
	// the request Outlook and Android's mail apps make first.
	AutodiscoverURL string
	// HTTPBase, when set, replaces the scheme and host of every web
	// address the server hands out (ActiveSync's, from Autodiscover; JMAP's
	// own URLs come from its session and are used as given).
	HTTPBase string
	// JMAPURL is the JMAP session's address. Empty: the ActiveSync URL's
	// host with /.well-known/jmap.
	JMAPURL string
	// Connect maps a port named in autoconfig ("143", "587", "993", ...)
	// to the host:port to dial for it. When set, the first server entry
	// of each kind with a mapped port is used; when empty, the first entry
	// of each kind is used and dialled at its own host and port, as
	// Thunderbird does. "host:port/starttls" dials a plain port with
	// STARTTLS in place of the TLS the entry announces (a throwaway server
	// that publishes only its plain listeners); the report says so.
	Connect map[string]string
	// DAVURL is Hearth's address for CalDAV and CardDAV (the profile's
	// https://<hearth>/remote.php/dav host); empty skips that check.
	DAVURL string
	// RequireBridge makes missing calendar and contacts folders in
	// ActiveSync a failure instead of a skip: set it for a mail server
	// whose bridge to Hearth (HEARTH_MAIL_DAV_URL) is configured.
	RequireBridge bool
	// Insecure accepts any TLS certificate (a throwaway server's own).
	Insecure bool
	// Wait is how long IMAP, ActiveSync and JMAP may take to show the
	// test message; zero means 30 seconds.
	Wait time.Duration
	// Logf receives one line per step, as it happens; nil: none.
	Logf func(format string, args ...any)
}

// Outcome of one check.
type Outcome string

const (
	Pass Outcome = "PASS"
	Fail Outcome = "FAIL"
	// Skip: the check could not be made against this server, for the
	// reason in Detail (not a failure of the server).
	Skip Outcome = "SKIP"
)

// Result is one check's outcome, with what was seen and how long it took.
type Result struct {
	Name    string
	Outcome Outcome
	Detail  string
	Took    time.Duration
}

// Report is every check's result, in the order they ran.
type Report []Result

// Failed says whether any check failed.
func (r Report) Failed() bool {
	return slices.ContainsFunc(r, func(x Result) bool { return x.Outcome == Fail })
}

// String is the report as aligned lines, one per check.
func (r Report) String() string {
	var b strings.Builder
	for _, x := range r {
		fmt.Fprintf(&b, "%-4s %-28s %8s  %s\n", x.Outcome, x.Name, x.Took.Round(time.Millisecond), x.Detail)
	}
	return b.String()
}

// checker carries what earlier checks found for later ones.
type checker struct {
	cfg    Config
	hc     *http.Client
	tlsCfg *tls.Config
	report Report

	domain   string
	imap     *serverEntry
	smtp     *serverEntry
	easURL   string
	subject  string
	mailSent bool
}

// serverEntry is one incomingServer or outgoingServer from autoconfig.
type serverEntry struct {
	Type       string `xml:"type,attr"`
	Hostname   string `xml:"hostname"`
	Port       string `xml:"port"`
	SocketType string `xml:"socketType"`
	Username   string `xml:"username"`
	Auth       string `xml:"authentication"`
}

func (s serverEntry) String() string {
	return fmt.Sprintf("%s %s:%s %s", s.Type, s.Hostname, s.Port, s.SocketType)
}

// Run makes every check in order and returns the report. A check whose
// input an earlier one failed to find is reported as failed with that
// reason, so a report always has every line.
func Run(ctx context.Context, cfg Config) Report {
	if cfg.Wait == 0 {
		cfg.Wait = 30 * time.Second
	}
	_, domain, _ := strings.Cut(cfg.Address, "@")
	c := &checker{cfg: cfg, domain: strings.ToLower(domain)}
	c.tlsCfg = &tls.Config{InsecureSkipVerify: cfg.Insecure} //nolint:gosec // only when asked: a throwaway server's own certificate
	c.hc = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DialContext: netguard.Dialer(15 * time.Second).DialContext, TLSClientConfig: c.tlsCfg}}
	// A random word in the subject, so each run finds its own message.
	tok := make([]byte, 6)
	_, _ = rand.Read(tok)
	c.subject = "mail-client-check " + hex.EncodeToString(tok)

	c.step("autoconfig", c.autoconfig)
	c.step("imap sign-in and list", func() (string, error) { return c.imapCheck(ctx, false) })
	c.step("smtp send to self", c.smtpSend)
	c.step("imap fetch", func() (string, error) { return c.imapCheck(ctx, true) })
	c.step("autodiscover", c.autodiscover)
	var folders []easFolder
	c.step("activesync foldersync", func() (string, error) {
		var err error
		folders, err = c.easFolderSync(ctx)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d folders", len(folders)), nil
	})
	c.step("activesync sync inbox", func() (string, error) { return c.easSync(ctx, folders) })
	c.step("jmap session and query", func() (string, error) { return c.jmap(ctx) })
	c.step("caldav (hearth)", func() (string, error) { return c.dav(ctx, "caldav") })
	c.step("carddav (hearth)", func() (string, error) { return c.dav(ctx, "carddav") })
	c.step("activesync bridge folders", func() (string, error) { return c.bridge(folders) })
	return c.report
}

// errSkip marks a check that cannot be made here; its text is the reason.
type errSkip struct{ why string }

func (e errSkip) Error() string { return e.why }

// step runs one check and records it.
func (c *checker) step(name string, f func() (string, error)) {
	t0 := time.Now()
	detail, err := f()
	res := Result{Name: name, Outcome: Pass, Detail: detail, Took: time.Since(t0)}
	var skip errSkip
	switch {
	case errors.As(err, &skip):
		res.Outcome, res.Detail = Skip, skip.why
	case err != nil:
		res.Outcome, res.Detail = Fail, err.Error()
	}
	c.report = append(c.report, res)
	if c.cfg.Logf != nil {
		c.cfg.Logf("%-4s %s: %s (%v)", res.Outcome, name, res.Detail, res.Took.Round(time.Millisecond))
	}
}

// --- autoconfig (Thunderbird) ---

func (c *checker) autoconfig() (string, error) {
	urls := c.cfg.AutoconfigURLs
	if len(urls) == 0 {
		q := url.QueryEscape(c.cfg.Address)
		urls = []string{
			"https://autoconfig." + c.domain + "/mail/config-v1.1.xml?emailaddress=" + q,
			"https://" + c.domain + "/.well-known/autoconfig/mail/config-v1.1.xml?emailaddress=" + q,
		}
	}
	var tried []string
	for _, u := range urls {
		res, err := c.hc.Get(u)
		if err != nil {
			tried = append(tried, fmt.Sprintf("%s: %v", u, err))
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		if res.StatusCode != 200 {
			tried = append(tried, fmt.Sprintf("%s: %d", u, res.StatusCode))
			continue
		}
		var doc struct {
			Provider struct {
				Domains  []string      `xml:"domain"`
				Incoming []serverEntry `xml:"incomingServer"`
				Outgoing []serverEntry `xml:"outgoingServer"`
			} `xml:"emailProvider"`
		}
		if err := xml.Unmarshal(body, &doc); err != nil {
			return "", fmt.Errorf("%s: not an autoconfig document: %v", u, err)
		}
		if !slices.ContainsFunc(doc.Provider.Domains, func(d string) bool { return strings.EqualFold(d, c.domain) }) {
			return "", fmt.Errorf("%s names domains %v, not %s", u, doc.Provider.Domains, c.domain)
		}
		c.imap = c.pick(doc.Provider.Incoming, "imap")
		c.smtp = c.pick(doc.Provider.Outgoing, "smtp")
		if c.imap == nil || c.smtp == nil {
			return "", fmt.Errorf("%s: no usable IMAP (%v) or SMTP (%v) server (Connect %v)", u, doc.Provider.Incoming, doc.Provider.Outgoing, c.cfg.Connect)
		}
		// Thunderbird fills the user name from these; anything else would
		// make people type a name the server does not know.
		for _, s := range []*serverEntry{c.imap, c.smtp} {
			if s.Username != "%EMAILADDRESS%" && !strings.EqualFold(s.Username, c.cfg.Address) {
				return "", fmt.Errorf("%s: user name %q, want the address", s, s.Username)
			}
			if s.Auth != "password-cleartext" {
				return "", fmt.Errorf("%s: authentication %q, want password-cleartext (a password over TLS)", s, s.Auth)
			}
		}
		return fmt.Sprintf("%s; imap %s; smtp %s", u, c.imap, c.smtp), nil
	}
	return "", fmt.Errorf("no autoconfig answered: %s", strings.Join(tried, "; "))
}

// pick chooses the server entry of a kind: the first one whose port is
// mapped in Connect, or with no map the first one (Thunderbird's choice).
func (c *checker) pick(list []serverEntry, kind string) *serverEntry {
	for i := range list {
		s := &list[i]
		if s.Type != kind {
			continue
		}
		if len(c.cfg.Connect) == 0 {
			return s
		}
		if _, ok := c.cfg.Connect[s.Port]; ok {
			return s
		}
	}
	return nil
}

// dialAddr is where to connect for a server entry, and the socket type
// to use there (the entry's own unless Connect says /starttls).
func (c *checker) dialAddr(s *serverEntry) (addr, socket string) {
	if a, ok := c.cfg.Connect[s.Port]; ok {
		if host, ok := strings.CutSuffix(a, "/starttls"); ok {
			return host, "STARTTLS"
		}
		return a, strings.ToUpper(s.SocketType)
	}
	return net.JoinHostPort(s.Hostname, s.Port), strings.ToUpper(s.SocketType)
}

// dialNote says where an entry was dialled when that is not its own
// host, port and socket type.
func (c *checker) dialNote(s *serverEntry) string {
	addr, socket := c.dialAddr(s)
	if addr == net.JoinHostPort(s.Hostname, s.Port) && socket == strings.ToUpper(s.SocketType) {
		return ""
	}
	return fmt.Sprintf(" (dialled at %s, %s)", addr, socket)
}

// tlsFor is the TLS setting for a server entry, checked against its name.
func (c *checker) tlsFor(s *serverEntry) *tls.Config {
	t := c.tlsCfg.Clone()
	t.ServerName = s.Hostname
	return t
}

// --- IMAP ---

// imapConn is a line-based IMAP client: enough for STARTTLS, sign-in,
// LIST, SELECT, SEARCH and FETCH.
type imapConn struct {
	conn net.Conn
	r    *bufio.Reader
	n    int
}

// cmd sends one command and returns the untagged lines and the tagged
// answer; a tagged answer other than OK is an error. Literals in answers
// ({n}) are read whole and kept in the line.
func (m *imapConn) cmd(format string, args ...any) ([]string, error) {
	m.n++
	tag := fmt.Sprintf("c%d", m.n)
	line := fmt.Sprintf(format, args...)
	_ = m.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := fmt.Fprintf(m.conn, "%s %s\r\n", tag, line); err != nil {
		return nil, err
	}
	var untagged []string
	for {
		l, err := m.readLine()
		if err != nil {
			return untagged, err
		}
		if strings.HasPrefix(l, tag+" ") {
			if !strings.HasPrefix(l, tag+" OK") {
				// Never echo the password back: only the command's name.
				name, _, _ := strings.Cut(line, " ")
				return untagged, fmt.Errorf("%s: %s", name, strings.TrimSpace(l))
			}
			return untagged, nil
		}
		untagged = append(untagged, l)
	}
}

// readLine reads one response line, with any literal it announces.
func (m *imapConn) readLine() (string, error) {
	l, err := m.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	l = strings.TrimRight(l, "\r\n")
	for strings.HasSuffix(l, "}") {
		i := strings.LastIndexByte(l, '{')
		n, err := strconv.Atoi(strings.TrimSuffix(l[i+1:len(l)-1], "+"))
		if i < 0 || err != nil {
			break
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(m.r, buf); err != nil {
			return "", err
		}
		rest, err := m.r.ReadString('\n')
		if err != nil {
			return "", err
		}
		l += string(buf) + strings.TrimRight(rest, "\r\n")
	}
	return l, nil
}

// imapOpen connects as autoconfig said (TLS at once, or STARTTLS) and
// signs in: AUTHENTICATE PLAIN when the server offers it (Thunderbird's
// choice for password-cleartext), LOGIN otherwise.
func (c *checker) imapOpen(ctx context.Context) (*imapConn, string, error) {
	if c.imap == nil {
		return nil, "", errors.New("no IMAP server: autoconfig failed")
	}
	addr, socket := c.dialAddr(c.imap)
	raw, err := netguard.Dialer(15*time.Second).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", err
	}
	m := &imapConn{conn: raw, r: bufio.NewReader(raw)}
	if socket == "SSL" {
		tc := tls.Client(raw, c.tlsFor(c.imap))
		m.conn, m.r = tc, bufio.NewReader(tc)
	}
	_ = m.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if greet, err := m.readLine(); err != nil || !strings.HasPrefix(greet, "* OK") {
		m.conn.Close()
		return nil, "", fmt.Errorf("greeting %q: %v", greet, err)
	}
	if socket == "STARTTLS" {
		if _, err := m.cmd("STARTTLS"); err != nil {
			m.conn.Close()
			return nil, "", err
		}
		tc := tls.Client(raw, c.tlsFor(c.imap))
		m.conn, m.r = tc, bufio.NewReader(tc)
	}
	caps, err := m.cmd("CAPABILITY")
	if err != nil {
		m.conn.Close()
		return nil, "", err
	}
	how := "LOGIN"
	if strings.Contains(strings.ToUpper(strings.Join(caps, " ")), "AUTH=PLAIN") {
		how = "AUTHENTICATE PLAIN"
		ir := encodePlain(c.cfg.Address, c.cfg.Password)
		if strings.Contains(strings.ToUpper(strings.Join(caps, " ")), "SASL-IR") {
			_, err = m.cmd("AUTHENTICATE PLAIN %s", ir)
		} else {
			err = m.authenticateContinued(ir)
		}
	} else {
		_, err = m.cmd("LOGIN %s %s", quote(c.cfg.Address), quote(c.cfg.Password))
	}
	if err != nil {
		m.conn.Close()
		return nil, "", fmt.Errorf("%s at %s: %w", how, addr, err)
	}
	return m, how, nil
}

// authenticateContinued sends AUTHENTICATE PLAIN without an initial
// response: the server's "+" first, then the credentials.
func (m *imapConn) authenticateContinued(ir string) error {
	m.n++
	tag := fmt.Sprintf("c%d", m.n)
	fmt.Fprintf(m.conn, "%s AUTHENTICATE PLAIN\r\n", tag)
	l, err := m.readLine()
	if err != nil || !strings.HasPrefix(l, "+") {
		return fmt.Errorf("AUTHENTICATE: %q %v", l, err)
	}
	fmt.Fprintf(m.conn, "%s\r\n", ir)
	for {
		l, err := m.readLine()
		if err != nil {
			return err
		}
		if strings.HasPrefix(l, tag+" ") {
			if !strings.HasPrefix(l, tag+" OK") {
				return fmt.Errorf("AUTHENTICATE: %s", l)
			}
			return nil
		}
	}
}

// imapCheck signs in and lists folders; with fetch it also waits for the
// test message in INBOX and fetches it.
func (c *checker) imapCheck(ctx context.Context, fetch bool) (string, error) {
	if fetch && !c.mailSent {
		return "", errors.New("no test message: the SMTP check failed")
	}
	m, how, err := c.imapOpen(ctx)
	if err != nil {
		return "", err
	}
	defer m.conn.Close()
	defer m.cmd("LOGOUT") //nolint:errcheck // the server may close first
	if !fetch {
		list, err := m.cmd(`LIST "" "*"`)
		if err != nil {
			return "", err
		}
		inbox := slices.ContainsFunc(list, func(l string) bool { return strings.Contains(strings.ToUpper(l), "INBOX") })
		if !inbox {
			return "", fmt.Errorf("LIST has no INBOX: %v", list)
		}
		return fmt.Sprintf("%s%s; %d folders", how, c.dialNote(c.imap), len(list)), nil
	}
	deadline := time.Now().Add(c.cfg.Wait)
	for {
		if _, err := m.cmd("SELECT INBOX"); err != nil {
			return "", err
		}
		found, err := m.cmd("UID SEARCH SUBJECT %s", quote(c.subject))
		if err != nil {
			return "", err
		}
		var uid string
		for _, l := range found {
			if f := strings.Fields(l); len(f) > 2 && f[1] == "SEARCH" {
				uid = f[len(f)-1]
			}
		}
		if uid != "" {
			got, err := m.cmd("UID FETCH %s (FLAGS RFC822.SIZE BODY.PEEK[HEADER.FIELDS (SUBJECT)])", uid)
			if err != nil {
				return "", err
			}
			if !strings.Contains(strings.Join(got, " "), c.subject) {
				return "", fmt.Errorf("FETCH of uid %s did not return the subject: %v", uid, got)
			}
			return fmt.Sprintf("uid %s fetched", uid), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the test message did not reach INBOX in %v", c.cfg.Wait)
		}
		time.Sleep(time.Second)
	}
}

// encodePlain is SASL PLAIN's initial response, base64.
func encodePlain(user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + pass))
}

// quote is an IMAP quoted string.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// --- SMTP submission ---

// smtpSend signs in on submission as autoconfig said and sends the test
// message to the person's own address.
func (c *checker) smtpSend() (string, error) {
	if c.smtp == nil {
		return "", errors.New("no SMTP server: autoconfig failed")
	}
	addr, socket := c.dialAddr(c.smtp)
	var cl *smtp.Client
	var err error
	if socket == "SSL" {
		conn, derr := tls.DialWithDialer(netguard.Dialer(15*time.Second), "tcp", addr, c.tlsFor(c.smtp))
		if derr != nil {
			return "", derr
		}
		cl, err = smtp.NewClient(conn, c.smtp.Hostname)
	} else {
		conn, derr := netguard.Dialer(15*time.Second).Dial("tcp", addr)
		if derr != nil {
			return "", derr
		}
		if cl, err = smtp.NewClient(conn, c.smtp.Hostname); err == nil {
			err = cl.StartTLS(c.tlsFor(c.smtp))
		}
	}
	if err != nil {
		return "", err
	}
	defer cl.Close()
	// net/smtp sends PLAIN only over TLS or to localhost; TLS is up here
	// (implicit or STARTTLS above), so the host it checks is the server's.
	if err := cl.Auth(plainAuth{c.cfg.Address, c.cfg.Password}); err != nil {
		return "", fmt.Errorf("AUTH PLAIN at %s: %w", addr, err)
	}
	if err := cl.Mail(c.cfg.Address); err != nil {
		return "", err
	}
	if err := cl.Rcpt(c.cfg.Address); err != nil {
		return "", err
	}
	w, err := cl.Data()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(w, "From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n\r\nSent by mail-client-check.\r\n",
		c.cfg.Address, c.cfg.Address, c.subject, time.Now().Format(time.RFC1123Z), strings.ReplaceAll(c.subject, " ", "."), c.domain)
	if err := w.Close(); err != nil {
		return "", err
	}
	_ = cl.Quit()
	c.mailSent = true
	return fmt.Sprintf("AUTH PLAIN%s; sent %q to self", c.dialNote(c.smtp), c.subject), nil
}

// plainAuth is SASL PLAIN without net/smtp's host check (the TLS is
// already up, which is what that check stands for; a mapped address
// would otherwise fail it).
type plainAuth struct{ user, pass string }

func (a plainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}

func (a plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

// --- Autodiscover and ActiveSync ---

// rebase points a URL the server handed out at HTTPBase, when set.
func (c *checker) rebase(raw string) (string, error) {
	if c.cfg.HTTPBase == "" {
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	b, err := url.Parse(c.cfg.HTTPBase)
	if err != nil {
		return "", err
	}
	u.Scheme, u.Host = b.Scheme, b.Host
	return u.String(), nil
}

func (c *checker) autodiscover() (string, error) {
	u := c.cfg.AutodiscoverURL
	if u == "" {
		u = "https://autodiscover." + c.domain + "/autodiscover/autodiscover.json/v1.0/" + url.PathEscape(c.cfg.Address) + "?Protocol=ActiveSync"
	}
	res, err := c.hc.Get(u)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var ans struct{ Protocol, URL string }
	if res.StatusCode != 200 {
		return "", fmt.Errorf("%s: %d", u, res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(&ans); err != nil {
		return "", fmt.Errorf("%s: %v", u, err)
	}
	if ans.Protocol != "ActiveSync" || !strings.HasSuffix(ans.URL, "/Microsoft-Server-ActiveSync") {
		return "", fmt.Errorf("%s answered %+v, want ActiveSync's URL", u, ans)
	}
	if c.easURL, err = c.rebase(ans.URL); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (dialled as %s)", ans.URL, c.easURL), nil
}

// easFolder is one folder from FolderSync.
type easFolder struct {
	id, name string
	typ      int
}

// eas sends one ActiveSync command as a phone does (the plain query,
// protocol 16.1, WBXML) and decodes the answer.
func (c *checker) eas(ctx context.Context, cmd string, body *node) (*node, error) {
	if c.easURL == "" {
		return nil, errors.New("no ActiveSync URL: Autodiscover failed")
	}
	q := url.Values{"Cmd": {cmd}, "User": {c.cfg.Address}, "DeviceId": {"MailClientCheck0"}, "DeviceType": {"MailClientCheck"}}
	req, err := http.NewRequestWithContext(ctx, "POST", c.easURL+"?"+q.Encode(), bytes.NewReader(encode(body)))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.cfg.Address, c.cfg.Password)
	req.Header.Set("MS-ASProtocolVersion", "16.1")
	req.Header.Set("Content-Type", "application/vnd.ms-sync.wbxml")
	req.Header.Set("User-Agent", "mail-client-check")
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", cmd, res.StatusCode)
	}
	return decode(raw)
}

func (c *checker) easFolderSync(ctx context.Context) ([]easFolder, error) {
	// A phone's first request: OPTIONS, for the versions and commands.
	if c.easURL == "" {
		return nil, errors.New("no ActiveSync URL: Autodiscover failed")
	}
	req, err := http.NewRequestWithContext(ctx, "OPTIONS", c.easURL, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.cfg.Address, c.cfg.Password)
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("MS-ASProtocolVersions"), "16.1") {
		return nil, fmt.Errorf("OPTIONS: HTTP %d, versions %q (want 200 with 16.1)", res.StatusCode, res.Header.Get("MS-ASProtocolVersions"))
	}
	ans, err := c.eas(ctx, "FolderSync", el(pageFolderHierarchy, fhFolderSync, leaf(pageFolderHierarchy, fhSyncKey, "0")))
	if err != nil {
		return nil, err
	}
	if s := ans.textOf(pageFolderHierarchy, fhStatus); s != "1" {
		return nil, fmt.Errorf("FolderSync status %q, want 1", s)
	}
	var out []easFolder
	for _, a := range ans.child(pageFolderHierarchy, fhChanges).all(pageFolderHierarchy, fhAdd) {
		t, _ := strconv.Atoi(a.textOf(pageFolderHierarchy, fhType))
		out = append(out, easFolder{a.textOf(pageFolderHierarchy, fhServerID), a.textOf(pageFolderHierarchy, fhDisplayName), t})
	}
	if !slices.ContainsFunc(out, func(f easFolder) bool { return f.typ == 2 }) {
		return out, fmt.Errorf("FolderSync lists no Inbox (type 2): %v", out)
	}
	return out, nil
}

// easSync syncs the Inbox from nothing (SyncKey 0, then the key it gave)
// until the test message is in its additions or the wait runs out.
func (c *checker) easSync(ctx context.Context, folders []easFolder) (string, error) {
	i := slices.IndexFunc(folders, func(f easFolder) bool { return f.typ == 2 })
	if i < 0 {
		return "", errors.New("no Inbox: FolderSync failed")
	}
	if !c.mailSent {
		return "", errors.New("no test message: the SMTP check failed")
	}
	inbox := folders[i].id
	sync := func(key string, more ...*node) (*node, error) {
		coll := el(pageAirSync, asCollection, append([]*node{leaf(pageAirSync, asSyncKey, key), leaf(pageAirSync, asCollectionID, inbox)}, more...)...)
		ans, err := c.eas(ctx, "Sync", el(pageAirSync, asSync, el(pageAirSync, asCollections, coll)))
		if err != nil {
			return nil, err
		}
		col := ans.path([2]byte{pageAirSync, asCollections}, [2]byte{pageAirSync, asCollection})
		if s := col.textOf(pageAirSync, asStatus); s != "1" {
			return nil, fmt.Errorf("Sync status %q, want 1", s)
		}
		return col, nil
	}
	deadline := time.Now().Add(c.cfg.Wait)
	for {
		col, err := sync("0")
		if err != nil {
			return "", err
		}
		key, seen := col.textOf(pageAirSync, asSyncKey), 0
		for range 20 { // pages of 100; a test mailbox needs one or two
			col, err = sync(key, el(pageAirSync, asGetChanges), leaf(pageAirSync, asWindowSize, "100"))
			if err != nil {
				return "", err
			}
			key = col.textOf(pageAirSync, asSyncKey)
			for _, a := range col.child(pageAirSync, asCommands).all(pageAirSync, asAdd) {
				seen++
				if a.child(pageAirSync, asApplicationData).textOf(pageEmail, emSubject) == c.subject {
					return fmt.Sprintf("found in %d items (server id %s)", seen, a.textOf(pageAirSync, asServerID)), nil
				}
			}
			if col.child(pageAirSync, asMoreAvailable) == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the test message is not among the Inbox's %d items after %v", seen, c.cfg.Wait)
		}
		time.Sleep(2 * time.Second)
	}
}

// bridge reports whether ActiveSync also carries calendars and contacts
// (folder types 8 and 9; [MS-ASCMD] 2.2.3.186.3): the mail server's
// bridge to Hearth's DAV.
func (c *checker) bridge(folders []easFolder) (string, error) {
	if len(folders) == 0 {
		return "", errors.New("no folders: FolderSync failed")
	}
	var cal, card int
	for _, f := range folders {
		switch f.typ {
		case 8, 13:
			cal++
		case 9, 14:
			card++
		}
	}
	if cal > 0 && card > 0 {
		return fmt.Sprintf("%d calendar and %d contacts folders", cal, card), nil
	}
	why := fmt.Sprintf("ActiveSync lists %d calendar and %d contacts folders: the mail server's bridge to Hearth is not configured (HEARTH_MAIL_DAV_URL)", cal, card)
	if c.cfg.RequireBridge {
		return "", errors.New(why)
	}
	return "", errSkip{why}
}

// --- JMAP ---

func (c *checker) jmap(ctx context.Context) (string, error) {
	sessURL := c.cfg.JMAPURL
	if sessURL == "" {
		if c.easURL == "" {
			return "", errors.New("no JMAP address: Autodiscover failed and none was given")
		}
		u, _ := url.Parse(c.easURL)
		sessURL = u.Scheme + "://" + u.Host + "/.well-known/jmap"
	}
	call := func(method, u string, body any, out any) error {
		var rd io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return err
		}
		req.SetBasicAuth(c.cfg.Address, c.cfg.Password)
		req.Header.Set("Content-Type", "application/json")
		res, err := c.hc.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
			return fmt.Errorf("%s %s: %d %s", method, u, res.StatusCode, strings.TrimSpace(string(b)))
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
	var sess struct {
		APIURL          string            `json:"apiUrl"`
		PrimaryAccounts map[string]string `json:"primaryAccounts"`
	}
	if err := call("GET", sessURL, nil, &sess); err != nil {
		return "", err
	}
	acct := sess.PrimaryAccounts["urn:ietf:params:jmap:mail"]
	if sess.APIURL == "" || acct == "" {
		return "", fmt.Errorf("session at %s has no apiUrl or mail account", sessURL)
	}
	api, err := c.rebase(sess.APIURL)
	if err != nil {
		return "", err
	}
	if !c.mailSent {
		return "", errors.New("signed in, but no test message to look for: the SMTP check failed")
	}
	deadline := time.Now().Add(c.cfg.Wait)
	for {
		var out struct {
			MethodResponses [][]json.RawMessage `json:"methodResponses"`
		}
		err := call("POST", api, map[string]any{
			"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"},
			"methodCalls": []any{[]any{"Email/query", map[string]any{
				"accountId": acct, "filter": map[string]any{"subject": c.subject},
			}, "q"}},
		}, &out)
		if err != nil {
			return "", err
		}
		if len(out.MethodResponses) != 1 || len(out.MethodResponses[0]) < 2 {
			return "", fmt.Errorf("Email/query: %d responses", len(out.MethodResponses))
		}
		var q struct{ IDs []string }
		if string(out.MethodResponses[0][0]) != `"Email/query"` || json.Unmarshal(out.MethodResponses[0][1], &q) != nil {
			return "", fmt.Errorf("Email/query answered %s %s", out.MethodResponses[0][0], out.MethodResponses[0][1])
		}
		if len(q.IDs) == 1 {
			return fmt.Sprintf("session %s; Email/query found %s", sessURL, q.IDs[0]), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("Email/query found %d messages with the test subject after %v", len(q.IDs), c.cfg.Wait)
		}
		time.Sleep(time.Second)
	}
}

// --- CalDAV and CardDAV on Hearth ---

// dav finds the person's calendars or address books as a phone's profile
// account does: the well-known address, the principal, its home, the
// collections in it, each step a PROPFIND with the same password.
func (c *checker) dav(ctx context.Context, kind string) (string, error) {
	if c.cfg.DAVURL == "" {
		return "", errSkip{"no Hearth address given (DAVURL)"}
	}
	ns, home, coll := "urn:ietf:params:xml:ns:caldav", "calendar-home-set", "calendar"
	if kind == "carddav" {
		ns, home, coll = "urn:ietf:params:xml:ns:carddav", "addressbook-home-set", "addressbook"
	}
	base, err := url.Parse(c.cfg.DAVURL)
	if err != nil {
		return "", err
	}
	propfind := func(u, depth, props string) (string, string, error) {
		body := `<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:x="` + ns + `"><d:prop>` + props + `</d:prop></d:propfind>`
		req, err := http.NewRequestWithContext(ctx, "PROPFIND", u, strings.NewReader(body))
		if err != nil {
			return "", "", err
		}
		req.SetBasicAuth(c.cfg.Address, c.cfg.Password)
		req.Header.Set("Depth", depth)
		req.Header.Set("Content-Type", "application/xml")
		res, err := c.davDo(req, body)
		if err != nil {
			return "", "", err
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if res.StatusCode != 207 {
			return "", "", fmt.Errorf("PROPFIND %s: %d", u, res.StatusCode)
		}
		return string(raw), res.Request.URL.String(), nil
	}
	// The well-known address redirects to the DAV root (davDo follows it
	// with the same PROPFIND, as DAV clients do).
	root, at, err := propfind(base.JoinPath("/.well-known/"+kind).String(), "0", "<d:current-user-principal/>")
	if err != nil {
		return "", err
	}
	principal := firstHref(root, "current-user-principal")
	if principal == "" {
		return "", fmt.Errorf("no current-user-principal at %s", at)
	}
	ref, _ := url.Parse(at)
	pr, _, err := propfind(ref.ResolveReference(&url.URL{Path: principal}).String(), "0", "<x:"+home+"/>")
	if err != nil {
		return "", err
	}
	h := firstHref(pr, home)
	if h == "" {
		return "", fmt.Errorf("no %s on %s", home, principal)
	}
	list, _, err := propfind(ref.ResolveReference(&url.URL{Path: h}).String(), "1", "<d:resourcetype/><d:displayname/>")
	if err != nil {
		return "", err
	}
	n := countCollections(list, coll)
	if n == 0 {
		return "", fmt.Errorf("no %s collections in %s", coll, h)
	}
	return fmt.Sprintf("principal %s, %d %s collection(s) in %s", principal, n, coll, h), nil
}

// davDo sends a DAV request and follows redirects itself, at most five,
// with the same method, body and password on the same host. Go's client
// would turn a redirected PROPFIND into a GET, which no DAV client does.
func (c *checker) davDo(req *http.Request, body string) (*http.Response, error) {
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for range 5 {
		res, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode < 300 || res.StatusCode > 308 || res.Header.Get("Location") == "" {
			return res, nil
		}
		res.Body.Close()
		next, err := req.URL.Parse(res.Header.Get("Location"))
		if err != nil {
			return nil, err
		}
		if next.Host != req.URL.Host {
			return nil, fmt.Errorf("%s redirects to another host, %s: the password is not sent there", req.URL, next)
		}
		r2, err := http.NewRequestWithContext(req.Context(), req.Method, next.String(), strings.NewReader(body))
		if err != nil {
			return nil, err
		}
		r2.Header = req.Header.Clone()
		req = r2
	}
	return nil, fmt.Errorf("%s: more than five redirects", req.URL)
}

// countCollections counts the responses of a multistatus answer whose
// resourcetype holds an element of this local name (calendar,
// addressbook), whatever prefix the server gives its namespace.
func countCollections(doc, kind string) int {
	d := xml.NewDecoder(strings.NewReader(doc))
	n, inType := 0, false
	for {
		t, err := d.Token()
		if err != nil {
			return n
		}
		switch v := t.(type) {
		case xml.StartElement:
			if v.Name.Local == "resourcetype" {
				inType = true
			} else if inType && v.Name.Local == kind {
				n++
			}
		case xml.EndElement:
			if v.Name.Local == "resourcetype" {
				inType = false
			}
		}
	}
}

// firstHref is the first <href> inside the named property of a
// multistatus answer, whatever prefixes the server uses.
func firstHref(doc, prop string) string {
	d := xml.NewDecoder(strings.NewReader(doc))
	in, inHref := false, false
	for {
		t, err := d.Token()
		if err != nil {
			return ""
		}
		switch v := t.(type) {
		case xml.StartElement:
			if v.Name.Local == prop {
				in = true
			} else if in && v.Name.Local == "href" {
				inHref = true
			}
		case xml.CharData:
			if inHref {
				return strings.TrimSpace(string(v))
			}
		case xml.EndElement:
			if v.Name.Local == prop {
				in = false
			}
		}
	}
}
