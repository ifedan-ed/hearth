package kerberos_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/gssapi"

	"hearth/internal/kerberos"
	"hearth/internal/kerberos/krbtest"
)

// acceptor is the realm's acceptor, from its keytab file as an admin
// uploads it.
func acceptor(t *testing.T, r *krbtest.Realm) *kerberos.Acceptor {
	t.Helper()
	kt, err := kerberos.ReadKeytab(r.Keytab(t))
	if err != nil {
		t.Fatal(err)
	}
	spn, err := kerberos.ParseSPN(r.SPN())
	if err != nil {
		t.Fatal(err)
	}
	a, err := kerberos.NewAcceptor(kt, spn)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// TestAccept: what browsers send passes, names its user and gets an
// AP-REP the client can open (mutual authentication), echoing the
// client's own mechanism; a client that asks for no mutual authentication
// gets no token; a bare Kerberos token works too. Each token's replay
// name is its own and the same on a second look.
func TestAccept(t *testing.T) {
	r := krbtest.New(t, "CORP.EXAMPLE", "hearth.corp.example")
	a := acceptor(t, r)
	for _, tc := range []struct {
		name string
		o    krbtest.Ticket
	}{
		{"spnego", krbtest.Ticket{Client: "alice"}},
		{"windows legacy oid", krbtest.Ticket{Client: "alice", Legacy: true}},
		{"bare kerberos", krbtest.Ticket{Client: "alice", Bare: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := r.Token(t, tc.o)
			got, err := a.Accept(tok.Bytes, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Principal != (kerberos.Principal{Name: "alice", Realm: "CORP.EXAMPLE"}) || got.Principal.String() != "alice@CORP.EXAMPLE" {
				t.Fatalf("principal %+v", got.Principal)
			}
			if got.ReplayKey == "" || got.ValidUntil.Before(time.Now()) {
				t.Fatalf("replay key %q, valid until %v", got.ReplayKey, got.ValidUntil)
			}
			mech := gssapi.OIDKRB5.OID()
			if tc.o.Legacy {
				mech = gssapi.OIDMSLegacyKRB5.OID()
			}
			krbtest.CheckReply(t, got.Reply, tok, tc.o.Bare, mech)
			again, err := a.Accept(tok.Bytes, nil)
			if err != nil || again.ReplayKey != got.ReplayKey {
				t.Fatalf("a second look: %v, key %q then %q", err, got.ReplayKey, again.ReplayKey)
			}
		})
	}
	other, _ := a.Accept(r.Token(t, krbtest.Ticket{Client: "alice"}).Bytes, nil)
	first, _ := a.Accept(r.Token(t, krbtest.Ticket{Client: "bob"}).Bytes, nil)
	if other.ReplayKey == first.ReplayKey {
		t.Fatal("two tokens share a replay name")
	}

	got, err := a.Accept(r.Token(t, krbtest.Ticket{Client: "alice", NoMutual: true}).Bytes, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Reply) == 0 {
		t.Fatal("no NegTokenResp at all")
	}
}

// TestRefusals: each way a token goes wrong gets its own refusal, so the
// sign-in page can say what to do and only forgeries are counted.
func TestRefusals(t *testing.T) {
	r := krbtest.New(t, "CORP.EXAMPLE", "hearth.corp.example")
	a := acceptor(t, r)
	other := krbtest.New(t, "OTHER.EXAMPLE", "hearth.corp.example")
	for _, tc := range []struct {
		name  string
		token []byte
		want  error
	}{
		{"clock ahead", r.Token(t, krbtest.Ticket{Client: "alice", Skew: 7 * time.Minute}).Bytes, kerberos.ErrSkew},
		{"clock behind", r.Token(t, krbtest.Ticket{Client: "alice", Skew: -7 * time.Minute}).Bytes, kerberos.ErrSkew},
		{"expired ticket", r.Token(t, krbtest.Ticket{Client: "alice", Expired: true}).Bytes, kerberos.ErrExpired},
		{"another realm's user", r.Token(t, krbtest.Ticket{Client: "alice", ClientRealm: "TRUSTED.EXAMPLE"}).Bytes, kerberos.ErrRealm},
		// A trusted realm's alice holds a cross-realm ticket for Hearth
		// and writes Hearth's realm into the authenticator she seals
		// herself: still TRUSTED's alice, never CORP's.
		{"another realm's user claiming this realm", r.Token(t, krbtest.Ticket{Client: "alice", ClientRealm: "TRUSTED.EXAMPLE", AuthRealm: "CORP.EXAMPLE"}).Bytes, kerberos.ErrRealm},
		{"an instance principal", r.Token(t, krbtest.Ticket{Client: "alice/admin"}).Bytes, kerberos.ErrRealm},
		{"a key the keytab lacks", r.Rekeyed(t).Token(t, krbtest.Ticket{Client: "alice"}).Bytes, kerberos.ErrKey},
		{"another realm's service", other.Token(t, krbtest.Ticket{Client: "alice"}).Bytes, kerberos.ErrKey},
		{"ntlm in spnego", krbtest.NTLM(t), kerberos.ErrNTLM},
		{"raw ntlm", []byte("NTLMSSP\x00\x01\x00\x00\x00"), kerberos.ErrNTLM},
		{"garbage", []byte("not a token at all"), kerberos.ErrRefused},
		{"empty", nil, kerberos.ErrRefused},
		{"truncated", r.Token(t, krbtest.Ticket{Client: "alice"}).Bytes[:60], kerberos.ErrRefused},
		{"too large", make([]byte, kerberos.MaxToken+1), kerberos.ErrRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := a.Accept(tc.token, nil); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	// Within the skew it passes.
	if _, err := a.Accept(r.Token(t, krbtest.Ticket{Client: "alice", Skew: 4 * time.Minute}).Bytes, nil); err != nil {
		t.Fatalf("four minutes off: %v", err)
	}
}

// TestKeytab: a keytab is read, listed without its keys and checked for
// the service principal; a damaged one is a refusal, never a crash.
func TestKeytab(t *testing.T) {
	r := krbtest.New(t, "CORP.EXAMPLE", "hearth.corp.example")
	raw := r.Keytab(t)
	kt, err := kerberos.ReadKeytab(raw)
	if err != nil {
		t.Fatal(err)
	}
	es := kerberos.Entries(kt)
	if len(es) != 2 || es[0].Principal != "HTTP/hearth.corp.example@CORP.EXAMPLE" || es[0].KVNO != 1 ||
		es[0].EncType != "aes256-cts-hmac-sha1-96" || es[1].EncType != "aes128-cts-hmac-sha1-96" {
		t.Fatalf("entries %+v", es)
	}
	spn, _ := kerberos.ParseSPN(r.SPN())
	if !kerberos.Holds(kt, spn) {
		t.Fatal("the keytab does not hold its own principal")
	}
	wrong, _ := kerberos.ParseSPN("HTTP/other.corp.example@CORP.EXAMPLE")
	if kerberos.Holds(kt, wrong) {
		t.Fatal("holds another principal")
	}
	if _, err := kerberos.NewAcceptor(kt, wrong); err == nil {
		t.Fatal("an acceptor for a principal the keytab lacks")
	}
	// Every cut of a real keytab is read without a panic (a cut between
	// whole entries is a shorter keytab; anything else a refusal).
	for n := 1; n < len(raw); n++ {
		_, _ = kerberos.ReadKeytab(raw[:n])
	}
	for _, bad := range [][]byte{nil, {5}, {5, 2}, []byte("hello"), append([]byte{5, 2}, make([]byte, 64)...), make([]byte, kerberos.MaxKeytab+1)} {
		if _, err := kerberos.ReadKeytab(bad); err == nil {
			t.Fatalf("read %x as a keytab", bad)
		}
	}
}

// TestParseSPN: the service principal is service/host@REALM, nothing
// less.
func TestParseSPN(t *testing.T) {
	spn, err := kerberos.ParseSPN(" HTTP/hearth.corp.example@CORP.EXAMPLE ")
	if err != nil || spn.String() != "HTTP/hearth.corp.example@CORP.EXAMPLE" || spn.Realm != "CORP.EXAMPLE" {
		t.Fatalf("%v %v", spn, err)
	}
	for _, bad := range []string{"", "HTTP/hearth", "hearth@CORP", "HTTP/@CORP", "/hearth@CORP", "HTTP/a/b@CORP", "HTTP/a@", "HTTP/a@B@C", "HTTP/a b@CORP"} {
		if _, err := kerberos.ParseSPN(bad); err == nil {
			t.Fatalf("parsed %q", bad)
		}
	}
}
