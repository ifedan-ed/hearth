package mailadmin

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAlarmNext: a trouble is told once when it has lasted, once when it
// has been gone for a while, and never while it only wavers; a server
// that does not answer says nothing about its other troubles.
func TestAlarmNext(t *testing.T) {
	start := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	st := alarmState{}
	at := func(min int, found map[string]string, blind bool) []news {
		t.Helper()
		next, tell := st.next(start.Add(time.Duration(min)*time.Minute), found, blind)
		// Kept as JSON between two looks.
		b, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		st = alarmState{}
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		return tell
	}
	down := map[string]string{troubleDown: "away"}
	silent := func(min int, found map[string]string, blind bool) {
		t.Helper()
		if n := at(min, found, blind); len(n) != 0 {
			t.Fatalf("minute %d told %v", min, n)
		}
	}
	// A restart: away for three minutes, nobody is told, not even that it
	// is over.
	silent(0, down, true)
	silent(3, down, true)
	silent(4, nil, false)
	// An outage, told once however long it lasts.
	silent(10, down, true)
	silent(13, down, true)
	if n := at(14, down, true); len(n) != 1 || n[0].over || n[0].text != "away" {
		t.Fatalf("not told: %v", n)
	}
	for m := 15; m < 60; m++ {
		silent(m, down, true)
	}
	// Back for a moment and away again: still the same outage.
	silent(60, nil, false)
	silent(61, down, true)
	silent(62, nil, false)
	if n := at(64, nil, false); len(n) != 1 || !n[0].over || n[0].text != "Hearth Mail answers again" {
		t.Fatalf("the end not told: %v", n)
	}
	silent(65, nil, false)
	if len(st.Seen) != 0 {
		t.Fatalf("still seen: %v", st.Seen)
	}

	// Mail that waits is told at once; the count may grow without another
	// message, and while the server is away nothing is known about it.
	if n := at(100, map[string]string{troubleWaiting: "3 wait"}, false); len(n) != 1 {
		t.Fatalf("waiting: %v", n)
	}
	silent(101, map[string]string{troubleWaiting: "5 wait"}, false)
	if st.Seen[troubleWaiting].Text != "5 wait" {
		t.Fatalf("the words did not follow: %v", st.Seen)
	}
	silent(102, down, true)
	silent(120, map[string]string{troubleWaiting: "5 wait"}, false)
	silent(121, nil, false)
	if n := at(131, nil, false); len(n) != 1 || !n[0].over {
		t.Fatalf("waiting over: %v", n)
	}
}

// TestUsual: a quiet server's number does not move (nothing to write each
// minute), a busy one's follows in a day.
func TestUsual(t *testing.T) {
	if usual(0, 1) != 0 {
		t.Fatal("one message moved it")
	}
	n := 0.0
	for range 24 * 60 {
		n = usual(n, 200)
	}
	if n < 150 || n > 200 {
		t.Fatalf("after a day of 200: %v", n)
	}
}

// TestWaitingOf: a queued message as the server answers it.
func TestWaitingOf(t *testing.T) {
	var q queuedJSON
	if err := json.Unmarshal([]byte(`{"id":"abc","createdAt":"2026-12-26T05:00:00Z","nextRetry":"2026-12-26T09:00:00Z","returnPath":"ann@example.org",
		"size":1200,"flags":{"authenticated":true},"recipients":{
		"ok@there.example":{"retryCount":0,"retryDue":"2026-12-26T05:00:00Z","expires":{"@type":"Ttl","expiresAt":"2026-12-29T05:00:00Z"},
			"status":{"@type":"Completed","responseHostname":"mx.there.example","responseCode":250,"responseEnhanced":"2.0.0","responseMessage":"queued"}},
		"bob@late.example":{"retryCount":6,"retryDue":"2026-12-26T09:00:00Z","expires":{"@type":"Ttl","expiresAt":"2026-12-29T05:00:00Z"},
			"status":{"@type":"TemporaryFailure","errorType":"unexpectedResponse","responseHostname":"mx.late.example","responseCode":451,"responseEnhanced":"4.7.1","responseMessage":"4.7.1 Try later"}},
		"cat@gone.example":{"retryCount":6,"retryDue":"2026-12-26T09:00:00Z","expires":{"@type":"Attempts","expiresAttempts":3},
			"status":{"@type":"TemporaryFailure","errorType":"connectionError","errorMessage":"Connection timed out"}}}}`), &q); err != nil {
		t.Fatal(err)
	}
	m := waitingOf(q)
	if m.From != "ann@example.org" || len(m.Recipients) != 3 || m.Recipients[0].Address != "bob@late.example" || m.Recipients[2].State != "delivered" {
		t.Fatalf("%+v", m)
	}
	if r := m.Recipients[0].Reason; r != "451 4.7.1 Try later" {
		t.Fatalf("reason %q", r)
	}
	if r := m.Recipients[1]; r.Reason != "Connection timed out" || r.GivesUp != nil || r.NextTry == nil {
		t.Fatalf("%+v", r)
	}
	at := func(clock string) time.Time {
		x, err := time.Parse(time.RFC3339, "2026-12-26T"+clock+":00Z")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	if m.late(at("06:59")) || !m.late(at("07:00")) {
		t.Fatal("two hours are too long, less is not")
	}
	// A report of the server's own is nobody's trouble, nor is a message
	// meant to go out later.
	q.Flags = map[string]bool{"report": true}
	if waitingOf(q).late(at("12:00")) {
		t.Fatal("a report counted")
	}
	q.Flags = nil
	for a, r := range q.Recipients {
		r.RetryCount = 0
		q.Recipients[a] = r
	}
	if waitingOf(q).late(at("12:00")) {
		t.Fatal("a message for later counted")
	}
}

func TestNetwork(t *testing.T) {
	for in, want := range map[string]string{" 192.0.2.7 ": "192.0.2.7", "192.0.2.7/24": "192.0.2.0/24", "2001:DB8::1": "2001:db8::1", "::ffff:192.0.2.1": "192.0.2.1",
		"0.0.0.0/0": "", "::/0": "", "example.org": "", "": "", "fe80::1%eth0": ""} {
		if got, _ := network(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestQueueObjectID: ids as the server writes them ("singleton" is one of
// its own, 20080258862541).
func TestQueueObjectID(t *testing.T) {
	for in, want := range map[string]string{"0": "a", "1": "b", "31": "3", "32": "ba", "20080258862541": "singleton", "x": ""} {
		if got := queueObjectID(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
		if n, ok := idNumber(want); ok != (want != "") || (ok && strconv.FormatUint(n, 10) != in) {
			t.Errorf("%s back: %d, want %s", want, n, in)
		}
	}
	if _, ok := idNumber("no id!"); ok {
		t.Error("read an id where there is none")
	}
}

func TestAsked(t *testing.T) {
	for in, want := range map[string]string{" Ann@Example.org ": "ann@example.org", "example.org": "example.org", "@example.org": "example.org", "<a@b.org>": "a@b.org", "ann": "", "a b.org": ""} {
		if got, _ := asked(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if !names("example.org", "Ann@Example.org") || names("example.org", "ann@sub-example.org") || names("ann@example.org", "xann@example.org") {
		t.Error("names")
	}
}

// cause is an error inside an event, as the server records it.
type cause string

// trace is one of the server's records: its events, each a name followed
// by keys and values.
func trace(t *testing.T, id string, events ...[]any) traceJSON {
	t.Helper()
	text := func(s string) map[string]any { return map[string]any{"@type": "String", "value": s} }
	out := map[string]any{}
	for i, e := range events {
		pairs := map[string]any{}
		for j := 1; j+1 < len(e); j += 2 {
			var v map[string]any
			switch x := e[j+1].(type) {
			case []string:
				items := map[string]any{}
				for k, s := range x {
					items[strconv.Itoa(k)] = text(s)
				}
				v = map[string]any{"@type": "List", "value": items}
			case int:
				v = map[string]any{"@type": "UnsignedInt", "value": x}
			case cause:
				v = map[string]any{"@type": "Event", "event": "smtp.error", "value": map[string]any{"0": map[string]any{"key": "details", "value": text(string(x))}}}
			case string:
				v = text(x)
			}
			pairs[strconv.Itoa((j-1)/2)] = map[string]any{"key": e[j], "value": v}
		}
		out[strconv.Itoa(i)] = map[string]any{"event": e[0], "timestamp": time.Date(2026, 12, 26, 9, 0, i, 0, time.UTC).Format(time.RFC3339), "keyValues": pairs}
	}
	b, err := json.Marshal(map[string]any{"id": id, "events": out})
	if err != nil {
		t.Fatal(err)
	}
	var tr traceJSON
	if err := json.Unmarshal(b, &tr); err != nil {
		t.Fatal(err)
	}
	return tr
}

// TestTracksOf: the server's records of sessions and deliveries become
// one entry a message, with how it ended for each address, and nothing of
// its subject.
func TestTracksOf(t *testing.T) {
	list := tracksOf([]traceJSON{
		trace(t, "s1", []any{"smtp.connection-start"}, []any{"auth.success"}, []any{"smtp.mail-from", "from", "ann@example.org"},
			[]any{"smtp.rcpt-to", "to", "bob@there.example"}, []any{"smtp.mailbox-does-not-exist", "to", "nobody@example.org"},
			[]any{"smtp.rcpt-to", "to", "cat@example.org"},
			[]any{"queue.authenticated-message-queued", "queueId", 77, "from", "ann@example.org", "to", []string{"bob@there.example", "cat@example.org"}},
			[]any{"queue.message-subject", "subject", "Secret plans"}, []any{"smtp.connection-end"}),
		trace(t, "d1", []any{"delivery.attempt-start", "queueId", 77, "from", "ann@example.org", "to", []string{"bob@there.example", "cat@example.org"}},
			[]any{"message-ingest.spam", "accountId", 4},
			[]any{"delivery.connect-error", "domain", "there.example", "hostname", "mx1.there.example", "causedBy", cause("Connection refused")},
			[]any{"delivery.rcpt-to-rejected", "hostname", "mx2.there.example", "to", "bob@there.example", "code", 550, "details", "5.1.1 No such user"},
			[]any{"delivery.dsn-success", "to", "cat@example.org", "hostname", "localhost", "code", 250, "details", "OK"},
			[]any{"delivery.dsn-perm-fail", "to", "bob@there.example", "hostname", "mx2.there.example", "details", "550 5.1.1 No such user"},
			[]any{"delivery.attempt-end"}),
		trace(t, "s2", []any{"smtp.connection-start"}, []any{"smtp.mail-from", "from", "spam@bad.example"}, []any{"smtp.rcpt-to", "to", "ann@example.org"},
			[]any{"spam.classify", "result", "reject"}, []any{"smtp.mail-from", "from", "spam@bad.example"},
			[]any{"smtp.mailbox-does-not-exist", "to", "zed@example.org"}, []any{"smtp.connection-end"}),
	})
	if len(list) != 3 {
		t.Fatalf("%d messages", len(list))
	}
	m := list[0]
	if m.From != "ann@example.org" || m.queueID != "77" || len(m.Recipients) != 3 {
		t.Fatalf("%+v", m.MailTrack)
	}
	want := map[string]TrackRecipient{
		"bob@there.example":  {Address: "bob@there.example", Result: "refused", Server: "mx2.there.example", Answer: "550 5.1.1 No such user"},
		"cat@example.org":    {Address: "cat@example.org", Result: "spam"},
		"nobody@example.org": {Address: "nobody@example.org", Result: "refused", Answer: "No such mailbox"},
	}
	for _, r := range m.Recipients {
		if r != want[r.Address] {
			t.Errorf("%+v, want %+v", r, want[r.Address])
		}
	}
	tries := []TrackStep{}
	for _, s := range m.Steps {
		if s.What == "tried" {
			tries = append(tries, s)
		}
	}
	if len(tries) != 2 || tries[0].Server != "mx1.there.example" || tries[0].Answer != "Connection refused" || tries[1].Answer != "550 5.1.1 No such user" {
		t.Fatalf("tries: %+v", tries)
	}
	if r := list[1].Recipients; len(r) != 1 || r[0].Result != "refused" || r[0].Answer != "Refused as spam" {
		t.Fatalf("spam: %+v", r)
	}
	if r := list[2].Recipients; len(r) != 1 || r[0].Address != "zed@example.org" || r[0].Answer != "No such mailbox" {
		t.Fatalf("unknown: %+v", r)
	}
	if b, err := json.Marshal(m.MailTrack); err != nil || strings.Contains(string(b), "Secret") {
		t.Fatal("the subject came along")
	}
}

// TestTracksTurnedAwayAtMailFrom: mail refused before it named a recipient
// is found by its sender, with the reason.
func TestTracksTurnedAwayAtMailFrom(t *testing.T) {
	list := tracksOf([]traceJSON{trace(t, "s1", []any{"smtp.connection-start"},
		[]any{"smtp.mail-from-not-allowed", "from", "bad@there.example"}, []any{"smtp.connection-end"})})
	if len(list) != 1 || list[0].From != "bad@there.example" || len(list[0].Recipients) != 0 || len(list[0].Steps) != 1 ||
		list[0].Steps[0].What != "refused" || list[0].Steps[0].Answer != "This sender is not allowed" {
		t.Fatalf("%+v", list)
	}
}

// TestCertUntil: the latest certificate for a name counts, a wildcard
// covers one level.
func TestCertUntil(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2027, 1, d, 0, 0, 0, 0, time.UTC) }
	certs := []certJSON{{Names: map[string]bool{"mail.example.org": true}, Until: day(1)}, {Names: map[string]bool{"mail.example.org": true}, Until: day(9)},
		{Names: map[string]bool{"*.example.net": true}, Until: day(5)}}
	if u, ok := certUntil(certs, "mail.example.org"); !ok || !u.Equal(day(9)) {
		t.Fatal(u, ok)
	}
	if u, ok := certUntil(certs, "mx.example.net"); !ok || !u.Equal(day(5)) {
		t.Fatal(u, ok)
	}
	if _, ok := certUntil(certs, "a.mx.example.net"); ok {
		t.Fatal("two levels under a wildcard")
	}
}

// TestCheckVerdicts: the points judged from the server's own report.
func TestCheckVerdicts(t *testing.T) {
	var rep reportJSON
	if err := json.Unmarshal([]byte(`{"checkedAt":"2026-12-26T09:00:00Z","addresses":[{"ip":"192.0.2.10","ehlo":"mail.example.org","ptr":["mail.example.org."],
		"forwardConfirmed":true,"ehloMatches":true,"ptrError":null,"listings":[{"list":"Spamhaus ZEN","state":"listed","code":"127.0.0.2","meaning":"SBL: a known spam source"},
		{"list":"SpamCop","state":"clean"},{"list":"Barracuda","state":"refused"}]}],
		"domains":[{"domain":"example.org","spf":[{"ip":"192.0.2.10","result":"softFail"}],"mtaSts":{"recordId":"1","fetched":false,"error":"no answer","mxNotCovered":[]},"listings":[]}],
		"certificates":[{"name":"mail.example.org","covered":true}]}`), &rep); err != nil {
		t.Fatal(err)
	}
	ck := &checker{domain: "example.org", report: &rep, lookups: map[string]string{"Spamhaus ZEN": "https://check.spamhaus.org/"},
		want:  []HostedRecord{{Name: "example.org", Type: "TXT", Value: "v=spf1 mx -all"}},
		certs: []certJSON{{Names: map[string]bool{"mail.example.org": true}, Until: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}}}
	if p := ck.spf([]string{"v=spf1 -all"}, nil); p.Verdict != "bad" || len(p.Set) != 1 || p.Set[0].Value != "v=spf1 mx -all" {
		t.Errorf("spf: %+v", p)
	}
	if p := ck.spf([]string{"v=spf1 a", "v=spf1 b"}, nil); p.Verdict != "bad" {
		t.Errorf("two spf: %+v", p)
	}
	if p := ck.reverse(); p.Verdict != "ok" {
		t.Errorf("reverse: %+v", p)
	}
	rep.Addresses[0].PTR = nil
	if p := ck.reverse(); p.Verdict != "bad" || p.Set[0] != (HostedRecord{Name: "192.0.2.10", Type: "PTR", Value: "mail.example.org"}) {
		t.Errorf("no reverse: %+v", p)
	}
	if p := ck.blocklists(); p.Verdict != "bad" || len(p.Lists) != 1 || p.Lists[0].Lookup == "" || p.Lists[0].What != "192.0.2.10" {
		t.Errorf("lists: %+v", p)
	}
	rep.Addresses[0].Lists = rep.Addresses[0].Lists[1:]
	if p := ck.blocklists(); p.Verdict != "ok" || p.Text != "On none. No answer from Barracuda" {
		t.Errorf("clean: %+v", p)
	}
	for now, want := range map[string]string{"2026-12-01": "ok", "2026-12-26": "warn", "2027-01-02": "bad"} {
		at, _ := time.Parse(time.DateOnly, now)
		if p := ck.certificate(at); p.Verdict != want {
			t.Errorf("certificate on %s: %+v", now, p)
		}
	}
	if p := ck.mtaSTS(t.Context()); p.Verdict != "bad" {
		t.Errorf("mta-sts: %+v", p)
	}
	if tag("v=DKIM1; k=rsa; p=AB CD", "p") != "ABCD" || tag("v=DMARC1;p=reject", "p") != "reject" || tag("x", "p") != "" {
		t.Error("tag")
	}
}
