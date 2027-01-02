package imapjmap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"

	"hearth/internal/jmap"
)

// Conn is one IMAP and SMTP account answering JMAP. One request runs at a
// time per account (the lock, mu): the cache and the command connection are one
// consistent picture, and a mailbox is never busy enough for this to be
// the bottleneck; the slow part is the server, which serialises a
// connection's commands anyway.
type Conn struct {
	cfg     Config
	blobs   BlobStore
	account string // the JMAP account id
	tag     string // this instance's state prefix

	// mu is the account lock, a channel so waiting for it ends with the
	// caller's context (a request never queues past its deadline).
	mu   chan struct{}
	cmd  *link // the command connection, nil until first used
	acct *account
	// noPartial: the server's partial FETCH answers cannot be parsed.
	noPartial bool
	// wholeHeader: the server answers HEADER.FIELDS with nothing.
	wholeHeader bool
}

// New makes a Conn. Nothing connects until the first request.
func New(cfg Config, blobs BlobStore) (*Conn, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if blobs == nil {
		return nil, errors.New("imapjmap: no blob store")
	}
	h := sha256.Sum256([]byte(cfg.IMAP.Auth.Username + "@" + cfg.IMAP.Host))
	var t [4]byte
	_, _ = rand.Read(t[:])
	return &Conn{cfg: cfg, blobs: blobs, account: "A" + hex.EncodeToString(h[:6]), tag: hex.EncodeToString(t[:]),
		acct: newAccount(), mu: make(chan struct{}, 1)}, nil
}

// link is one signed-in IMAP connection and what it has selected.
type link struct {
	c        *imapclient.Client
	raw      net.Conn
	guard    *guard
	caps     imap.CapSet
	selected string
	used     time.Time
}

// dialIMAP opens and signs in one IMAP connection. handler receives
// unsolicited data (IDLE's EXISTS and EXPUNGE).
func (c *Conn) dialIMAP(ctx context.Context, handler *imapclient.UnilateralDataHandler) (*link, error) {
	s := c.cfg.IMAP
	raw, err := c.cfg.dial(ctx, s.addr())
	if err != nil {
		return nil, fmt.Errorf("the IMAP server is not reachable: %w", err)
	}
	// Closing the socket, not a deadline on it: the IMAP library takes the
	// deadline away after every answer.
	late := time.AfterFunc(c.cfg.Timeout, func() { _ = raw.Close() })
	defer late.Stop()
	defer context.AfterFunc(ctx, func() { _ = raw.Close() })()
	g := &guard{}
	opts := &imapclient.Options{UnilateralDataHandler: handler, TLSConfig: c.cfg.tlsFor(s.Host), DebugWriter: g}
	var cl *imapclient.Client
	switch s.Security {
	case TLS:
		cl = imapclient.New(tls.Client(raw, opts.TLSConfig), opts)
	case StartTLS:
		cl, err = imapclient.NewStartTLS(raw, opts)
	default:
		cl = imapclient.New(raw, opts)
	}
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("the IMAP server's TLS failed: %w", err)
	}
	if err := c.signIn(ctx, cl); err != nil {
		cl.Close()
		return nil, err
	}
	caps, err := cl.Capability().Wait()
	if err != nil {
		cl.Close()
		return nil, err
	}
	if caps.Has(imap.CapCondStore) && caps.Has(imap.CapEnable) {
		_, _ = cl.Enable(imap.CapCondStore).Wait()
	}
	return &link{c: cl, raw: raw, guard: g, caps: caps, used: time.Now()}, nil
}

// signIn logs in with the password, or XOAUTH2 with a token (renewed and
// tried once more when the server refuses it).
func (c *Conn) signIn(ctx context.Context, cl *imapclient.Client) error {
	a := c.cfg.IMAP.Auth
	if a.Token == nil {
		return signInError(cl.Login(a.Username, a.Password).Wait())
	}
	var refusal error
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := a.Token(ctx, attempt > 0)
		if err != nil {
			return err
		}
		refusal = signInError(cl.Authenticate(xoauth2(a.Username, tok)))
		if !errors.Is(refusal, jmap.ErrUnauthorized) {
			return refusal
		}
	}
	return refusal
}

// signInError is ErrUnauthorized only when the server refused what it was
// given: that stops the mailbox until the person signs in again. A lost
// connection or a server that is too busy just now passes by itself.
func signInError(err error) error {
	if err == nil {
		return nil
	}
	var no *imap.Error
	refused := errors.As(err, &no) && no.Type != imap.StatusResponseTypeBye &&
		// Gmail says it in words only.
		!strings.Contains(strings.ToLower(no.Text), "too many simultaneous connections")
	if refused {
		switch no.Code {
		case imap.ResponseCodeUnavailable, imap.ResponseCodeLimit, imap.ResponseCodeInUse, imap.ResponseCodeServerBug, imap.ResponseCodeContactAdmin:
			refused = false
		}
	}
	if refused {
		return fmt.Errorf("%w: %v", jmap.ErrUnauthorized, err)
	}
	return fmt.Errorf("the IMAP server could not sign in just now: %w", err)
}

// xoauth2 is Google's and Microsoft's SASL mechanism for OAuth tokens.
// go-sasl has OAUTHBEARER only; XOAUTH2 is what both providers document.
type xoauth2Client struct{ user, token string }

func xoauth2(user, token string) sasl.Client { return &xoauth2Client{user, token} }

func (x *xoauth2Client) Start() (string, []byte, error) {
	return "XOAUTH2", []byte("user=" + x.user + "\x01auth=Bearer " + x.token + "\x01\x01"), nil
}

// Next answers the server's error challenge (a JSON status) with an empty
// response, as the mechanism requires, so the server ends the exchange.
func (x *xoauth2Client) Next([]byte) ([]byte, error) { return []byte{}, nil }

// withIMAP runs fn on the command connection, connecting first when
// needed. Every operation has a deadline, and ctx ending cuts it short. A
// connection that sat idle is checked with NOOP before use, so a server
// that dropped it is redialled before anything is sent (nothing is ever
// sent twice). Callers hold c.mu.
func (c *Conn) withIMAP(ctx context.Context, fn func(*link) error) error {
	if c.cmd != nil {
		select {
		case <-c.cmd.c.Closed():
			c.cmd = nil
		default:
		}
	}
	if c.cmd != nil && time.Since(c.cmd.used) > 30*time.Second {
		raw := c.cmd.raw
		late := time.AfterFunc(10*time.Second, func() { _ = raw.Close() })
		if err := c.cmd.c.Noop().Wait(); err != nil || !late.Stop() {
			c.dropCmd()
		}
	}
	if c.cmd == nil {
		l, err := c.dialIMAP(ctx, nil)
		if err != nil {
			return err
		}
		c.cmd = l
	}
	l := c.cmd
	l.guard.reset()
	_ = l.raw.SetDeadline(time.Now().Add(c.cfg.Timeout))
	stop := context.AfterFunc(ctx, func() { _ = l.raw.Close() })
	err := fn(l)
	cut := !stop()
	l.used = time.Now()
	if cut || err != nil && isConnError(err) {
		c.dropCmd()
	} else {
		_ = l.raw.SetDeadline(time.Time{})
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c *Conn) dropCmd() {
	if c.cmd != nil {
		c.cmd.c.Close()
		c.cmd = nil
	}
}

// isConnError says whether the connection itself failed (as opposed to
// the server answering NO or BAD), so it must not be used again.
func isConnError(err error) bool {
	var ne net.Error
	var imapErr *imap.Error
	if errors.As(err, &imapErr) {
		return false
	}
	return errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF)
}

// selectFolder makes name the selected folder of l.
func (l *link) selectFolder(name string) (*imap.SelectData, error) {
	d, err := l.c.Select(name, &imap.SelectOptions{CondStore: l.caps.Has(imap.CapCondStore)}).Wait()
	if err != nil {
		l.selected = ""
		return nil, err
	}
	l.selected = name
	return d, nil
}

// lock takes the account lock, or gives up when ctx ends.
func (c *Conn) lock(ctx context.Context) error {
	select {
	case c.mu <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Conn) unlock() { <-c.mu }

// handlers maps JMAP methods to the code that answers them.
func (c *Conn) handlers() map[string]handlerFunc {
	h := map[string]handlerFunc{
		"Core/echo": func(_ context.Context, _ *exchange, a json.RawMessage) (reply, error) {
			return reply{"Core/echo", a, nil}, nil
		},
		"Mailbox/get":           c.mailboxGet,
		"Mailbox/set":           c.mailboxSet,
		"Mailbox/changes":       c.mailboxChanges,
		"Email/query":           c.emailQuery,
		"Email/get":             c.emailGet,
		"Email/set":             c.emailSet,
		"Email/import":          c.emailImport,
		"Email/changes":         c.emailChanges,
		"Thread/get":            c.threadGet,
		"Identity/get":          c.identityGet,
		"EmailSubmission/set":   c.submissionSet,
		"EmailSubmission/get":   c.submissionGet,
		"EmailSubmission/query": c.submissionQuery,
	}
	if c.cfg.Sieve.Host != "" {
		h["SieveScript/get"] = c.sieveGet
		h["SieveScript/set"] = c.sieveSet
		h["VacationResponse/get"] = c.vacationGet
		h["VacationResponse/set"] = c.vacationSet
	}
	return h
}

// Do answers one JMAP request.
func (c *Conn) Do(ctx context.Context, request []byte) ([]byte, error) {
	var req jmap.Request
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, fmt.Errorf("imapjmap: not a JMAP request: %w", err)
	}
	if err := c.lock(ctx); err != nil {
		return nil, err
	}
	defer c.unlock()
	handlers := c.handlers()
	x := &exchange{decoded: map[string]any{}, created: map[string]string{}}
	for _, call := range req.MethodCalls {
		resp := c.run(ctx, x, handlers, call)
		x.responses = append(x.responses, resp...)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return json.Marshal(jmap.Response{MethodResponses: x.responses, SessionState: "1"})
}

func (c *Conn) run(ctx context.Context, x *exchange, handlers map[string]handlerFunc, call jmap.Invocation) []jmap.Invocation {
	fail := func(err error) []jmap.Invocation {
		var me *jmap.MethodError
		if !errors.As(err, &me) {
			if errors.Is(err, jmap.ErrUnauthorized) {
				me = &jmap.MethodError{Type: "forbidden", Description: err.Error()}
			} else {
				me = &jmap.MethodError{Type: "serverFail", Description: err.Error()}
			}
		}
		return []jmap.Invocation{jmap.Call("error", me, call.ID)}
	}
	h, ok := handlers[call.Name]
	if !ok {
		return fail(methodErr("unknownMethod", call.Name))
	}
	args, err := x.resolveArgs(call.Args)
	if err != nil {
		return fail(err)
	}
	var acct struct {
		AccountID *string `json:"accountId"`
	}
	_ = json.Unmarshal(args, &acct)
	if acct.AccountID != nil && *acct.AccountID != c.account {
		return fail(methodErr("accountNotFound", ""))
	}
	r, err := h(ctx, x, args)
	if err != nil {
		return fail(err)
	}
	out := []jmap.Invocation{jmap.Call(r.name, r.args, call.ID)}
	for _, e := range r.extra {
		e.ID = call.ID
		out = append(out, e)
	}
	return out
}

// Session describes the account. URLs are placeholders: Hearth reaches
// this Conn through its methods, never by URL.
func (c *Conn) Session(context.Context) (*jmap.Session, error) {
	caps := map[string]any{
		jmap.CapCore: map[string]any{
			"maxSizeUpload": c.cfg.MaxUpload, "maxConcurrentUpload": 4, "maxSizeRequest": 10 << 20,
			"maxConcurrentRequests": 4, "maxCallsInRequest": 32, "maxObjectsInGet": 1000, "maxObjectsInSet": 1000,
			"collationAlgorithms": []string{"i;ascii-casemap"},
		},
		jmap.CapMail:       map[string]any{},
		jmap.CapSubmission: map[string]any{},
	}
	acctCaps := map[string]any{
		jmap.CapMail: map[string]any{"maxMailboxesPerEmail": 1, "maxMailboxDepth": nil, "maxSizeMailboxName": 255,
			"maxSizeAttachmentsPerEmail": c.cfg.MaxUpload, "emailQuerySortOptions": []string{"receivedAt"}, "mayCreateTopLevelMailbox": true},
		jmap.CapSubmission: map[string]any{"maxDelayedSend": 0, "submissionExtensions": map[string]any{}},
	}
	if c.cfg.Sieve.Host != "" {
		caps[jmap.CapSieve] = map[string]any{}
		caps[jmap.CapVacation] = map[string]any{}
		acctCaps[jmap.CapSieve] = map[string]any{"maxSizeScriptName": 128, "maxNumberScripts": 16, "sieveExtensions": []string{}}
		acctCaps[jmap.CapVacation] = map[string]any{}
	}
	primary := map[string]string{}
	for k := range caps {
		if k != jmap.CapCore {
			primary[k] = c.account
		}
	}
	raw, err := json.Marshal(map[string]any{
		"capabilities":    caps,
		"accounts":        map[string]any{c.account: map[string]any{"name": c.cfg.Name, "isPersonal": true, "isReadOnly": false, "accountCapabilities": acctCaps}},
		"primaryAccounts": primary,
		"username":        c.cfg.IMAP.Auth.Username,
		"apiUrl":          "imap:api",
		"downloadUrl":     "imap:download/{accountId}/{blobId}/{name}?type={type}",
		"uploadUrl":       "imap:upload/{accountId}",
		"eventSourceUrl":  "imap:events?types={types}&closeafter={closeafter}&ping={ping}",
		"state":           "1",
	})
	if err != nil {
		return nil, err
	}
	return jmap.ParseSession(raw)
}

// Close logs out of the command connection.
func (c *Conn) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.lock(ctx); err != nil {
		return err
	}
	defer c.unlock()
	if c.cmd != nil {
		_ = c.cmd.raw.SetDeadline(time.Now().Add(5 * time.Second))
		_ = c.cmd.c.Logout().Wait()
		c.dropCmd()
	}
	return nil
}

var _ jmap.Conn = (*Conn)(nil)
