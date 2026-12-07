// Package krbtest makes Kerberos test material in the process, with no
// KDC: a realm's service keytab and the Negotiate tokens a browser on one
// of its computers would send, each ticket sealed with the keytab's own
// key exactly as a KDC seals it. It is for tests of internal/kerberos and
// of the sign-in built on it (scripts/krb-token hands its tokens to the
// browser tests); the proof against a real KDC is internal/httpapi's
// TestKerberosRealKDC.
package krbtest

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/spnego"
	"github.com/jcmturner/gokrb5/v8/types"
)

// TB is what the helpers need of a test: testing.TB, or a program's own
// stand-in (scripts/krb-token, which makes tokens for the browser tests).
type TB interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// Realm is a test realm with Hearth's service principal HTTP/<host> and
// its keytab.
type Realm struct {
	Name, Host string
	kt         *keytab.Keytab
	kvno       uint8
}

// servicePassword derives the service keys; any string will do.
const servicePassword = "service key of a test realm"

// New makes the realm's keytab: AES-256 and AES-128 keys of
// HTTP/<host>@<realm> at key version 1, as ktpass, ipa-getkeytab and
// kadmin write them.
func New(t TB, realm, host string) *Realm {
	t.Helper()
	return newAt(t, realm, host, 1)
}

func newAt(t TB, realm, host string, kvno uint8) *Realm {
	t.Helper()
	kt := keytab.New()
	for _, e := range []int32{etypeID.AES256_CTS_HMAC_SHA1_96, etypeID.AES128_CTS_HMAC_SHA1_96} {
		if err := kt.AddEntry("HTTP/"+host, realm, servicePassword, time.Now(), kvno, e); err != nil {
			t.Fatal(err)
		}
	}
	return &Realm{Name: realm, Host: host, kt: kt, kvno: kvno}
}

// Rekeyed is the same service with its key changed (a new key version),
// as after a password reset of the service account: tickets made with it
// are what a stale keytab cannot read.
func (r *Realm) Rekeyed(t TB) *Realm { return newAt(t, r.Name, r.Host, r.kvno+1) }

// SPN is the service principal as admins write it.
func (r *Realm) SPN() string { return "HTTP/" + r.Host + "@" + r.Name }

// Keytab is the keytab file's bytes.
func (r *Realm) Keytab(t TB) []byte {
	t.Helper()
	b, err := r.kt.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Ticket is how a token is made.
type Ticket struct {
	// Client is the user's principal name ("alice", or "alice/admin");
	// ClientRealm its realm ("" for the realm's own).
	Client, ClientRealm string
	// AuthRealm, when set, is the realm the client writes into its
	// authenticator instead of the ticket's client realm: the client
	// holds the session key, so it can write any realm there, and only
	// the ticket's (sealed by the KDC) may be believed.
	AuthRealm string
	// Skew moves the authenticator's time from now (a computer whose
	// clock is off).
	Skew time.Duration
	// Expired: the ticket ended an hour ago.
	Expired bool
	// NoMutual: the client does not ask for mutual authentication.
	NoMutual bool
	// Legacy: SPNEGO names Microsoft's legacy Kerberos OID first, as
	// Windows does. Bare: a Kerberos GSS token without SPNEGO.
	Legacy, Bare bool
}

// Token is one Negotiate token and what a test needs to check the answer.
type Token struct {
	Bytes []byte
	// Key is the ticket's session key; CTime and Cusec the
	// authenticator's time, which the AP-REP must repeat.
	Key   types.EncryptionKey
	CTime time.Time
	Cusec int
}

// Header is the token as the browser sends it.
func (k Token) Header() string { return "Negotiate " + base64.StdEncoding.EncodeToString(k.Bytes) }

// Token makes a token for HTTP/<host> as the realm's KDC would have
// issued its ticket.
func (r *Realm) Token(t TB, o Ticket) Token {
	t.Helper()
	crealm := o.ClientRealm
	if crealm == "" {
		crealm = r.Name
	}
	cname := types.PrincipalName{NameType: 1, NameString: strings.Split(o.Client, "/")}
	sname := types.PrincipalName{NameType: 2, NameString: []string{"HTTP", r.Host}}
	now := time.Now().UTC()
	start, end := now.Add(-time.Minute), now.Add(10*time.Hour)
	if o.Expired {
		start, end = now.Add(-11*time.Hour), now.Add(-time.Hour)
	}
	tkt, key, err := messages.NewTicket(cname, crealm, sname, r.Name, types.NewKrbFlags(), r.kt, etypeID.AES256_CTS_HMAC_SHA1_96, int(r.kvno), start, start, end, end)
	if err != nil {
		t.Fatal(err)
	}
	arealm := crealm
	if o.AuthRealm != "" {
		arealm = o.AuthRealm
	}
	auth, err := types.NewAuthenticator(arealm, cname)
	if err != nil {
		t.Fatal(err)
	}
	auth.CTime = auth.CTime.Add(o.Skew)
	// The GSS checksum (RFC 4121, 4.1.1): 16 bytes of channel binding
	// hash (none), then the flags; mutual is 2, integrity 32.
	flags := uint32(32)
	if !o.NoMutual {
		flags |= 2
	}
	ck := make([]byte, 24)
	binary.LittleEndian.PutUint32(ck[0:4], 16)
	binary.LittleEndian.PutUint32(ck[20:24], flags)
	auth.Cksum = types.Checksum{CksumType: 0x8003, Checksum: ck}
	req, err := messages.NewAPReq(tkt, key, auth)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := req.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	oid, _ := asn1.Marshal(gssapi.OIDKRB5.OID())
	inner := asn1tools.AddASNAppTag(append(append(oid, 0x01, 0x00), raw...), 0)
	out := Token{Key: key, CTime: auth.CTime.Truncate(time.Second), Cusec: auth.Cusec}
	if o.Bare {
		out.Bytes = inner
		return out
	}
	mech := gssapi.OIDKRB5.OID()
	if o.Legacy {
		mech = gssapi.OIDMSLegacyKRB5.OID()
	}
	out.Bytes = negInit(t, []asn1.ObjectIdentifier{mech, gssapi.OIDKRB5.OID()}, inner)
	return out
}

// NTLM is what Windows sends inside Negotiate when it has no ticket for
// the site: SPNEGO preferring NTLM, with an NTLM NEGOTIATE message.
func NTLM(t TB) []byte {
	t.Helper()
	ntlm := asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 2, 10}
	return negInit(t, []asn1.ObjectIdentifier{ntlm, gssapi.OIDKRB5.OID()}, []byte("NTLMSSP\x00\x01\x00\x00\x00\x07\x82\x08\xa2"))
}

// negInit is an SPNEGO NegTokenInit with its generic token header.
func negInit(t TB, mechs []asn1.ObjectIdentifier, mechToken []byte) []byte {
	t.Helper()
	tok := spnego.SPNEGOToken{Init: true, NegTokenInit: spnego.NegTokenInit{MechTypes: mechs, MechTokenBytes: mechToken}}
	b, err := tok.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// CheckReply checks the answer's mutual-authentication token the way a
// client does: a NegTokenResp that completed (unless bare), whose
// response token is an AP-REP that opens with the session key and repeats
// the authenticator's time. wantMech is the mechanism the answer must
// name (the client's own first).
func CheckReply(t TB, reply []byte, k Token, bare bool, wantMech asn1.ObjectIdentifier) {
	t.Helper()
	inner := reply
	if !bare {
		var resp spnego.NegTokenResp
		if err := resp.Unmarshal(reply); err != nil {
			t.Fatalf("not a NegTokenResp: %v", err)
		}
		if resp.NegState != asn1.Enumerated(spnego.NegStateAcceptCompleted) || !resp.SupportedMech.Equal(wantMech) {
			t.Fatalf("NegTokenResp state %d mech %v", resp.NegState, resp.SupportedMech)
		}
		inner = resp.ResponseToken
	}
	var oid asn1.ObjectIdentifier
	rest, err := asn1.UnmarshalWithParams(inner, &oid, "application,explicit,tag:0")
	if err != nil || !oid.Equal(gssapi.OIDKRB5.OID()) || len(rest) < 2 || rest[0] != 2 || rest[1] != 0 {
		t.Fatalf("not a Kerberos AP-REP token: %v %x", err, inner)
	}
	var rep messages.APRep
	if err := rep.Unmarshal(rest[2:]); err != nil {
		t.Fatalf("AP-REP: %v", err)
	}
	plain, err := crypto.DecryptEncPart(rep.EncPart, k.Key, keyusage.AP_REP_ENCPART)
	if err != nil {
		t.Fatalf("the AP-REP does not open with the session key: %v", err)
	}
	var part messages.EncAPRepPart
	if err := part.Unmarshal(plain); err != nil {
		t.Fatalf("AP-REP part: %v", err)
	}
	if !part.CTime.Equal(k.CTime) || part.Cusec != k.Cusec {
		t.Fatalf("the AP-REP repeats %v.%d, the authenticator said %v.%d", part.CTime, part.Cusec, k.CTime, k.Cusec)
	}
}
