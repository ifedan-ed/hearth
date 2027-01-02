// Package tries is Hearth's one control on guessing a secret: a password,
// an authenticator or backup code, an app password, a public link's
// password, a signer's emailed code, a vault password. It follows
// Microsoft's Smart Lockout and NIST SP 800-63B 5.2.2: wrong tries are
// counted per account and per kind of secret, the waits grow, and nothing
// is ever locked for good.
//
// The ladders, the same numbers as another app and Tools:
//
//	                       free  then                               closed a day at
//	stranger  password     2     1 min after 3rd, 5 min after 4th   5th wrong
//	stranger  each code    1     1 min after 2nd                    3rd wrong
//	known     password     4     1, 5, 15 min, 1 h, 4 h, 5th..9th   10th wrong
//	known     each code    2     1 min after 3rd, 5 min after 4th   5th wrong
//
// "Password" is every secret a person chooses (the account's, an app
// password, a link's, the vault's); "code" every one Hearth or an
// authenticator makes (TOTP, backup, mailed codes). The day runs from the
// last wrong try; a right answer clears the count. A known device (a
// browser or phone that signed in to this account before, known.go in
// internal/auth) has a count of its own, so a stranger's wrong tries
// never shut the owner out on their usual device, and the owner's
// mistakes there never add to the stranger's count.
//
// A try is counted (INCR) before its secret is judged, so tries sent all
// at once are held to the ladder too (the ones past its top wait for their
// turn, Begin); one that could not be judged (the database failed) is given
// back (Void). Every wrong try a stranger makes
// also counts against their network (an IPv4 address, or an IPv6 /64: one
// subscriber's block) up to SIGNIN_FAILURES_PER_IP in
// SIGNIN_WINDOW_MINUTES, in the same way: counted first and given back
// when it was right or never judged, so a burst under many names is held
// to the ceiling before any password is hashed. It is a high flood
// ceiling against one network spraying many accounts, never low enough to
// hold back a household. Known devices skip that ceiling: a phone behind a carrier's shared address is never
// held back by someone else on it.
//
// The refusal is the same sentence for every account, real or not ("Too
// many tries. Wait 5 minutes."): callers count a login that matches no
// account under the login itself, so the answers never tell which exist.
// With Valkey away a try is refused as unavailable, never let through
// uncounted.
//
// A public link's password (BeginLink) climbs the stranger's ladder per
// link and network: a link's visitors are nobody's account and have no
// known device, so the network is what tells them apart, and two wrong
// tries from a stranger elsewhere never lock the link for the people it
// was sent to (review 2026-12-15, S3). Against guessing spread over many
// networks, all of a link's wrong tries together close it to strangers
// for a day at LinkCeiling.
//
// Keys (Hearth's Valkey, kv.Prefix first): tries:<kind>:<subject>[:<device>]
// the count, living a day from the last try; tries-wait:<same> the time the
// next try is allowed, in Unix milliseconds, living until then; tries-net:
// <network> a network's wrong tries in its window; tries-link:<link> a
// link's wrong tries from every network, living a day from the first.
package tries

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/fault"
	"hearth/internal/kv"
)

// The kinds of secret, each counted apart (a wrong code never spends a
// password try). Passkeys have none: an assertion cannot be guessed, so a
// failed one counts against the network only (Begin with no subject).
const (
	Password      = "password"
	TOTP          = "totp"
	EmailCode     = "email_code"
	BackupCode    = "backup_code"
	AppPassword   = "app_password"
	LinkPassword  = "link_password"
	SignCode      = "sign_code"
	VaultPassword = "vault_password"
	Passkey       = "passkey"
	// WebTicket: the native app's one-time ticket for its web view
	// (internal/auth webticket.go); 256 random bits, so, as a passkey,
	// counted against the network only.
	WebTicket = "web_ticket"
	// AppHandoff: the code an app session gives another app on the same
	// device (internal/auth handoff.go); 256 random bits, counted against
	// the network only.
	AppHandoff = "app_handoff"
	// AppSignin: the code a sign-in on the web page gives a native app
	// (internal/auth appsignin.go); 256 random bits, counted against the
	// network only.
	AppSignin = "app_signin"
	// Invite: an invitation's link (internal/users invites.go), 256
	// random bits too, counted against the network only.
	Invite = "invite"
	// Reset: a password reset's link (internal/auth reset.go), and
	// Signup: the link confirming an account somebody asked for
	// (internal/users signup.go): 256 random bits each, counted against
	// the network only.
	Reset  = "reset"
	Signup = "signup"
	// SSO: the organisation's sign-in's round trip (its state), link
	// ticket and the app's code (internal/sso), 256 random bits each,
	// counted against the network only.
	SSO = "sso"
	// DavProfile: the one-time link to a contacts-and-calendars profile
	// for Apple's systems (internal/auth davprofile.go), 256 random bits,
	// counted against the network only.
	DavProfile = "dav_profile"
	// SCIM: the directory's provisioning token (internal/scim), 256
	// random bits, counted against the network only.
	SCIM = "scim"
	// Kerberos: a Negotiate token that fails its check with the keytab
	// (internal/kerbsignin). A ticket cannot be guessed, so, as a
	// passkey, counted against the network only; a computer that merely
	// has no ticket (NTLM, a clock off) is not counted at all.
	Kerberos = "kerberos"
)

// Closed is how long a count lives after its last try, and so how long a
// kind stays closed once a ladder's top is reached.
const Closed = 24 * time.Hour

// ladder is the waits after each wrong try short of the top (waits[n-1]
// after the n-th; 0 for none) and the top, where the kind closes.
type ladder struct {
	waits []time.Duration
	top   int64
}

var (
	strangerPassword = ladder{waits: []time.Duration{0, 0, time.Minute, 5 * time.Minute}, top: 5}
	strangerCode     = ladder{waits: []time.Duration{0, time.Minute}, top: 3}
	knownPassword    = ladder{waits: []time.Duration{0, 0, 0, 0, time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 4 * time.Hour}, top: 10}
	knownCode        = ladder{waits: []time.Duration{0, 0, time.Minute, 5 * time.Minute}, top: 5}
)

// isCode says which ladders a kind climbs: a code's (made by Hearth or an
// authenticator) or a password's (chosen by a person).
func isCode(kind string) bool {
	switch kind {
	case TOTP, BackupCode, EmailCode, SignCode:
		return true
	}
	return false
}

// ladderFor is the ladder of a kind for a stranger or a known device.
func ladderFor(kind string, known bool) ladder {
	switch {
	case isCode(kind) && known:
		return knownCode
	case isCode(kind):
		return strangerCode
	case known:
		return knownPassword
	}
	return strangerPassword
}

// wait is the wait after the n-th wrong try: Closed at the top.
func (l ladder) wait(n int64) time.Duration {
	if n >= l.top {
		return Closed
	}
	if n < 1 || int(n) > len(l.waits) {
		return 0
	}
	return l.waits[n-1]
}

// ErrUnavailable answers a try while Valkey cannot count it.
var ErrUnavailable = fault.New(503, "signin_unavailable", "Signing in is unavailable. Try again in a moment.")

// TooMany is the refusal while a wait runs: the same sentence for every
// account, with Retry-After.
func TooMany(d time.Duration) *fault.Error {
	return &fault.Error{Status: 429, Code: "too_many_tries", Message: "Too many tries. Wait " + waitText(d) + ".", RetryAfter: d}
}

// waitText is a wait said plainly: minutes, rounded up, under two hours;
// hours, rounded up, beyond.
func waitText(d time.Duration) string {
	m := int64((d + time.Minute - 1) / time.Minute)
	switch {
	case m <= 1:
		return "1 minute"
	case m < 120:
		return fmt.Sprintf("%d minutes", m)
	}
	return fmt.Sprintf("%d hours", (m+59)/60)
}

// Counter counts tries in Valkey, so every instance sees the same counts.
type Counter struct {
	kv         valkey.Client
	perNetwork int64
	window     time.Duration
	// now is the clock waits are judged by; tests move it.
	now func() time.Time
}

// New makes a Counter with the network ceiling (config.Signin).
func New(c valkey.Client, perNetwork int, window time.Duration) *Counter {
	return &Counter{kv: c, perNetwork: int64(perNetwork), window: window, now: time.Now}
}

// Window is how long a network's wrong tries are counted
// (SIGNIN_WINDOW_MINUTES).
func (c *Counter) Window() time.Duration { return c.window }

// NetworkClosed reports whether the network of ip is at its ceiling of
// wrong tries now: what a refusal (TooMany) was for, when the caller
// needs to tell a network held back from one secret held back. A
// failure to ask counts as not closed.
func (c *Counter) NetworkClosed(ctx context.Context, ip netip.Addr) bool {
	n, err := c.kv.Do(ctx, c.kv.B().Get().Key(kv.Prefix+"tries-net:"+Network(ip)).Build()).AsInt64()
	return err == nil && n >= c.perNetwork
}

// SetClock replaces the clock (tests).
func (c *Counter) SetClock(now func() time.Time) { c.now = now }

// Network is the block an address belongs to for counting: the address
// itself for IPv4, its /64 for IPv6, so rotating through one's own block
// does not reset the count.
func Network(ip netip.Addr) string {
	if ip.Is6() && !ip.Is4In6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.Unmap().String()
}

// Account is the subject for an account found by its id (its username
// and its address count as one).
func Account(id int64) string { return "u" + strconv.FormatInt(id, 10) }

// Unknown is the subject for a name that matches no account: a hash of
// the name trimmed and lower-cased, so no typed name is kept in Valkey.
func Unknown(name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(name))))
	return "n" + hex.EncodeToString(sum[:16])
}

// Try is one counted try in progress. Exactly one of Wrong, Right or Void
// ends it.
type Try struct {
	c       *Counter
	ladder  ladder
	count   string // "" for a network-only try
	waitKey string
	net     string // "" for a known device's try
	// netCounted: Begin has counted this try on net already.
	netCounted bool
	// wide is a link's count over every network (BeginLink), "" else.
	wide string
	n    int64
}

// LinkCeiling is how many wrong passwords one link takes in a day from
// all networks together before it is closed to every stranger until the
// day is out. Each network is held to the stranger's ladder (five a day)
// before that, so reaching it takes some twenty networks at once: a
// guessing farm, never a passer-by.
const LinkCeiling = 100

// BeginLink is Begin for a public link's password (link: the link's own
// key, its token with a prefix per kind of link). The ladder counts per
// link and the visitor's network (Network); the link's count over every
// network is checked against LinkCeiling first.
func (c *Counter) BeginLink(ctx context.Context, link string, ip netip.Addr) (*Try, error) {
	wide := kv.Prefix + "tries-link:" + link
	n, err := c.kv.Do(ctx, c.kv.B().Get().Key(wide).Build()).AsInt64()
	if err != nil && !valkey.IsValkeyNil(err) {
		return nil, ErrUnavailable
	}
	if n >= LinkCeiling {
		ms, err := c.kv.Do(ctx, c.kv.B().Pttl().Key(wide).Build()).AsInt64()
		if err != nil {
			return nil, ErrUnavailable
		}
		return nil, TooMany(max(time.Duration(ms)*time.Millisecond, time.Second))
	}
	t, err := c.Begin(ctx, LinkPassword, link+"@"+Network(ip), "", ip)
	if err != nil {
		return nil, err
	}
	t.wide = wide
	return t, nil
}

// Begin is called before a secret is judged. kind is one of the kinds
// above; subject says whose count (Account(id), a typed login, a link's
// token), "" for a try counted against the network alone; device is a
// known device's id ("" for a stranger), which picks its own count and
// skips the network ceiling. Refused (TooMany) while a wait runs or at the
// top, ErrUnavailable without Valkey.
//
// Tries sent together may be more than the ladder's top before any is
// judged: a phone opening its connections with the right password, ten
// letters leaving at once. The ones past the top wait for the others'
// answers, which clear the count or close it.
func (c *Counter) Begin(ctx context.Context, kind, subject, device string, ip netip.Addr) (*Try, error) {
	for range 40 {
		t, err := c.begin(ctx, kind, subject, device, ip)
		if err != errTogether {
			return t, err
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return nil, ErrUnavailable
		}
	}
	return nil, TooMany(time.Second)
}

// errTogether: the ladder's places are all taken by tries not judged yet.
var errTogether = errors.New("tries: too many at one moment")

func (c *Counter) begin(ctx context.Context, kind, subject, device string, ip netip.Addr) (*Try, error) {
	t := &Try{c: c, ladder: ladderFor(kind, false)}
	if device == "" || subject == "" {
		t.net = kv.Prefix + "tries-net:" + Network(ip)
		n, err := c.kv.Do(ctx, c.kv.B().Get().Key(t.net).Build()).AsInt64()
		if err != nil && !valkey.IsValkeyNil(err) {
			return nil, ErrUnavailable
		}
		if n >= c.perNetwork {
			return nil, c.networkWait(ctx, t.net)
		}
	}
	if subject == "" {
		return t, nil
	}
	name := kind + ":" + subject
	if device != "" {
		name += ":" + device
		t.ladder = ladderFor(kind, true)
	}
	t.count, t.waitKey = kv.Prefix+"tries:"+name, kv.Prefix+"tries-wait:"+name
	raw, err := c.kv.Do(ctx, c.kv.B().Get().Key(t.waitKey).Build()).ToString()
	if err != nil && !valkey.IsValkeyNil(err) {
		return nil, ErrUnavailable
	}
	if until, _ := strconv.ParseInt(raw, 10, 64); until > c.now().UnixMilli() {
		return nil, TooMany(time.Duration(until-c.now().UnixMilli()) * time.Millisecond)
	}
	cmds := []valkey.Completed{c.kv.B().Incr().Key(t.count).Build(),
		c.kv.B().Pexpire().Key(t.count).Milliseconds(Closed.Milliseconds()).Build()}
	if t.net != "" {
		cmds = append(cmds, c.countNetwork(t.net)...)
	}
	res := c.kv.DoMulti(ctx, cmds...)
	if t.n, err = res[0].AsInt64(); err != nil {
		return nil, ErrUnavailable
	}
	t.netCounted = t.net != "" && res[2].Error() == nil
	for _, r := range res[1:] {
		if r.Error() != nil {
			t.Void(ctx)
			return nil, ErrUnavailable
		}
	}
	if t.netCounted {
		if n, _ := res[2].AsInt64(); n > c.perNetwork {
			// Tries sent together: the ones past the ceiling are refused
			// before they cost a hash.
			t.Void(ctx)
			return nil, c.networkWait(ctx, t.net)
		}
	}
	if t.n > t.ladder.top {
		// Only tries sent together get here (the top's wait is set at the
		// top): given back, so the count never runs past it.
		t.Void(ctx)
		return nil, errTogether
	}
	return t, nil
}

// networkWait is the refusal of a network at its ceiling: until its window
// ends.
func (c *Counter) networkWait(ctx context.Context, net string) error {
	ms, err := c.kv.Do(ctx, c.kv.B().Pttl().Key(net).Build()).AsInt64()
	if err != nil {
		return ErrUnavailable
	}
	return TooMany(max(time.Duration(ms)*time.Millisecond, time.Second))
}

// countNetwork counts one try on a network. The window starts at its first
// (NX: later ones do not push its end out).
func (c *Counter) countNetwork(net string) []valkey.Completed {
	return []valkey.Completed{c.kv.B().Incr().Key(net).Build(),
		c.kv.B().Pexpire().Key(net).Milliseconds(c.window.Milliseconds()).Nx().Build()}
}

// giveBackScript takes one try off a count, which may have ended or been
// cleared by a right answer meanwhile: never below none.
var giveBackScript = valkey.NewLuaScript(`
local n = tonumber(redis.call('GET', KEYS[1]) or '0')
if n > 1 then redis.call('DECR', KEYS[1]) elseif n == 1 then redis.call('DEL', KEYS[1]) end
return 0`)

// giveBackNetwork takes back what Begin counted on the network, also when
// the request has ended: a person who closed the page is no guesser.
func (t *Try) giveBackNetwork(ctx context.Context) {
	if t.netCounted {
		t.netCounted = false
		giveBackScript.Exec(context.WithoutCancel(ctx), t.c.kv, []string{t.net}, nil)
	}
}

// Wrong records a wrong answer and says it: as the caller's own refusal
// (said) while it earns no wait, else the wait itself, so the person
// learns of it now rather than at the next try.
func (t *Try) Wrong(ctx context.Context, said error) error {
	if t.net != "" && !t.netCounted {
		for _, r := range t.c.kv.DoMulti(ctx, t.c.countNetwork(t.net)...) {
			if r.Error() != nil {
				return ErrUnavailable
			}
		}
	}
	if t.wide != "" {
		// A day from the link's first wrong try (NX), as the network's
		// window.
		t.c.kv.DoMulti(ctx, t.c.kv.B().Incr().Key(t.wide).Build(),
			t.c.kv.B().Pexpire().Key(t.wide).Milliseconds(Closed.Milliseconds()).Nx().Build())
	}
	if t.count == "" {
		return said
	}
	d := t.ladder.wait(t.n)
	if d <= 0 {
		return said
	}
	until := t.c.now().Add(d).UnixMilli()
	if err := t.c.kv.Do(ctx, t.c.kv.B().Set().Key(t.waitKey).Value(strconv.FormatInt(until, 10)).Px(d).Build()).Error(); err != nil {
		// The count still holds the top; only the shorter wait is lost.
		return said
	}
	return TooMany(d)
}

// Also marks a try as a second count of an attempt another Try already
// counts against the network (one secret judged on two counts: the
// secret's and the account's): its wrong answer adds to its own count
// only, so the network's ceiling counts the attempt once.
func (t *Try) Also(ctx context.Context) {
	t.giveBackNetwork(ctx)
	t.net = ""
}

// Right clears this count and its wait. Only this one: the owner signing
// in on a known device never lifts a stranger's wait, and the reverse.
func (t *Try) Right(ctx context.Context) {
	t.giveBackNetwork(ctx)
	if t.count != "" {
		t.c.kv.DoMulti(ctx, t.c.kv.B().Del().Key(t.count, t.waitKey).Build())
	}
}

// Void gives the try back: the secret was never judged.
func (t *Try) Void(ctx context.Context) {
	t.giveBackNetwork(ctx)
	if t.count != "" {
		giveBackScript.Exec(context.WithoutCancel(ctx), t.c.kv, []string{t.count}, nil)
	}
}

// Forget clears a subject's stranger counts of the given kinds: a new
// password, set by its owner or an admin, opens the account again at once.
// Known devices' counts stay; they hold back no one but that device.
func (c *Counter) Forget(ctx context.Context, subject string, kinds ...string) error {
	keys := make([]string, 0, 2*len(kinds))
	for _, k := range kinds {
		keys = append(keys, kv.Prefix+"tries:"+k+":"+subject, kv.Prefix+"tries-wait:"+k+":"+subject)
	}
	return c.kv.Do(ctx, c.kv.B().Del().Key(keys...).Build()).Error()
}

// ForgetAll clears every count and wait of a subject (Account(id)), of
// every kind, the stranger's and each known device's: an admin lifting a
// person's sign-in waits (Administration, People, "Clear sign-in waits")
// without the database. It answers how many counts it cleared. A
// network's count is not the person's and stays; so do the counts of
// wrong app passwords, which are kept per secret (a right one is never
// held back by them).
//
// A known device's id is not known here, so the keys are found by SCAN
// (one pass, MATCH on the subject; an admin's rare action) and filtered
// to this exact subject, never one that merely starts with it (u58 is
// not u587).
func (c *Counter) ForgetAll(ctx context.Context, subject string) (int, error) {
	if subject == "" {
		return 0, nil
	}
	var keys []string
	cleared := 0
	cursor := uint64(0)
	for {
		e, err := c.kv.Do(ctx, c.kv.B().Scan().Cursor(cursor).Match(kv.Prefix+"tries*:"+subject+"*").Count(1000).Build()).AsScanEntry()
		if err != nil {
			return cleared, err
		}
		for _, k := range e.Elements {
			if ofSubject(k, subject) {
				keys = append(keys, k)
				if strings.HasPrefix(k, kv.Prefix+"tries:") {
					cleared++
				}
			}
		}
		if cursor = e.Cursor; cursor == 0 {
			break
		}
	}
	if len(keys) == 0 {
		return 0, nil
	}
	return cleared, c.kv.Do(ctx, c.kv.B().Del().Key(keys...).Build()).Error()
}

// ofSubject says whether a key is a count or wait of exactly this
// subject: tries:<kind>:<subject> or tries:<kind>:<subject>:<device>
// (and the same under tries-wait:).
func ofSubject(key, subject string) bool {
	var rest string
	switch {
	case strings.HasPrefix(key, kv.Prefix+"tries:"):
		rest = strings.TrimPrefix(key, kv.Prefix+"tries:")
	case strings.HasPrefix(key, kv.Prefix+"tries-wait:"):
		rest = strings.TrimPrefix(key, kv.Prefix+"tries-wait:")
	default:
		return false
	}
	_, after, ok := strings.Cut(rest, ":") // the kind
	if !ok {
		return false
	}
	return after == subject || strings.HasPrefix(after, subject+":")
}
