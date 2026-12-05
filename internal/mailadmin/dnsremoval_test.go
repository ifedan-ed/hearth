package mailadmin

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"hearth/internal/fault"
)

// seenRemoval is a removal task as Hearth Mail answered it (its
// .work/api-for-hearth.md, from a run of its own test), the list cut
// short: a domain removed while its provider was down.
const seenRemoval = `{"@type": "DnsManagement", "id": "jryf1upwacaa", "domainId": "e", "domainName": "down.example.org",
 "dnsServerId": "jryf1uosaeqa", "origin": null, "updateRecords": {}, "onSuccessRenewCertificate": false, "due": "2026-12-05T00:44:14Z",
 "removeRecords": {
   "0": {"name": "_dmarc.down.example.org", "recordType": "TXT", "value": "v=DMARC1; p=reject; rua=mailto:postmaster@down.example.org"},
   "1": {"name": "_imaps._tcp.down.example.org", "recordType": "SRV", "value": "0 1 993 mail.example.org."},
   "10": {"name": "down.example.org", "recordType": "MX", "value": "10 mail.example.org."},
   "2": {"name": "down.example.org", "recordType": "TXT", "value": "v=spf1 mx -all"}},
 "status": {"@type": "Retry", "createdAt": "2026-12-05T00:43:24Z", "due": "2026-12-05T00:44:14Z", "attemptNumber": 1,
   "failureReason": "14 DNS records of down.example.org were left in the zone\nThe DNS provider could not be reached (Client error: io error: Connection refused (os error 111)): _dmarc.down.example.org/TXT\nNot tried after that: _imaps._tcp.down.example.org/SRV, down.example.org/MX and 1 more"}}`

// seenPublish is a publish task: no domain name, no records to remove.
const seenPublish = `{"@type": "DnsManagement", "id": "p1", "domainId": "d", "domainName": null, "dnsServerId": null, "origin": null,
 "removeRecords": {}, "status": {"@type": "Pending"}}`

func task(t *testing.T, raw string) taskJSON {
	t.Helper()
	var x taskJSON
	if err := json.Unmarshal([]byte(raw), &x); err != nil {
		t.Fatal(err)
	}
	return x
}

// TestRemovalsOf: removal tasks (the ones that name their domain) are
// listed once each with the records still in the zone in the server's
// order ("10" after "2") and the reason in one line; publishes are not.
func TestRemovalsOf(t *testing.T) {
	waiting := task(t, seenRemoval)
	failed := waiting
	failed.ID, failed.DomainName, failed.Status.Type = "f1", "gone.example.org", "Failed"
	failed.Status.Reason = "2 DNS records of gone.example.org were left in the zone\nThe DNS provider refused the credentials (HTTP 403: Invalid access token): gone.example.org/MX, gone.example.org/TXT"
	got := removalsOf([]taskJSON{failed}, []taskJSON{task(t, seenPublish), waiting, failed})
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	down, gone := got[0], got[1]
	if down.ID != "jryf1upwacaa" || down.Domain != "down.example.org" || down.State != "pending" ||
		down.Reason != "The DNS provider could not be reached (Client error: io error: Connection refused (os error 111))" {
		t.Errorf("waiting: %+v", down)
	}
	want := []HostedRecord{
		{Name: "_dmarc.down.example.org", Type: "TXT", Value: "v=DMARC1; p=reject; rua=mailto:postmaster@down.example.org"},
		{Name: "_imaps._tcp.down.example.org", Type: "SRV", Value: "0 1 993 mail.example.org."},
		{Name: "down.example.org", Type: "TXT", Value: "v=spf1 mx -all"},
		{Name: "down.example.org", Type: "MX", Value: "10 mail.example.org."},
	}
	if !reflect.DeepEqual(down.Left, want) {
		t.Errorf("left: %+v", down.Left)
	}
	if gone.ID != "f1" || gone.State != "failed" || gone.Reason != "The DNS provider refused the credentials (HTTP 403: Invalid access token)" {
		t.Errorf("failed: %+v", gone)
	}
	if got := removalsOf(nil, []taskJSON{task(t, seenPublish)}); len(got) != 0 {
		t.Errorf("a publish listed: %+v", got)
	}
}

// TestShortReason: the line shown for a removal is its first cause
// without the record sets it hit (they are listed beside it); other
// reasons keep their own words; nothing is longer than one short line.
func TestShortReason(t *testing.T) {
	for in, want := range map[string]string{
		"3 DNS records of x.example were left in the zone\nThe DNS provider has no zone for this domain (HTTP 404): x.example/MX\nNot tried after that: x.example/TXT": "The DNS provider has no zone for this domain (HTTP 404)",
		"1 DNS records of x.example were left in the zone\nLeft as it is (the name is outside the domain): x.example/TXT":                                              "Left as it is (the name is outside the domain)",
		"2 DNS records of x.example were left in the zone\nThe DNS provider failed: x.example/MX, x.example/TXT":                                                       "The DNS provider failed",
		"5 DNS records of x.example were left in the zone\nFailed to build DNS updater: DNS server with ID 7 not found":                                                "Failed to build DNS updater: DNS server with ID 7 not found",
		"The removal names no domain or no DNS provider account":                                                                                                       "The removal names no domain or no DNS provider account",
		"": "",
	} {
		if got := shortReason(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	long := "1 DNS records of x.example were left in the zone\nThe DNS provider refused the change (HTTP 400: " + strings.Repeat("é", 300) + "): x.example/TXT"
	if got := []rune(shortReason(long)); len(got) != maxReason || got[len(got)-1] != '…' {
		t.Errorf("long: %d runes", len(got))
	}
}

// TestRemovingThrough: a provider account is needed while a removal that
// has not given up names it; a failed one, a publish or another account's
// removal does not hold it.
func TestRemovingThrough(t *testing.T) {
	removal := task(t, seenRemoval)
	failed := removal
	failed.Status.Type = "Failed"
	publish := task(t, seenPublish)
	publish.DNSServerID = "jryf1uosaeqa"
	if !removingThrough([]taskJSON{publish, removal}, "jryf1uosaeqa") {
		t.Error("a waiting removal does not hold its account")
	}
	if removingThrough([]taskJSON{publish, failed}, "jryf1uosaeqa") || removingThrough([]taskJSON{removal}, "other") {
		t.Error("held by a failed removal or another account's")
	}
}

// TestRecordsOf: the server's list type (an object keyed by position)
// read back in its order; none is an empty list, not null.
func TestRecordsOf(t *testing.T) {
	list := map[string]publishedJSON{}
	for i, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"} {
		list[strconv.Itoa(i)] = publishedJSON{Name: n, Type: "TXT", Value: n}
	}
	got := recordsOf(list)
	names := ""
	for _, r := range got {
		names += r.Name
	}
	if names != "abcdefghijkl" {
		t.Errorf("order: %s", names)
	}
	if b, _ := json.Marshal(recordsOf(nil)); string(b) != "[]" {
		t.Errorf("none: %s", b)
	}
}

// TestConfirmed: a removal goes ahead only as the admin saw it. On a
// server that keeps the list, removing records needs the confirmation of
// exactly those records; one given for an earlier state (nothing
// published yet) is refused with the records as they are now. A removal
// that leaves everything needs none; a server without the list is never
// asked for one.
func TestConfirmed(t *testing.T) {
	mx := []HostedRecord{{Name: "example.org", Type: "MX", Value: "10 mail.example.org."}}
	untracked := domainDNS{Published: []HostedRecord{}}
	empty := domainDNS{Tracks: true, Published: []HostedRecord{}}
	removes := domainDNS{Tracks: true, Removes: true, Published: mx, Provider: "p"}
	left := domainDNS{Tracks: true, Published: mx}
	// The same records, to go through another provider account.
	elsewhere := domainDNS{Tracks: true, Removes: true, Published: mx, Provider: "q"}
	if untracked.confirmation() != "" || untracked.confirmed("") != nil || untracked.confirmed("anything") != nil {
		t.Error("a server without the list")
	}
	if empty.confirmation() == "" || removes.confirmation() == empty.confirmation() || removes.confirmation() == left.confirmation() {
		t.Error("confirmations do not tell the states apart")
	}
	if removes.confirmed(removes.confirmation()) != nil || left.confirmed("") != nil || left.confirmed(left.confirmation()) != nil {
		t.Error("a removal as shown was refused")
	}
	for name, err := range map[string]error{
		"none where records go":    removes.confirmed(""),
		"stale (empty when shown)": removes.confirmed(empty.confirmation()),
		"stale (left when shown)":  removes.confirmed(left.confirmation()),
		"another account":          removes.confirmed(elsewhere.confirmation()),
	} {
		f, ok := fault.As(err)
		if !ok || f.Code != "mail_dns_records_changed" || f.Status != 409 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if now, ok := f.Details.(HostedRecords); !ok || !now.RemovedWithDomain || now.Confirm != removes.confirmation() || len(now.Published) != 1 {
			t.Errorf("%s: details %+v", name, f.Details)
		}
	}
	if d := removes.auditDetails(); d["dns"] != "removed" || d["provider"] != "p" || len(d["records"].([]map[string]string)) != 1 {
		t.Errorf("audit: %v", d)
	}
	if d := left.auditDetails(); d["dns"] != "left" || d["provider"] != nil || untracked.auditDetails() != nil {
		t.Errorf("audit left: %v", d)
	}
}
