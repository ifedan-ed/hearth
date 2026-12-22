package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/audit"
	"hearth/internal/auth/session"
	"hearth/internal/auth/tries"
	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/nativeapp"
)

// A native app signed in on this server's own web page (docs/decisions.md,
// "The apps signed in through the browser"). An iPhone app may use passkeys
// only for the domains fixed in it when it was built, so on anybody's own
// server the passkey is asked for by the server's page, in the system's
// browser sheet; with it come every other way that page signs in (the
// organisation's provider, a second factor, a mailed code).
//
// It is OAuth's authorization code flow for native apps (RFC 8252) with
// PKCE (RFC 7636), begun by a pushed request (RFC 9126):
//
//  1. The app posts its challenge (S256) and a random state, and gets the
//     page's address, which holds only the request's id.
//  2. The person signs in there as always, sees which app on which device
//     asks and for which server, and presses Allow.
//  3. The browser goes to the app's own address with a code, the state and
//     this server's origin (iss, RFC 9207). Which address that is, is
//     nativeapp.SigninReturn's: the request names an app and a platform,
//     never an address, so there is none to get wrong or to point
//     elsewhere.
//  4. The app checks state and iss, and posts the code with its verifier
//     for a session of its own.
//
// The request lives AppSigninTTL and is decided once; the code lives
// AppSigninCodeTTL and works once. Both are 256 random bits kept only as
// their SHA-256. A code is worth nothing without the verifier, which never
// leaves the app before step 4; and a request somebody else started and
// sent as a link gives them nothing, since the code goes to the app on the
// device that pressed Allow, which knows neither the state nor the
// verifier.

const (
	// AppSigninTTL is how long a request waits for the person: the page
	// may ask for a password, a second factor and a mailed code.
	AppSigninTTL = 10 * time.Minute
	// AppSigninCodeTTL is how long the code waits to be exchanged.
	AppSigninCodeTTL = 60 * time.Second
	// appSigninsPerNet is how many requests one network may have open
	// (tries.Network: an IPv4 address, an IPv6 /64). It bounds what a flood
	// can store, and refuses nobody: past it the oldest goes, so requests
	// people walked away from never hold back the others of an office, a
	// school or a phone company that shares one address.
	appSigninsPerNet = 200
	// appSigninBytes is the randomness of the id and of the code, and the
	// length the app's challenge and state decode to: 256 bits.
	appSigninBytes = 32
)

var (
	// errAppSignin is every refused exchange; the caller learns nothing
	// more.
	errAppSignin = fault.New(401, "app_signin_refused", "Sign in again")
	// errAppSigninGone: the page's request is unknown, decided or expired.
	errAppSigninGone = fault.New(404, "not_found", "This sign-in has ended")
	// errOtherSystem: the browser is not on the system the app says it is
	// on (nativeapp.ReturnFits).
	errOtherSystem = fault.New(409, "other_system", "This sign-in was started on another kind of device. Start again in the app on this one.")
	// errSignInAgain: this browser's own sign-in is weaker than the account
	// asks for now (secondStepDue).
	errSignInAgain = fault.New(403, "sign_in_again", "This browser signed in without your second step. Sign in again.")
	// errSetupFirst: a two-factor policy's grace period is over and no way
	// is set up; this browser, still signed in, can set one up.
	errSetupFirst = fault.New(403, "two_factor_setup_required", "Your organisation requires a second step. Set one up in Settings, then start again in the app.")
	// errNotFromApp: only a browser signed in by itself allows an app in.
	errNotFromApp = fault.New(403, "browser_only", "Sign in in the browser")
)

// AppSigninRequest is what an app sends to begin.
type AppSigninRequest struct {
	// Client and Platform name the app (nativeapp.SigninReturn).
	Client   string
	Platform string
	// Device is the device's name, shown on the page and kept with the
	// session.
	Device string
	// Challenge is the base64url SHA-256 of the app's verifier; State its
	// own random value, given back with the code.
	Challenge string
	State     string
}

// AppSigninView is a request as the page shows it.
type AppSigninView struct {
	App      string `json:"app" doc:"The app's name"`
	Device   string `json:"device" doc:"The device's name, as the app gave it"`
	Platform string `json:"platform" enum:"ios,ipados,macos,android"`
	Server   string `json:"server" doc:"This server's host, as the app's Server field shows it"`
	Address  string `json:"address" doc:"Where the app asked from"`
	Started  int64  `json:"started" doc:"When it asked (microseconds since 1970)"`
	// SameAddress: the app asked from the address this browser has.
	SameAddress bool `json:"sameAddress"`
}

// appSignin is a request as Valkey keeps it.
type appSignin struct {
	Client    string `json:"client"`
	Platform  string `json:"platform"`
	Device    string `json:"device"`
	Challenge string `json:"challenge"`
	State     string `json:"state"`
	IP        string `json:"ip"`
	Started   int64  `json:"started"` // unix milliseconds
}

// appSigninCode is a code as Valkey keeps it: the request it answers and
// the browser session that allowed it.
type appSigninCode struct {
	appSignin
	Session string `json:"sid"`
	UserID  int64  `json:"uid"`
	// Allowed is when Allow was pressed (unix milliseconds): sessions ended
	// everywhere since take the code with them (cutAppSignins).
	Allowed int64 `json:"allowed"`
}

// network is the block a request counts under.
func (r appSignin) network() string {
	ip, _ := netip.ParseAddr(r.IP)
	return tries.Network(ip)
}

// madeFor says whether a browser session began after the app asked: the
// person signed in there only to let the app in.
func (r appSignin) madeFor(sess *session.Session) bool {
	return sess.CreatedAt.UnixMilli() >= r.Started
}

func hashOf(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func appSigninKey(id string) string       { return kv.Prefix + "asignin:" + hashOf(id) }
func appSigninCodeKey(code string) string { return kv.Prefix + "asignin-code:" + hashOf(code) }
func appSigninNetKey(net string) string   { return kv.Prefix + "asignin-net:" + net }
func appSigninCutKey(uid int64) string {
	return kv.Prefix + "asignin-cut:" + strconv.FormatInt(uid, 10)
}

// openAppSignin notes a request under its network: KEYS[1] the network's
// sorted set of requests by when they end, ARGV now, the request, its end,
// how many may be open, the requests' key prefix, and a request's life. The
// oldest past the count are deleted with their keys.
var openAppSignin = valkey.NewLuaScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[2])
local over = redis.call('ZCARD', KEYS[1]) - tonumber(ARGV[4])
if over > 0 then
  local old = redis.call('ZPOPMIN', KEYS[1], over)
  for i = 1, #old, 2 do redis.call('DEL', ARGV[5] .. old[i]) end
end
redis.call('PEXPIRE', KEYS[1], ARGV[6])
return 0`)

// newAppSecret is 256 random bits as text: a request's id or a code.
func newAppSecret() string {
	b := make([]byte, appSigninBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// isAppSecret says whether text can be 256 bits in base64url, written the
// one way they are (Strict: no other spelling of the same bits).
func isAppSecret(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == appSigninBytes
}

// shownDevice is a device's name safe to show beside Allow: characters
// that are invisible or change how the text around them reads are left
// out, and it is at most 64 characters. A phone's name may hold anything,
// so it is cleaned, never refused; an empty one is the system's.
func shownDevice(name, platform string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 64 {
		name = strings.TrimSpace(string(r[:64]))
	}
	if name == "" {
		return nativeapp.SystemName(platform)
	}
	return name
}

// StartAppSignin keeps an app's request and answers its id, for the page's
// address.
func (s *Service) StartAppSignin(ctx context.Context, c Client, r AppSigninRequest) (string, error) {
	if !c.App {
		return "", ErrAppOnly
	}
	if _, ok := nativeapp.SigninReturn(r.Client, r.Platform); !ok {
		return "", fault.Invalid("invalid", "Unknown app")
	}
	if !isAppSecret(r.Challenge) || !isAppSecret(r.State) {
		return "", fault.Invalid("invalid", "The challenge and the state must be 32 bytes in base64url")
	}
	id, started := newAppSecret(), now()
	req := appSignin{Client: r.Client, Platform: r.Platform, Device: shownDevice(r.Device, r.Platform),
		Challenge: r.Challenge, State: r.State, IP: c.ip(), Started: started.UnixMilli()}
	raw, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	if err := openAppSignin.Exec(ctx, s.kv, []string{appSigninNetKey(req.network())},
		[]string{strconv.FormatInt(started.UnixMilli(), 10), hashOf(id), strconv.FormatInt(started.Add(AppSigninTTL).UnixMilli(), 10),
			strconv.Itoa(appSigninsPerNet), kv.Prefix + "asignin:", strconv.FormatInt(AppSigninTTL.Milliseconds(), 10)}).Error(); err != nil {
		return "", err
	}
	return id, s.kv.Do(ctx, s.kv.B().Set().Key(appSigninKey(id)).Value(string(raw)).Nx().Px(AppSigninTTL).Build()).Error()
}

// appSigninOf reads a waiting request, leaving it.
func (s *Service) appSigninOf(ctx context.Context, id string) (appSignin, error) {
	var r appSignin
	if !isAppSecret(id) {
		return r, errAppSigninGone
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(appSigninKey(id)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return r, errAppSigninGone
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(raw, &r)
}

// AppSignin is a waiting request, for the page.
func (s *Service) AppSignin(ctx context.Context, c Client, id string) (AppSigninView, error) {
	r, err := s.appSigninOf(ctx, id)
	if err != nil {
		return AppSigninView{}, err
	}
	from, _ := netip.ParseAddr(r.IP)
	return AppSigninView{App: nativeapp.AppName(r.Client), Device: r.Device, Platform: r.Platform, Server: s.host(),
		Address: r.IP, Started: r.Started * 1000, SameAddress: sameNetwork(from, c.IP)}, nil
}

// host is this server's host, with its port when it has one of its own.
func (s *Service) host() string {
	_, host, _ := strings.Cut(s.origin, "://")
	return host
}

// DecideAppSignin is the person's answer on the page: the address the
// browser goes to next, the app's own, with a code (allow) or the refusal.
// uaPlatform is the browser's Sec-CH-UA-Platform.
//
// What Allow is refused for, it is refused before the request is taken, so
// the person can put it right and press it again: a browser on another
// system than the app, and what a new sign-in of theirs would be refused
// for now (mayAllow). Then the request is taken (GETDEL), so of two answers
// one counts.
//
// Cancel ends a browser session made only for this at once, with nothing
// told to its tab, which is on its way back to the app.
func (s *Service) DecideAppSignin(ctx context.Context, c Client, uaPlatform string, sess *session.Session, id string, allow bool) (string, error) {
	// An app's session, or a web view's or another app's opened from one,
	// never signs a further app in: only a person's own browser does.
	if sess == nil || sess.App || sess.Parent != "" || sess.State != session.Full {
		return "", errNotFromApp
	}
	r, err := s.appSigninOf(ctx, id)
	if err != nil {
		return "", err
	}
	back, ok := nativeapp.SigninReturn(r.Client, r.Platform)
	if !ok {
		return "", errAppSigninGone
	}
	if !nativeapp.ReturnFits(r.Platform, c.UserAgent, uaPlatform) {
		return "", errOtherSystem
	}
	row, err := s.user(ctx, sess.UserID)
	if err != nil {
		return "", err
	}
	if allow {
		if err := s.mayAllow(ctx, row, sess); err != nil {
			return "", err
		}
	}
	n, err := s.kv.Do(ctx, s.kv.B().Del().Key(appSigninKey(id)).Build()).AsInt64()
	if err != nil {
		return "", err
	}
	if n != 1 {
		return "", errAppSigninGone
	}
	_ = s.kv.Do(ctx, s.kv.B().Zrem().Key(appSigninNetKey(r.network())).Member(hashOf(id)).Build()).Error()
	answer := url.Values{"state": {r.State}, "iss": {s.origin}}
	if !allow {
		answer.Set("error", "access_denied")
		if r.madeFor(sess) {
			if err := s.sessions.Delete(ctx, sess); err != nil {
				return "", err
			}
		}
		return back(answer), nil
	}
	code := newAppSecret()
	kept, err := json.Marshal(appSigninCode{appSignin: r, Session: sess.ID, UserID: sess.UserID, Allowed: now().UnixMilli()})
	if err != nil {
		return "", err
	}
	if err := s.kv.Do(ctx, s.kv.B().Set().Key(appSigninCodeKey(code)).Value(string(kept)).Nx().Px(AppSigninCodeTTL).Build()).Error(); err != nil {
		return "", err
	}
	if err := s.record(ctx, actorOf(row), audit.AppSigninAllowed, target(row), r.details()); err != nil {
		return "", err
	}
	answer.Set("code", code)
	return back(answer), nil
}

// mayAllow says why a browser's session lets no app in now, in the
// person's words: policies and the account's own second step are asked
// about as at a new sign-in, however old the browser's is. Nothing is
// counted; the exchange asks again and counts.
func (s *Service) mayAllow(ctx context.Context, row store.User, sess *session.Session) error {
	q := store.New(s.pool)
	if weak, err := s.secondStepDue(ctx, q, row, sess.Method); err != nil {
		return err
	} else if weak {
		return errSignInAgain
	}
	setup, _, _, err := s.gateFor(ctx, q, row, sess.Method, graceLook)
	if err != nil {
		return err
	}
	if setup {
		return errSetupFirst
	}
	return nil
}

// cutAppSignins makes every code allowed until now worthless: a person's
// sessions were ended everywhere (EndSessions), and an app about to sign in
// with one is among them, also when the browser that allowed it is the one
// session kept.
func (s *Service) cutAppSignins(ctx context.Context, uid int64) error {
	return s.kv.Do(ctx, s.kv.B().Set().Key(appSigninCutKey(uid)).Value(strconv.FormatInt(now().UnixMilli(), 10)).Px(2*AppSigninCodeTTL).Build()).Error()
}

// appSigninCut says whether a code was allowed before such a cut.
func (s *Service) appSigninCut(ctx context.Context, rec appSigninCode) (bool, error) {
	at, err := s.kv.Do(ctx, s.kv.B().Get().Key(appSigninCutKey(rec.UserID)).Build()).AsInt64()
	if valkey.IsValkeyNil(err) {
		return false, nil
	}
	return err != nil || rec.Allowed <= at, err
}

// details are what the audit log says of a request.
func (r appSignin) details() map[string]any {
	return map[string]any{"client": r.Client, "device": r.Device, "platform": r.Platform, "from": r.IP}
}

// ExchangeAppSignin trades a code and its verifier for the app's session:
// a session of its own, signed in the way the browser was. Taking the code
// deletes it, whatever comes of it, so a stolen code tried with a wrong
// verifier is gone. A code that is unknown, used, expired, another app's or
// another verifier's, or whose browser session ended meanwhile (signed out
// everywhere, a new password) is refused alike and counted against the
// network (internal/auth/tries).
//
// It is a sign-in like any other (AGENTS.md, Organisations): it passes the
// gate with the way the browser signed in, on the policies and limits as
// they are now, never on what the browser's session was stamped with. It is
// refused, or held at the setup step, or counted in the grace period, as
// signInWith would; an app's session has no greatest age, so what is let
// through here stays. A browser that signed in only for this app was
// counted when it did.
//
// A browser session that began after the app asked was made only for this
// sign-in: it ends here, so signing in to the app leaves nobody signed in
// in the browser. One the person had before stays.
func (s *Service) ExchangeAppSignin(ctx context.Context, c Client, client, code, verifier string) (Result, error) {
	if !c.App {
		return Result{}, ErrAppOnly
	}
	var rec appSigninCode
	var from *session.Session
	err := s.Ticket(ctx, c, tries.AppSignin, errAppSignin, func() (bool, error) {
		ok, err := s.takeAppSigninCode(ctx, code, &rec)
		if err != nil {
			return true, err
		}
		sum := sha256.Sum256([]byte(verifier))
		if !ok || rec.Client != client ||
			subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(rec.Challenge)) != 1 {
			return false, nil
		}
		if from, err = s.sessions.Find(ctx, rec.UserID, rec.Session); err != nil {
			return true, err
		}
		if from == nil || from.State != session.Full {
			return false, nil
		}
		cut, err := s.appSigninCut(ctx, rec)
		return !cut || err != nil, err
	})
	if err != nil {
		if errors.Is(err, errAppSignin) {
			_ = s.record(ctx, audit.Actor{}, audit.SigninFailed, audit.Target{Type: "user"}, map[string]any{"step": "app_browser"})
		}
		return Result{}, err
	}
	row, err := s.user(ctx, rec.UserID)
	if err != nil {
		return Result{}, errAppSignin
	}
	if row.DisabledAt != nil {
		return Result{}, errDisabled
	}
	q := store.New(s.pool)
	if weak, err := s.secondStepDue(ctx, q, row, from.Method); err != nil {
		return Result{}, err
	} else if weak {
		return Result{}, errSignInAgain
	}
	// The policy version first, then the policy, as signInWith.
	pv, err := s.sessions.PolicyVersion(ctx)
	if err != nil {
		return Result{}, err
	}
	use := graceCount
	if rec.madeFor(from) {
		use = graceCounted
	}
	setup, due, eff, err := s.gateFor(ctx, q, row, from.Method, use)
	if err != nil {
		return Result{}, err
	}
	state := session.Full
	if setup {
		state = session.Setup
	}
	token, sess, err := s.sessions.CreateWith(ctx, row.ID, state, from.Method, c.ip(), c.UserAgent, true, session.Extra{Due: due,
		Limits: limitsOf(eff), PolicyV: pv, SID: from.SID, Client: rec.Client, Device: rec.Device, ConfirmedAt: from.ConfirmedAt})
	if err != nil {
		return Result{}, err
	}
	details := rec.details()
	details["method"] = from.Method
	if setup {
		err = s.record(ctx, actorOf(row), audit.TwoFactorSetupDue, target(row), details)
	} else {
		err = s.inTx(ctx, func(q *store.Queries) error {
			if err := q.TouchLogin(ctx, row.ID); err != nil {
				return err
			}
			return audit.Record(ctx, q, actorOf(row), audit.AppFromBrowser, target(row), details)
		})
	}
	if err != nil {
		return Result{}, err
	}
	if rec.madeFor(from) {
		if err := s.sessions.Delete(ctx, from); err != nil {
			return Result{}, err
		}
		if err := s.hub.Publish(ctx, []int64{row.ID}, []string{from.ID}, events.SessionEnded, nil); err != nil {
			s.log.ErrorContext(ctx, "announcing ended sessions failed", "err", err)
		}
	}
	return Result{Token: token, Session: sess, UserID: row.ID, Known: s.knownToken(c, row.ID)}, nil
}

// takeAppSigninCode reads and deletes a code; false when there is none (or
// the text cannot be one, which costs no Valkey round trip).
func (s *Service) takeAppSigninCode(ctx context.Context, code string, rec *appSigninCode) (bool, error) {
	if !isAppSecret(code) {
		return false, nil
	}
	raw, err := s.kv.Do(ctx, s.kv.B().Getdel().Key(appSigninCodeKey(code)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, rec)
}
