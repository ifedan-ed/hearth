package mailadmin

import (
	"reflect"
	"testing"
)

// TestParseZone: the records of the zone file the mail server writes,
// a DKIM key split over lines in parentheses read as one value.
func TestParseZone(t *testing.T) {
	zone := `v1-rsa-20261202._domainkey.example.org. IN TXT (
    "v=DKIM1; k=rsa; h=sha256; p=MIIB"
    "AQAB"
)
example.org. IN TXT "v=spf1 mx -all"
; a comment
example.org. IN MX 10 mail.example.org.
_imaps._tcp.example.org. IN SRV 0 1 993 mail.example.org.
autoconfig.example.org. IN CNAME mail.example.org.
`
	want := []HostedRecord{
		{Name: "v1-rsa-20261202._domainkey.example.org", Type: "TXT", Value: "v=DKIM1; k=rsa; h=sha256; p=MIIBAQAB"},
		{Name: "example.org", Type: "TXT", Value: "v=spf1 mx -all"},
		{Name: "example.org", Type: "MX", Value: "10 mail.example.org."},
		{Name: "_imaps._tcp.example.org", Type: "SRV", Value: "0 1 993 mail.example.org."},
		{Name: "autoconfig.example.org", Type: "CNAME", Value: "mail.example.org."},
	}
	if got := ParseZone(zone); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if got := ParseZone(""); len(got) != 0 {
		t.Fatalf("empty: %+v", got)
	}
}

// TestPublishState: manual DNS has nothing to publish; a failed task wins
// with its reason, then one waiting; none left is published.
func TestPublishState(t *testing.T) {
	task := func(dom, typ, reason string) taskJSON {
		var x taskJSON
		x.DomainID, x.Status.Type, x.Status.Reason = dom, typ, reason
		return x
	}
	waiting := []taskJSON{task("a", "Pending", ""), task("b", "Retry", "timeout")}
	failed := []taskJSON{task("b", "Failed", "refused by the provider")}
	for _, c := range []struct{ dns, dom, state, reason string }{
		{"manual", "a", "manual", ""},
		{"automatic", "a", "pending", ""},
		{"automatic", "b", "failed", "refused by the provider"},
		{"automatic", "c", "published", ""},
	} {
		if s, r := publishState(c.dns, c.dom, waiting, failed); s != c.state || r != c.reason {
			t.Errorf("%s %s: %s %q", c.dns, c.dom, s, r)
		}
	}
}

// TestMergeAliases: the addresses given, in order, each once; one already
// there keeps its own switch; the account's own address and unknown
// domains are not aliases.
func TestMergeAliases(t *testing.T) {
	names := map[string]string{"d1": "example.org", "d2": "example.net"}
	have := map[string]aliasJSON{"0": {Enabled: false, Name: "old", DomainID: "d1"}}
	got, err := mergeAliases(have, []string{"New@Example.net", "old@example.org", "new@example.net", "ann@example.org"}, names, "ann@example.org")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"0": aliasJSON{Enabled: true, Name: "new", DomainID: "d2"},
		"1": aliasJSON{Enabled: false, Name: "old", DomainID: "d1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if _, err := mergeAliases(nil, []string{"x@elsewhere.example"}, names, ""); err == nil {
		t.Fatal("an alias on a domain the server does not host")
	}
	if _, err := mergeAliases(nil, []string{"no address"}, names, ""); err == nil {
		t.Fatal("not an address")
	}
}

// TestLocalPart: what Hearth lets an admin name an address.
func TestLocalPart(t *testing.T) {
	for in, want := range map[string]string{"Ann": "ann", " ward.4 ": "ward.4", "a": "a", "first_last-2": "first_last-2"} {
		if got, err := localPart(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "bad name", "x!", ".lead", "trail.", "two..dots", "ü"} {
		if _, err := localPart(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

// TestRecipients: list recipients are bare addresses, kept once, blank
// lines skipped, a name or a non-address refused.
func TestRecipients(t *testing.T) {
	got, err := recipients([]string{"A@Example.org", "", "a@example.org", "b@other.example"})
	if err != nil || !reflect.DeepEqual(got, map[string]bool{"a@example.org": true, "b@other.example": true}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"Ann <a@example.org>", "nobody", "x@localhost"} {
		if _, err := recipients([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
