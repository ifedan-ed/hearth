package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/kv"
)

// The device grant (docs/sync-api.md 3.1 to 3.3): how a sync client gets a
// token of its own without ever seeing the person's password, second
// factor or passkey. The client makes a verifier (32 random bytes) and
// sends only its SHA-256 (the challenge); the person signs in in their
// own browser as always, sees the device's name and where the request
// came from, and allows it; the client, polling with the verifier,
// collects the token once. Someone who sees the first request or the
// browser's address cannot collect it: the verifier never travels until
// the poll.
//
// A grant is one of two kinds, fixed when it starts (R33, Maintainer
// 2026-11-27). A browser grant is approved by pressing Allow: the
// ordinary way, for a device that opened the browser itself. It lives two
// minutes, because a link alone approves it: someone who sends a person
// their own grant's link has that long to get it allowed. A code grant is
// for a device with no browser: it shows a short code, the person types
// it on another machine, and it lives ten minutes. Connect must come in
// the form of the grant's kind (decideForm), so neither can be answered
// as the other.
//
// A grant is short-lived state, so it lives in Valkey: one key per grant
// with its whole state as JSON, changed only by compare-and-set (casGrant),
// so a connect racing a cancel, or two polls racing for the token, have
// exactly one winner.

// The two ways a grant is approved (3.1).
const (
	ApprovalBrowser = "browser"
	ApprovalCode    = "code"
)

// grantKind is what differs between the two kinds of grant: how long one
// lives and how often its token may be asked for.
type grantKind struct {
	ttl      time.Duration
	interval time.Duration
}

// grantKinds: a browser grant is short (the person is at the machine, and
// the link alone approves it) and polled often (the device should hear of
// Allow at once); a code grant leaves time to reach another machine and
// type.
var grantKinds = map[string]grantKind{
	ApprovalBrowser: {ttl: 2 * time.Minute, interval: 2 * time.Second},
	ApprovalCode:    {ttl: 10 * time.Minute, interval: 5 * time.Second},
}

// pollSlack is how much sooner than its interval a poll is accepted:
// clocks and networks jitter.
const pollSlack = time.Second

// Grant limits (3.1).
const (
	grantsPerIP = 5
	// grantKept: a grant's key outlives its expiry by this, so a late poll
	// is told "expired" (410) rather than "no such grant" (404).
	grantKept = 10 * time.Minute
	// grantStartsPerNetwork and grantStartsOverall are how many grants may
	// begin in a minute (startGate): at about a kilobyte and a half each,
	// kept twenty minutes at the longest, some 30 MB of Valkey at the very
	// most.
	grantStartsPerNetwork = 60
	grantStartsOverall    = 1000
)

// Grant states.
const (
	grantPending  = "pending"
	grantApproved = "approved"
	grantDenied   = "denied"
)

// Platforms a device may name (3.1).
var syncPlatforms = map[string]bool{"linux": true, "macos": true, "windows": true, "ios": true, "android": true}

// Refusals of the grant (14.4).
var (
	ErrGrantNotFound = fault.New(404, "not_found", "No such grant")
	ErrGrantDenied   = fault.New(403, "grant_denied", "The connection was cancelled")
	ErrGrantExpired  = fault.New(410, "grant_expired", "Nobody connected the device in time")
	errVerifier      = fault.New(403, "forbidden", "Not allowed")
	errGrantDecided  = fault.Conflict("grant_decided", "This device was already connected or cancelled")
	// ErrGrantCode: the code typed is not the device's (3.6); details say
	// how many tries are left before the grant is denied.
	ErrGrantCode = fault.New(403, "grant_code", "That is not the code the device shows")
	// Connect in the form of the other kind of grant (3.6): nothing is
	// connected or counted.
	errGrantNeedsCode = fault.Invalid("invalid", "This device is connected with the code it shows")
	errGrantTakesNone = fault.Invalid("invalid", "This device is connected without a code")
)

// grantCodeTries is how many wrong codes deny a grant (3.6).
const grantCodeTries = 5

// GrantRequest is what a device sends to start (3.1).
type GrantRequest struct {
	Name      string
	Platform  string
	Client    string
	Challenge string
	// Approval: ApprovalBrowser or ApprovalCode; empty is ApprovalCode,
	// what a client built before the field asks for by leaving it out.
	Approval string
}

// Grant is the answer to a start: what the client opens and, for a code
// grant, shows.
type Grant struct {
	ID string
	// Code is empty for a browser grant.
	Code      string
	ExpiresIn int
	Interval  int
}

// GrantView is a grant as the person's browser shows it (3.2, 3.6): never
// its code, which the person reads from the device and types.
type GrantView struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Client   string `json:"client"`
	// Approval: browser (Allow is enough) or code (the page asks for it).
	Approval string `json:"approval" enum:"browser,code"`
	// State: pending, approved or denied; expired once its time is past.
	State string `json:"state" enum:"pending,approved,denied,expired"`
	// Address and Started: where the device's request came from and when
	// (microseconds), so the person can tell their own request from one
	// somebody sent them.
	Address string `json:"address"`
	Started int64  `json:"started"`
	// SameAddress: the request came from the address this browser has.
	SameAddress bool `json:"sameAddress"`
}

// grantState is a grant as stored.
type grantState struct {
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Client    string `json:"client"`
	Challenge string `json:"challenge"`
	// Approval is the grant's kind, never changed after the start.
	Approval string `json:"approval"`
	// Code is what a code grant's device shows; empty for a browser grant.
	Code     string `json:"code,omitempty"`
	Started  int64  `json:"started"` // unix milliseconds
	Expires  int64  `json:"expires"` // unix milliseconds
	State    string `json:"state"`
	UserID   int64  `json:"uid,omitempty"`
	DeviceID int64  `json:"device,omitempty"`
	// LastPoll is when the token was last asked for (unix milliseconds):
	// polls faster than the interval are refused.
	LastPoll int64 `json:"lastPoll,omitempty"`
	// IP is the address that started it: its network's open grants are
	// counted.
	IP string `json:"ip"`
	// Wrong counts the wrong codes typed; the fifth denies the grant.
	Wrong int `json:"wrong,omitempty"`
}

// kind is the grant's limits.
func (g grantState) kind() grantKind { return grantKinds[g.Approval] }

// sameNetwork says whether two addresses are one place as a person means
// it: equal, or two IPv6 addresses in one /64 (a machine has several
// IPv6 addresses at once and programs pick differently among them). An
// IPv4 address written inside IPv6 is its IPv4 self.
func sameNetwork(a, b netip.Addr) bool {
	a, b = a.Unmap(), b.Unmap()
	if !a.IsValid() || !b.IsValid() || a.Is4() != b.Is4() {
		return false
	}
	if a.Is4() {
		return a == b
	}
	pa, _ := a.Prefix(64)
	pb, _ := b.Prefix(64)
	return pa == pb
}

func grantKey(id string) string { return kv.Prefix + "sgrant:" + id }

// openGrantsKey is the set of open grants of the network ip is in (an IPv4
// address, an IPv6 /64, as tries.Network counts everywhere).
func openGrantsKey(ip netip.Addr) string { return kv.Prefix + "sgrant-ip:" + tries.Network(ip) }

// openGrantScript admits a grant when its network has fewer than ARGV[2]
// open ones: a sorted set of grant ids scored by when they expire, from
// which expired ones are dropped first (ARGV[1] is now). It answers 0
// when the grant is admitted, and otherwise when the first of the open
// ones expires (unix milliseconds), which is when asking again can help.
// The set lives as long as its longest-lived member: the two kinds of
// grant live two and ten minutes, and a browser grant added after a code
// grant must not take the set, and the code grant's count, away early.
var openGrantScript = valkey.NewLuaScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then
  return tonumber(redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')[2])
end
redis.call('ZADD', KEYS[1], ARGV[4], ARGV[3])
redis.call('PEXPIREAT', KEYS[1], redis.call('ZRANGE', KEYS[1], -1, -1, 'WITHSCORES')[2])
return 0`)

// closeGrant ends a grant's count against its network (collected, or
// its cancellation told).
func (s *Service) closeGrant(ctx context.Context, id string, g grantState) {
	ip, _ := netip.ParseAddr(g.IP)
	_ = s.kv.Do(context.WithoutCancel(ctx), s.kv.B().Zrem().Key(openGrantsKey(ip)).Member(id).Build()).Error()
}

// validGrantID: "g_" and 22 base64url characters, as newGrantID makes.
func validGrantID(id string) bool {
	if len(id) != 24 || !strings.HasPrefix(id, "g_") {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(id[2:])
	return err == nil
}

func newGrantID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "g_" + base64.RawURLEncoding.EncodeToString(b)
}

// grantCode is the short code the device shows and the person types on
// the page ("KXTR-4492"): four letters without the ones read for digits
// (I, O), four digits. It makes the link alone useless: someone who sends
// a person a grant's link must also get them to type its code (3.2). The
// verifier is what secures the token itself.
func grantCode() string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 0, 9)
	for i := 0; i < 4; i++ {
		out = append(out, letters[int(b[i])%len(letters)])
	}
	out = append(out, '-')
	for i := 4; i < 8; i++ {
		out = append(out, byte('0'+int(b[i])%10))
	}
	return string(out)
}

// sameCode compares a typed code with the grant's, after spaces and dashes
// are removed and letters made upper case (3.6), in constant time.
func sameCode(typed, code string) bool {
	norm := func(c string) []byte {
		return []byte(strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(c)))
	}
	return subtle.ConstantTimeCompare(norm(typed), norm(code)) == 1
}

// cleanDeviceName applies 3.1's rule: 1 to 64 characters after trimming,
// no control characters and none that are invisible or change how the
// text around them is laid out (Unicode's format characters, the
// right-to-left override among them, and the line and paragraph
// separators). The name is whatever the device's sender chose and is the
// largest text on the page where the person presses Allow: it must read
// as it was sent.
func cleanDeviceName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := 0
	for _, r := range name {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return "", fault.Invalid("invalid", "The device's name has a control or invisible character")
		}
		n++
	}
	if n == 0 || n > 64 {
		return "", fault.Invalid("invalid", "The device's name must be 1 to 64 characters")
	}
	return name, nil
}

// checkDeviceFacts validates what a device says about itself.
func checkDeviceFacts(name, platform, client string) (string, error) {
	name, err := cleanDeviceName(name)
	if err != nil {
		return "", err
	}
	if !syncPlatforms[platform] {
		return "", fault.Invalid("invalid", "Unknown platform")
	}
	if l := len([]rune(client)); l == 0 || l > 100 || strings.IndexFunc(client, unicode.IsControl) >= 0 {
		return "", fault.Invalid("invalid", "The client's name must be 1 to 100 characters")
	}
	return name, nil
}

// StartGrant begins connecting a device (POST /sync/device/grants).
func (s *Service) StartGrant(ctx context.Context, c Client, r GrantRequest) (Grant, error) {
	name, err := checkDeviceFacts(r.Name, r.Platform, r.Client)
	if err != nil {
		return Grant{}, err
	}
	if raw, err := base64.RawURLEncoding.DecodeString(r.Challenge); err != nil || len(raw) != sha256.Size {
		return Grant{}, fault.Invalid("invalid", "The challenge must be a base64url SHA-256")
	}
	approval := r.Approval
	if approval == "" {
		approval = ApprovalCode
	}
	kind, ok := grantKinds[approval]
	if !ok {
		return Grant{}, fault.Invalid("invalid", "Unknown approval")
	}
	// Anyone may ask, and each grant is kept for minutes.
	if err := s.grantStarts.begin(ctx, c); err != nil {
		return Grant{}, err
	}
	id := newGrantID()
	started := now()
	expires := started.Add(kind.ttl)
	// At most five open grants per network, of both kinds together: each
	// open grant is a member of the network's set until it is collected,
	// cancelled and told, or expired.
	full, err := openGrantScript.Exec(ctx, s.kv, []string{openGrantsKey(c.IP)},
		[]string{strconv.FormatInt(started.UnixMilli(), 10), strconv.Itoa(grantsPerIP), id, strconv.FormatInt(expires.UnixMilli(), 10)}).AsInt64()
	if err != nil {
		return Grant{}, err
	}
	if full != 0 {
		// Retry-After: when the first open grant runs out; sooner only if
		// one is collected or cancelled meanwhile.
		wait := max(time.UnixMilli(full).Sub(started), time.Second)
		return Grant{}, fault.TooMany(wait).With(map[string]any{"scope": "address"})
	}
	g := grantState{Name: name, Platform: r.Platform, Client: r.Client, Challenge: r.Challenge, Approval: approval,
		Started: started.UnixMilli(), Expires: expires.UnixMilli(), State: grantPending, IP: c.ip()}
	if approval == ApprovalCode {
		g.Code = grantCode()
	}
	raw, _ := json.Marshal(g)
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(grantKey(id)).Value(string(raw)).Nx().Px(kind.ttl+grantKept).Build()).Error(); err != nil {
		return Grant{}, err
	}
	return Grant{ID: id, Code: g.Code, ExpiresIn: int(kind.ttl.Seconds()), Interval: int(kind.interval.Seconds())}, nil
}

// loadGrant reads a grant and its stored text (for casGrant).
func (s *Service) loadGrant(ctx context.Context, id string) (grantState, string, error) {
	if !validGrantID(id) {
		return grantState{}, "", ErrGrantNotFound
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(grantKey(id)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return grantState{}, "", ErrGrantNotFound
	}
	if err != nil {
		return grantState{}, "", err
	}
	var g grantState
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return grantState{}, "", err
	}
	if _, ok := grantKinds[g.Approval]; !ok {
		// Stored before grants had kinds (they live minutes; one can be
		// open across a deploy): those were all code grants, and must
		// stay so, or one could be allowed without its code. Its text is
		// left as read, so casGrant still matches it.
		g.Approval = ApprovalCode
		g.Started = g.Expires - grantKinds[ApprovalCode].ttl.Milliseconds()
	}
	return g, raw, nil
}

// casScript replaces a key's value only while it is still the one read
// (keeping its expiry), or deletes it when the new value is empty: the
// one way a grant changes.
var casScript = valkey.NewLuaScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[2] == '' then redis.call('DEL', KEYS[1]) else redis.call('SET', KEYS[1], ARGV[2], 'KEEPTTL') end
return 1`)

// errGrantRaced: another request changed the grant between our read and
// our write; the caller reads again.
var errGrantRaced = errors.New("grant changed meanwhile")

// casGrant writes next (nil: delete) over the grant read as old.
func (s *Service) casGrant(ctx context.Context, id, old string, next *grantState) error {
	val := ""
	if next != nil {
		raw, _ := json.Marshal(next)
		val = string(raw)
	}
	ok, err := casScript.Exec(ctx, s.kv, []string{grantKey(id)}, []string{old, val}).AsInt64()
	if err != nil {
		return err
	}
	if ok != 1 {
		return errGrantRaced
	}
	return nil
}

// GrantInfo is what the "Connect a device" page shows of a grant, to the
// browser c.
func (s *Service) GrantInfo(ctx context.Context, c Client, id string) (GrantView, error) {
	g, _, err := s.loadGrant(ctx, id)
	if err != nil {
		return GrantView{}, err
	}
	st := g.State
	if st == grantPending && now().UnixMilli() > g.Expires {
		st = "expired"
	}
	from, _ := netip.ParseAddr(g.IP)
	return GrantView{Name: g.Name, Platform: g.Platform, Client: g.Client, Approval: g.Approval, State: st,
		Address: g.IP, Started: g.Started * 1000, SameAddress: sameNetwork(from, c.IP)}, nil
}

// decideForm holds a connect to the form of the grant's kind (3.6): a
// browser grant takes no code, a code grant needs one. It is what keeps
// the two kinds apart: a page or a request cannot allow a code grant
// without its code, and a code sent to a browser grant is a mistake to
// say, not to ignore.
func decideForm(g grantState, code *string) error {
	switch {
	case g.Approval == ApprovalBrowser && code != nil:
		return errGrantTakesNone
	case g.Approval == ApprovalCode && code == nil:
		return errGrantNeedsCode
	}
	return nil
}

// DecideGrant is the person's answer on the "Connect a device" page:
// connect (Allow for a browser grant, with code nil; the code the device
// shows for a code grant) makes the device, a row of their device list,
// and marks the grant approved; cancel marks it denied. Only a pending,
// unexpired grant can be decided, once: the compare-and-set lets exactly
// one request through, so allowing twice makes one device. A wrong code
// connects nothing and is counted; the fifth denies the grant (3.6).
func (s *Service) DecideGrant(ctx context.Context, id string, userID int64, connect bool, code *string) (*SyncDevice, error) {
	row, err := s.user(ctx, userID)
	if err != nil {
		return nil, err
	}
	for {
		g, raw, err := s.loadGrant(ctx, id)
		if err != nil {
			return nil, err
		}
		if g.State != grantPending {
			return nil, errGrantDecided
		}
		if now().UnixMilli() > g.Expires {
			return nil, ErrGrantExpired
		}
		next := g
		if !connect {
			next.State = grantDenied
			if err := s.casGrant(ctx, id, raw, &next); errors.Is(err, errGrantRaced) {
				continue
			} else if err != nil {
				return nil, err
			}
			return nil, nil
		}
		if err := decideForm(g, code); err != nil {
			return nil, err
		}
		if g.Approval == ApprovalCode && !sameCode(*code, g.Code) {
			next.Wrong++
			if next.Wrong >= grantCodeTries {
				next.State = grantDenied
			}
			if err := s.casGrant(ctx, id, raw, &next); errors.Is(err, errGrantRaced) {
				continue
			} else if err != nil {
				return nil, err
			}
			return nil, ErrGrantCode.With(map[string]int{"left": grantCodeTries - next.Wrong})
		}
		d, err := s.createDevice(ctx, store.CreateSyncDeviceParams{UserID: userID, Name: g.Name, Platform: g.Platform, Client: g.Client, Auth: DeviceToken})
		if err != nil {
			return nil, err
		}
		next.State, next.UserID, next.DeviceID = grantApproved, userID, d.ID
		if err := s.casGrant(ctx, id, raw, &next); err != nil {
			// Decided by someone else meanwhile: this device row must not
			// stay behind.
			_, _ = store.New(s.pool).DeleteSyncDevice(context.WithoutCancel(ctx), store.DeleteSyncDeviceParams{ID: d.ID, UserID: userID})
			if errors.Is(err, errGrantRaced) {
				continue
			}
			return nil, err
		}
		if err := s.record(ctx, actorOf(row), audit.SyncDeviceAdded, target(row),
			map[string]any{"name": g.Name, "platform": g.Platform, "approval": g.Approval, "from": g.IP}); err != nil {
			s.log.ErrorContext(ctx, "audit of a new device failed", "err", err)
		}
		s.NotifySecurity(ctx, userID, "New device connected: "+g.Name)
		return &d, nil
	}
}

// Collected is the answer that hands a device its token (3.3).
type Collected struct {
	Token  string
	Device SyncDevice
	User   store.User
}

// CollectToken is the device's poll (POST /sync/device/token). The
// verifier is checked first, so without it nothing about the grant is
// learnt. While nobody decided: ErrGrantPending (202). Approved: the
// token, exactly once; the grant is spent.
func (s *Service) CollectToken(ctx context.Context, id, verifier string) (Collected, error) {
	for {
		g, raw, err := s.loadGrant(ctx, id)
		if err != nil {
			return Collected{}, err
		}
		sum := sha256.Sum256([]byte(verifier))
		if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.Challenge)) != 1 {
			return Collected{}, errVerifier
		}
		nowMs := now().UnixMilli()
		interval := g.kind().interval
		if g.LastPoll > 0 && nowMs-g.LastPoll < (interval-pollSlack).Milliseconds() {
			f := fault.TooMany(interval)
			f.Details = map[string]any{"scope": "device"}
			return Collected{}, f
		}
		switch g.State {
		case grantDenied:
			if err := s.casGrant(ctx, id, raw, nil); errors.Is(err, errGrantRaced) {
				continue
			}
			s.closeGrant(ctx, id, g)
			return Collected{}, ErrGrantDenied
		case grantPending:
			if nowMs > g.Expires {
				return Collected{}, ErrGrantExpired
			}
			next := g
			next.LastPoll = nowMs
			if err := s.casGrant(ctx, id, raw, &next); errors.Is(err, errGrantRaced) {
				continue
			} else if err != nil {
				return Collected{}, err
			}
			return Collected{}, ErrGrantPending
		}
		// Approved: whoever deletes the grant first holds the token.
		if err := s.casGrant(ctx, id, raw, nil); errors.Is(err, errGrantRaced) {
			continue
		} else if err != nil {
			return Collected{}, err
		}
		s.closeGrant(ctx, id, g)
		token := newSyncToken()
		if err := store.New(s.pool).AddSyncToken(ctx, store.AddSyncTokenParams{TokenHash: syncTokenHash(token), DeviceID: g.DeviceID, State: tokenCurrent}); err != nil {
			return Collected{}, err
		}
		d, err := s.syncDevice(ctx, g.DeviceID)
		if err != nil {
			return Collected{}, err
		}
		u, err := s.user(ctx, g.UserID)
		if err != nil {
			return Collected{}, err
		}
		return Collected{Token: token, Device: d, User: u}, nil
	}
}

// ErrGrantPending: nobody decided yet (202 {"state": "pending"}).
var ErrGrantPending = errors.New("grant pending")
