package imapjmap

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Rules and out of office for IMAP accounts whose server offers
// ManageSieve (RFC 5804; Dovecot's Pigeonhole, Fastmail, many hosts),
// presented as JMAP's SieveScript (RFC 9661) and VacationResponse
// (RFC 8621 8). The web app writes its rules as a Sieve script either way,
// so the same code serves JMAP and IMAP accounts.
//
// Out of office is kept as a script of its own named "vacation", as
// Hearth Mail and Stalwart do, with the settings in a comment at its top so
// they read back exactly. Enabling it activates that script unless
// another is active (the web app's rules script then includes it).

const vacationScript = "vacation"
const vacationMark = "# hearth-vacation: "

// maxSieve bounds what one ManageSieve connection sends, and so a script:
// servers allow about a megabyte for one.
const maxSieve = 16 << 20

// sieveReader reads a connection, up to maxSieve.
func sieveReader(r io.Reader) *bufio.Reader { return bufio.NewReader(io.LimitReader(r, maxSieve)) }

// sieveSession is one signed-in ManageSieve connection.
type sieveSession struct {
	conn net.Conn
	r    *bufio.Reader
}

func (c *Conn) openSieve(ctx context.Context) (*sieveSession, error) {
	s := c.cfg.Sieve
	raw, err := c.cfg.dial(ctx, s.addr())
	if err != nil {
		return nil, fmt.Errorf("the ManageSieve server is not reachable: %w", err)
	}
	_ = raw.SetDeadline(time.Now().Add(c.cfg.Timeout))
	ss := &sieveSession{conn: raw, r: sieveReader(raw)}
	tc := c.cfg.tlsFor(s.Host)
	if s.Security == TLS {
		tconn := tls.Client(raw, tc)
		ss.conn, ss.r = tconn, sieveReader(tconn)
	}
	if _, err := ss.response(); err != nil {
		raw.Close()
		return nil, err
	}
	if s.Security == StartTLS {
		if _, err := ss.cmd("STARTTLS"); err != nil {
			raw.Close()
			return nil, err
		}
		tconn := tls.Client(raw, tc)
		ss.conn, ss.r = tconn, sieveReader(tconn)
		if _, err := ss.response(); err != nil { // capabilities again
			raw.Close()
			return nil, err
		}
	}
	a := s.Auth
	var mech, resp string
	if a.Token != nil {
		tok, err := a.Token(ctx, false)
		if err != nil {
			raw.Close()
			return nil, err
		}
		mech, resp = "XOAUTH2", "user="+a.Username+"\x01auth=Bearer "+tok+"\x01\x01"
	} else {
		mech, resp = "PLAIN", "\x00"+a.Username+"\x00"+a.Password
	}
	if _, err := ss.cmd("AUTHENTICATE " + quoteSieve(mech) + " " + quoteSieve(base64.StdEncoding.EncodeToString([]byte(resp)))); err != nil {
		raw.Close()
		return nil, fmt.Errorf("the ManageSieve server refused the sign-in: %w", err)
	}
	return ss, nil
}

func (s *sieveSession) close() {
	_, _ = s.cmd("LOGOUT")
	s.conn.Close()
}

// cmd sends a line and reads the answer up to OK, NO or BYE.
func (s *sieveSession) cmd(line string) ([]string, error) {
	if _, err := io.WriteString(s.conn, line+"\r\n"); err != nil {
		return nil, err
	}
	return s.response()
}

// literal sends a command whose last argument is a non-synchronising
// literal ({n+}), as PUTSCRIPT needs for the script.
func (s *sieveSession) literal(prefix, body string) ([]string, error) {
	if _, err := fmt.Fprintf(s.conn, "%s {%d+}\r\n%s\r\n", prefix, len(body), body); err != nil {
		return nil, err
	}
	return s.response()
}

// response reads lines until the status line; literals ({n}) are read
// whole and returned as one line.
func (s *sieveSession) response() ([]string, error) {
	var lines []string
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case upper == "OK" || strings.HasPrefix(upper, "OK "):
			return lines, nil
		case upper == "NO" || strings.HasPrefix(upper, "NO ") || strings.HasPrefix(upper, "BYE"):
			// A reason of several lines comes as a literal (Dovecot's, for
			// what is wrong in a script).
			if i := strings.LastIndexByte(line, '{'); i >= 0 && strings.HasSuffix(line, "}") {
				text, err := s.readLiteral(line[i:])
				if err != nil {
					return nil, err
				}
				line = line[:i] + text
				if _, err := s.r.ReadString('\n'); err != nil {
					return nil, err
				}
			}
			return nil, errors.New(strings.TrimSpace(line))
		case strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}"):
			text, err := s.readLiteral(line)
			if err != nil {
				return nil, err
			}
			lines = append(lines, text)
		default:
			lines = append(lines, line)
		}
	}
}

// readLiteral reads the text whose length was given as {n} or {n+}.
func (s *sieveSession) readLiteral(length string) (string, error) {
	n, err := strconv.Atoi(strings.Trim(length, "{}+"))
	if err != nil || n < 0 || n > maxSieve {
		return "", errors.New("the ManageSieve server gave a length that cannot be: " + length)
	}
	buf := make([]byte, n)
	_, err = io.ReadFull(s.r, buf)
	return string(buf), err
}

func quoteSieve(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// script is one listed script.
type script struct {
	name   string
	active bool
}

func (s *sieveSession) list() ([]script, error) {
	lines, err := s.cmd("LISTSCRIPTS")
	if err != nil {
		return nil, err
	}
	var out []script
	for _, l := range lines {
		end := strings.LastIndex(l, `"`)
		if end < 1 || l[0] != '"' {
			continue
		}
		name := strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(l[1:end])
		out = append(out, script{name: name, active: strings.Contains(strings.ToUpper(l[end:]), "ACTIVE")})
	}
	return out, nil
}

func (s *sieveSession) get(name string) (string, error) {
	lines, err := s.cmd("GETSCRIPT " + quoteSieve(name))
	if err != nil {
		return "", err
	}
	if len(lines) == 0 {
		return "", nil
	}
	return lines[0], nil
}

func (s *sieveSession) put(name, body string) error {
	_, err := s.literal("PUTSCRIPT "+quoteSieve(name), body)
	return err
}

func (s *sieveSession) activate(name string) error {
	_, err := s.cmd("SETACTIVE " + quoteSieve(name))
	return err
}

// Script ids and blob ids carry the script's name.
func scriptID(name string) string { return "s" + hex.EncodeToString([]byte(name)) }
func scriptBlob(name string) string {
	return "v" + hex.EncodeToString([]byte(name))
}
func nameOf(id string) (string, bool) {
	if len(id) < 2 || (id[0] != 's' && id[0] != 'v') {
		return "", false
	}
	b, err := hex.DecodeString(id[1:])
	return string(b), err == nil
}

func (c *Conn) sieveGet(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	ss, err := c.openSieve(ctx)
	if err != nil {
		return reply{}, err
	}
	defer ss.close()
	list, err := ss.list()
	if err != nil {
		return reply{}, err
	}
	out := []any{}
	for _, s := range list {
		out = append(out, map[string]any{"id": scriptID(s.name), "name": s.name, "blobId": scriptBlob(s.name), "isActive": s.active})
	}
	return reply{name: "SieveScript/get", args: map[string]any{"accountId": c.account, "state": "1", "list": out, "notFound": []string{}}}, nil
}

// sieveText reads a script for a "v" blob id (Download).
func (c *Conn) sieveText(ctx context.Context, blobID string) ([]byte, error) {
	name, ok := nameOf(blobID)
	if !ok {
		return nil, ErrBlobNotFound
	}
	ss, err := c.openSieve(ctx)
	if err != nil {
		return nil, err
	}
	defer ss.close()
	body, err := ss.get(name)
	if err != nil {
		return nil, ErrBlobNotFound
	}
	return []byte(body), nil
}

func (c *Conn) sieveSet(ctx context.Context, x *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		Create map[string]struct {
			Name   string `json:"name"`
			BlobID string `json:"blobId"`
		} `json:"create"`
		Update map[string]struct {
			BlobID string `json:"blobId"`
		} `json:"update"`
		Destroy                   []string `json:"destroy"`
		OnSuccessActivateScript   *string  `json:"onSuccessActivateScript"`
		OnSuccessDeactivateScript bool     `json:"onSuccessDeactivateScript"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	ss, err := c.openSieve(ctx)
	if err != nil {
		return reply{}, err
	}
	defer ss.close()
	created := map[string]map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}
	destroyed := []string{}
	notDestroyed := map[string]any{}
	body := func(blob string) (string, error) {
		b, _, err := c.blobBytes(ctx, blob)
		return string(b), err
	}
	for key, s := range args.Create {
		text, err := body(s.BlobID)
		if err != nil {
			notCreated[key] = setErr("blobNotFound", "")
			continue
		}
		if err := ss.put(s.Name, text); err != nil {
			notCreated[key] = setErr("invalidSieve", err.Error())
			continue
		}
		created[key] = map[string]any{"id": scriptID(s.Name), "blobId": scriptBlob(s.Name), "isActive": false}
	}
	x.record(created)
	for id, u := range args.Update {
		name, ok := nameOf(id)
		text, err := body(u.BlobID)
		if !ok || err != nil {
			notUpdated[id] = setErr("notFound", "")
			continue
		}
		if err := ss.put(name, text); err != nil {
			notUpdated[id] = setErr("invalidSieve", err.Error())
			continue
		}
		updated[id] = nil
	}
	for _, id := range args.Destroy {
		name, ok := nameOf(id)
		if !ok {
			notDestroyed[id] = setErr("notFound", "")
			continue
		}
		if _, err := ss.cmd("DELETESCRIPT " + quoteSieve(name)); err != nil {
			notDestroyed[id] = setErr("scriptIsActive", err.Error())
			continue
		}
		destroyed = append(destroyed, id)
	}
	if args.OnSuccessActivateScript != nil {
		id, _ := x.id(*args.OnSuccessActivateScript)
		if name, ok := nameOf(id); ok {
			if err := ss.activate(name); err != nil {
				return reply{}, err
			}
		}
	} else if args.OnSuccessDeactivateScript {
		if err := ss.activate(""); err != nil {
			return reply{}, err
		}
	}
	return reply{name: "SieveScript/set", args: map[string]any{"accountId": c.account, "oldState": "1", "newState": "1",
		"created": created, "notCreated": notCreated, "updated": updated, "notUpdated": notUpdated,
		"destroyed": destroyed, "notDestroyed": notDestroyed}}, nil
}

// vacation is the VacationResponse singleton.
type vacation struct {
	IsEnabled bool       `json:"isEnabled"`
	FromDate  *time.Time `json:"fromDate"`
	ToDate    *time.Time `json:"toDate"` // the first moment after the absence
	Subject   *string    `json:"subject"`
	TextBody  *string    `json:"textBody"`
	HTMLBody  *string    `json:"htmlBody"`
}

func (c *Conn) vacationGet(ctx context.Context, _ *exchange, _ json.RawMessage) (reply, error) {
	ss, err := c.openSieve(ctx)
	if err != nil {
		return reply{}, err
	}
	defer ss.close()
	v, err := readVacation(ss)
	if err != nil {
		return reply{}, err
	}
	obj := map[string]any{"id": "singleton", "isEnabled": v.IsEnabled, "fromDate": v.FromDate, "toDate": v.ToDate,
		"subject": v.Subject, "textBody": v.TextBody, "htmlBody": v.HTMLBody}
	return reply{name: "VacationResponse/get", args: map[string]any{"accountId": c.account, "state": "1", "list": []any{obj}, "notFound": []string{}}}, nil
}

func readVacation(ss *sieveSession) (vacation, error) {
	var v vacation
	list, err := ss.list()
	if err != nil {
		return v, err
	}
	for _, s := range list {
		if s.name != vacationScript {
			continue
		}
		text, err := ss.get(s.name)
		if err != nil {
			return v, err
		}
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, vacationMark) {
				_ = json.Unmarshal([]byte(strings.TrimSpace(l[len(vacationMark):])), &v)
			}
		}
	}
	return v, nil
}

func (c *Conn) vacationSet(ctx context.Context, _ *exchange, raw json.RawMessage) (reply, error) {
	var args struct {
		Update map[string]json.RawMessage `json:"update"`
	}
	if err := decode(raw, &args); err != nil {
		return reply{}, err
	}
	patch, ok := args.Update["singleton"]
	if !ok {
		return reply{}, methodErr("invalidArguments", "only the singleton exists")
	}
	ss, err := c.openSieve(ctx)
	if err != nil {
		return reply{}, err
	}
	defer ss.close()
	v, err := readVacation(ss)
	if err != nil {
		return reply{}, err
	}
	if err := json.Unmarshal(patch, &v); err != nil {
		return reply{}, methodErr("invalidArguments", err.Error())
	}
	if err := ss.put(vacationScript, vacationSieve(v)); err != nil {
		return reply{}, err
	}
	list, err := ss.list()
	if err != nil {
		return reply{}, err
	}
	active := ""
	for _, s := range list {
		if s.active {
			active = s.name
		}
	}
	switch {
	case v.IsEnabled && active == "":
		err = ss.activate(vacationScript)
	case !v.IsEnabled && active == vacationScript:
		err = ss.activate("")
	}
	if err != nil {
		return reply{}, err
	}
	return reply{name: "VacationResponse/set", args: map[string]any{"accountId": c.account, "oldState": "1", "newState": "1",
		"updated": map[string]any{"singleton": nil}, "notUpdated": map[string]any{}}}, nil
}

// vacationSieve is the script for an out-of-office setting: a reply once
// a day per sender, within the dates when they are set.
func vacationSieve(v vacation) string {
	head, _ := json.Marshal(v)
	lines := []string{`require ["vacation", "date", "relational"];`, vacationMark + string(head)}
	if !v.IsEnabled {
		return strings.Join(lines, "\r\n") + "\r\n"
	}
	conds := vacationWindow(v)
	text := ""
	if v.TextBody != nil {
		text = *v.TextBody
	}
	action := "vacation :days 1"
	if v.Subject != nil && *v.Subject != "" {
		action += " :subject " + quoteSieve(*v.Subject)
	}
	action += " " + quoteSieve(text) + ";"
	if len(conds) > 0 {
		lines = append(lines, "if allof("+strings.Join(conds, ", ")+") {", "\t"+action, "}")
	} else {
		lines = append(lines, action)
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

// vacationWindow is the tests that hold from FromDate until just before
// ToDate, both moments (RFC 8621 8). They are compared to the second in
// UTC, never as days: the person's midnight is another day's evening in
// UTC, and without :zone the server's own time zone would decide, so the
// replies started and stopped up to a day early or late. "iso8601" is
// "2026-12-19T23:00:00+00:00"; the bare seconds sort just before it.
func vacationWindow(v vacation) []string {
	var conds []string
	add := func(op string, t *time.Time) {
		if t != nil {
			conds = append(conds, `currentdate :zone "+0000" :value "`+op+`" "iso8601" `+quoteSieve(t.UTC().Format("2006-01-02T15:04:05")))
		}
	}
	add("ge", v.FromDate)
	add("lt", v.ToDate)
	return conds
}
