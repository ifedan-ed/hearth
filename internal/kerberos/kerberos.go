// Package kerberos is the protocol half of Kerberos sign-in
// (docs/roadmap.md, "Phase 0 follow-up", step 3; docs/decisions.md,
// "Kerberos sign-in"): a browser on a computer joined to an Active
// Directory, FreeIPA or MIT realm sends an HTTP Negotiate (SPNEGO, RFC
// 4559 and RFC 4178) token carrying a Kerberos AP-REQ for Hearth's service
// principal; this package checks it with the realm's keytab and says whose
// it is. Hearth is only ever the service (the acceptor), never a KDC and
// never an identity provider for anything else.
//
// What it does, and why it is shaped so:
//
//   - The token is checked with github.com/jcmturner/gokrb5 (Apache-2.0,
//     pure Go: no cgo, no MIT or Heimdal library in the image). Only its
//     message and crypto parts are used: its SPNEGO HTTP wrapper keeps a
//     replay cache in each process's memory and never answers with an
//     AP-REP, and Hearth needs both done otherwise (below).
//   - Mutual authentication: when the client asks for it (the GSS
//     checksum's mutual flag, which every browser and curl set), the
//     answer carries an AP-REP sealed with the ticket's session key, so the
//     browser knows it reached the real service. gokrb5 cannot make one;
//     aprep.go does.
//   - Replays: Accept names each authenticator (ReplayKey); the caller
//     keeps the names in Valkey for twice the clock skew, so a token seen
//     by one instance is refused by every other one too.
//   - Clock skew: five minutes either way (MaxSkew), Kerberos' usual
//     default. A computer whose clock is further off gets ErrSkew, which
//     the sign-in page says plainly, instead of a generic refusal.
//   - NTLM: Windows falls back to NTLM inside Negotiate when it has no
//     ticket for Hearth (the address not in the intranet zone, no service
//     principal registered). That is refused as ErrNTLM, never accepted:
//     NTLM is not Kerberos and has no keytab to check it with.
//   - Only principals of the configured realm sign in, and only plain
//     user principals (one name component): "alice@CORP.EXAMPLE", never
//     "alice/admin@CORP.EXAMPLE" or a trusted realm's people. One explicit
//     rule, no guessing across realms.
package kerberos

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/spnego"
	"github.com/jcmturner/gokrb5/v8/types"
)

// MaxSkew is how far a client's clock may be from the server's, either
// way, before its authenticator is refused (RFC 4120's usual five
// minutes; Active Directory's default too).
const MaxSkew = 5 * time.Minute

// MaxKeytab is the largest keytab Hearth takes: a service's keytab is a
// few hundred bytes per key, so this is room for hundreds of keys.
const MaxKeytab = 64 << 10

// MaxToken is the largest Negotiate token judged. A ticket with a large
// Active Directory PAC (many groups) runs to a few tens of kilobytes;
// anything bigger is not a browser's token.
const MaxToken = 64 << 10

// The refusals Accept gives. Each is something the sign-in page or the
// admin can act on; every other failure is ErrRefused.
var (
	// ErrNTLM: the client offered NTLM, not Kerberos (no ticket for
	// Hearth's service principal on that computer).
	ErrNTLM = errors.New("kerberos: the client offered NTLM, not Kerberos")
	// ErrSkew: the client's clock is more than MaxSkew from the server's.
	ErrSkew = errors.New("kerberos: the client's clock is too far off")
	// ErrRealm: a principal of another realm, or not a plain user's.
	ErrRealm = errors.New("kerberos: not a user of this realm")
	// ErrKey: the ticket is for a key the keytab does not hold (another
	// service, or a key version the keytab has not caught up with).
	ErrKey = errors.New("kerberos: the keytab has no key for this ticket")
	// ErrExpired: the ticket has expired or is not valid yet.
	ErrExpired = errors.New("kerberos: the ticket is expired or not yet valid")
	// ErrRefused: anything else wrong with the token.
	ErrRefused = errors.New("kerberos: token refused")
)

// Principal is a verified client principal: a user's name and realm.
type Principal struct {
	Name  string
	Realm string
}

// String is the principal as people write it: name@REALM.
func (p Principal) String() string { return p.Name + "@" + p.Realm }

// SPN is a service principal: its name components and its realm, as
// "HTTP/hearth.example.org@EXAMPLE.ORG".
type SPN struct {
	Components []string
	Realm      string
}

// String is the service principal as people write it.
func (s SPN) String() string { return strings.Join(s.Components, "/") + "@" + s.Realm }

// ParseSPN reads "service/host@REALM". The realm is required (one
// explicit realm, never a default), and so are the service and the host.
func ParseSPN(s string) (SPN, error) {
	name, realm, ok := strings.Cut(strings.TrimSpace(s), "@")
	if !ok || realm == "" || strings.ContainsAny(realm, "@/ ") {
		return SPN{}, errors.New("kerberos: a service principal is service/host@REALM")
	}
	parts := strings.Split(name, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.ContainsAny(name, " ") {
		return SPN{}, errors.New("kerberos: a service principal is service/host@REALM")
	}
	return SPN{Components: parts, Realm: realm}, nil
}

// KeytabKey is one key of a keytab, as Administration shows it: never the
// key itself.
type KeytabKey struct {
	Principal string    `json:"principal"`
	KVNO      uint32    `json:"kvno"`
	EncType   string    `json:"encType"`
	Added     time.Time `json:"added,omitzero"`
}

// ReadKeytab parses a keytab file (MIT's format, which ktpass, ipa-getkeytab
// and kadmin all write). The library's parser indexes the bytes as the
// file's lengths say; a damaged file must be a refusal, never a crash, so
// a panic in it is one.
func ReadKeytab(b []byte) (kt *keytab.Keytab, err error) {
	if len(b) == 0 || len(b) > MaxKeytab || b[0] != 5 {
		return nil, errors.New("kerberos: not a keytab")
	}
	defer func() {
		if recover() != nil {
			kt, err = nil, errors.New("kerberos: not a keytab")
		}
	}()
	kt = keytab.New()
	if err := kt.Unmarshal(b); err != nil {
		return nil, fmt.Errorf("kerberos: not a keytab: %w", err)
	}
	if len(kt.Entries) == 0 {
		return nil, errors.New("kerberos: the keytab holds no keys")
	}
	return kt, nil
}

// Entries lists a keytab's keys for Administration.
func Entries(kt *keytab.Keytab) []KeytabKey {
	out := make([]KeytabKey, 0, len(kt.Entries))
	for _, e := range kt.Entries {
		out = append(out, KeytabKey{Principal: e.Principal.String(), KVNO: e.KVNO, EncType: encName(e.Key.KeyType), Added: e.Timestamp.UTC()})
	}
	return out
}

// encNames are the encryption types admins meet in today's keytabs, by
// the names klist and ktutil print; any other shows as its number.
var encNames = map[int32]string{
	etypeID.AES256_CTS_HMAC_SHA1_96: "aes256-cts-hmac-sha1-96", etypeID.AES128_CTS_HMAC_SHA1_96: "aes128-cts-hmac-sha1-96",
	etypeID.AES256_CTS_HMAC_SHA384_192: "aes256-cts-hmac-sha384-192", etypeID.AES128_CTS_HMAC_SHA256_128: "aes128-cts-hmac-sha256-128",
	etypeID.RC4_HMAC: "arcfour-hmac", etypeID.DES3_CBC_SHA1_KD: "des3-cbc-sha1",
}

// encName names an encryption type.
func encName(id int32) string {
	if n, ok := encNames[id]; ok {
		return n
	}
	return strconv.Itoa(int(id))
}

// Holds says whether the keytab has at least one key of the service
// principal: without one no ticket for it can ever be read.
func Holds(kt *keytab.Keytab, spn SPN) bool {
	for _, e := range kt.Entries {
		if e.Principal.Realm == spn.Realm && slices.Equal(e.Principal.Components, spn.Components) {
			return true
		}
	}
	return false
}

// Acceptor checks Negotiate tokens for one service principal with one
// keytab. It holds no state between tokens and is safe for concurrent use.
type Acceptor struct {
	kt  *keytab.Keytab
	spn SPN
	// sname is spn as the library's principal name.
	sname types.PrincipalName
}

// NewAcceptor makes the acceptor for a service principal, refusing a
// keytab that holds no key of it (a typo in the principal, or another
// service's keytab, is said at once, not at the first sign-in).
func NewAcceptor(kt *keytab.Keytab, spn SPN) (*Acceptor, error) {
	if !Holds(kt, spn) {
		return nil, fmt.Errorf("kerberos: the keytab has no key for %s", spn)
	}
	return &Acceptor{kt: kt, spn: spn, sname: types.PrincipalName{NameType: 2 /* KRB_NT_SRV_INST */, NameString: spn.Components}}, nil
}

// Accepted is a token that passed: whose it is, the token to send back
// (base64 goes in "WWW-Authenticate: Negotiate ..."; nil when there is
// nothing to send), and the authenticator's name for the replay check.
type Accepted struct {
	Principal Principal
	Reply     []byte
	ReplayKey string
	// ValidUntil is the ticket's end: a session never needs to outlive
	// it, but Hearth's own session limits decide (the ticket is only the
	// way in).
	ValidUntil time.Time
}

// The mechanisms' object identifiers this package recognises.
var (
	oidKRB5     = gssapi.OIDKRB5.OID()
	oidMSLegacy = gssapi.OIDMSLegacyKRB5.OID()
	oidNTLM     = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 2, 10}
)

// Accept checks a Negotiate token from a client at clientIP (nil when not
// known; it matters only for a ticket bound to addresses). It accepts an
// SPNEGO NegTokenInit whose preferred mechanism is Kerberos (what browsers
// and curl send) and a bare Kerberos GSS token.
func (a *Acceptor) Accept(token []byte, clientIP net.IP) (Accepted, error) {
	if len(token) == 0 || len(token) > MaxToken {
		return Accepted{}, ErrRefused
	}
	if bytes.HasPrefix(token, []byte("NTLMSSP\x00")) {
		return Accepted{}, ErrNTLM
	}
	mechToken, mech, wrapped, err := unwrap(token)
	if err != nil {
		return Accepted{}, err
	}
	var kt spnego.KRB5Token
	if err := kt.Unmarshal(mechToken); err != nil || !kt.IsAPReq() {
		return Accepted{}, ErrRefused
	}
	req := kt.APReq
	var addr types.HostAddress
	if clientIP != nil {
		addr = types.HostAddressFromNetIP(clientIP)
	}
	if req.Ticket.Realm != a.spn.Realm {
		return Accepted{}, ErrKey
	}
	ok, err := req.Verify(a.kt, MaxSkew, addr, &a.sname)
	if err != nil || !ok {
		return Accepted{}, classify(err)
	}
	p, err := userOf(req.Ticket.DecryptedEncPart, req.Authenticator, a.spn.Realm)
	if err != nil {
		return Accepted{}, err
	}
	out := Accepted{Principal: p, ReplayKey: replayKey(req), ValidUntil: req.Ticket.DecryptedEncPart.EndTime}
	var inner []byte
	if mutual(req.Authenticator) {
		if inner, err = apRep(req); err != nil {
			return Accepted{}, err
		}
	}
	if !wrapped {
		out.Reply = inner
		return out, nil
	}
	resp := spnego.NegTokenResp{NegState: asn1.Enumerated(spnego.NegStateAcceptCompleted), SupportedMech: mech, ResponseToken: inner}
	if out.Reply, err = resp.Marshal(); err != nil {
		return Accepted{}, err
	}
	return out, nil
}

// unwrap takes the Kerberos token out of an SPNEGO NegTokenInit (wrapped)
// or returns a bare Kerberos GSS token as it is, with the mechanism the
// answer must name (the client's own preferred OID: Windows prefers
// Microsoft's legacy one).
func unwrap(token []byte) (mechToken []byte, mech asn1.ObjectIdentifier, wrapped bool, err error) {
	var t spnego.SPNEGOToken
	if t.Unmarshal(token) != nil {
		// A bare Kerberos token carries the Kerberos OID itself.
		var oid asn1.ObjectIdentifier
		if _, err := asn1.UnmarshalWithParams(token, &oid, "application,explicit,tag:0"); err == nil && oid.Equal(oidKRB5) {
			return token, oidKRB5, false, nil
		}
		return nil, nil, false, ErrRefused
	}
	if !t.Init || len(t.NegTokenInit.MechTypes) == 0 {
		return nil, nil, false, ErrRefused
	}
	first := t.NegTokenInit.MechTypes[0]
	switch {
	case first.Equal(oidKRB5) || first.Equal(oidMSLegacy):
	case first.Equal(oidNTLM):
		return nil, nil, false, ErrNTLM
	default:
		return nil, nil, false, ErrRefused
	}
	if len(t.NegTokenInit.MechTokenBytes) == 0 {
		// No optimistic token: Hearth would have to ask for one in a
		// second round, which browsers never need (they always send it).
		return nil, nil, false, ErrRefused
	}
	return t.NegTokenInit.MechTokenBytes, first, true, nil
}

// classify turns the library's refusal into one of the package's.
func classify(err error) error {
	var kerr messages.KRBError
	if errors.As(err, &kerr) {
		switch kerr.ErrorCode {
		case 37: // KRB_AP_ERR_SKEW
			return ErrSkew
		case 32, 33: // KRB_AP_ERR_TKT_EXPIRED, KRB_AP_ERR_TKT_NYV
			return ErrExpired
		case 45: // KRB_AP_ERR_NOKEY
			return ErrKey
		}
		return ErrRefused
	}
	// The library wraps its NOKEY refusal in a message of its own; its
	// words are the only mark left.
	if err != nil && strings.Contains(err.Error(), "matching key not found in keytab") {
		return ErrKey
	}
	return ErrRefused
}

// userOf is the ticket's client as a Principal of realm: a plain user
// principal (one name component) of that realm only.
//
// The client's realm is read from the ticket's sealed part, which the KDC
// wrote and only the service key opens, never from the authenticator: the
// client seals the authenticator itself with the session key, so it can
// write any realm there, and the library compares the authenticator's
// name with the ticket's but not its realm. A trusted realm's alice
// holding a cross-realm ticket for Hearth would otherwise sign in as this
// realm's alice by writing this realm into her authenticator. The
// authenticator must still agree with the ticket, so a mismatch is
// refused rather than read either way.
func userOf(tkt messages.EncTicketPart, auth types.Authenticator, realm string) (Principal, error) {
	if tkt.CRealm != realm || auth.CRealm != tkt.CRealm || len(tkt.CName.NameString) != 1 || tkt.CName.NameString[0] == "" ||
		!auth.CName.Equal(tkt.CName) {
		return Principal{}, ErrRealm
	}
	return Principal{Name: tkt.CName.NameString[0], Realm: tkt.CRealm}, nil
}

// replayKey names an authenticator: its client, its time to the
// microsecond and the ticket's service. Two tokens with the same name in
// MaxSkew are a replay (RFC 4120, 3.2.3).
func replayKey(req messages.APReq) string {
	a := req.Authenticator
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00%s", a.CRealm, a.CName.PrincipalNameString(), a.CTime.Unix(), a.Cusec, req.Ticket.SName.PrincipalNameString())
	return hex.EncodeToString(h.Sum(nil))
}

// gssChecksum is the authenticator checksum type GSS-API uses to carry
// its flags (RFC 4121, 4.1.1), and gssMutual its mutual-authentication
// flag.
const (
	gssChecksum = 0x8003
	gssMutual   = 2
)

// mutual says whether the client asked to authenticate the service: the
// flags in the GSS checksum (bytes 20 to 23, little-endian).
func mutual(a types.Authenticator) bool {
	c := a.Cksum.Checksum
	return a.Cksum.CksumType == gssChecksum && len(c) >= 24 && binary.LittleEndian.Uint32(c[20:24])&gssMutual != 0
}
