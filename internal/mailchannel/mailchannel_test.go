package mailchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hearth/internal/mailapp"
	"hearth/internal/pim"
)

// The door itself, on stand-ins for the mail app and calendars: the key,
// the paths and methods, the parameters and the JSON of the contract
// (docs/mail-integration.md, section 2). The rules behind it are tested
// on a real database in internal/httpapi (mailchannel_test.go).

const testKey = "0123456789abcdef0123456789abcdef"

// fakeMail knows one mailbox, ada@corp.example.
type fakeMail struct {
	err      error
	askedQ   string
	askedLim int
	// members: SearchPeople answers this many members (ids 100 on)
	// instead of its two.
	members int
}

func (f *fakeMail) MailboxOwner(_ context.Context, address string) (mailapp.User, string, bool, error) {
	if f.err != nil {
		return mailapp.User{}, "", false, f.err
	}
	if strings.EqualFold(address, "ada@corp.example") {
		return mailapp.User{ID: 1, Username: "ada"}, "ada@corp.example", true, nil
	}
	return mailapp.User{}, "", false, nil
}

func (f *fakeMail) SigninOwner(ctx context.Context, address string) (mailapp.SigninOwner, error) {
	u, mailbox, ok, err := f.MailboxOwner(ctx, address)
	if err != nil || !ok {
		return mailapp.SigninOwner{}, err
	}
	return mailapp.SigninOwner{UserID: u.ID, MailboxID: 7, Address: mailbox}, nil
}

func (f *fakeMail) KnownAddresses(_ context.Context, _ mailapp.User, emails []string) ([]string, error) {
	out := []string{}
	for _, e := range emails {
		if strings.EqualFold(e, "Friend@Example.org") {
			out = append(out, strings.ToLower(e))
		}
	}
	return out, nil
}

func (f *fakeMail) SearchPeople(_ context.Context, _ mailapp.User, q string, limit int) ([]mailapp.PersonHit, error) {
	f.askedQ, f.askedLim = q, limit
	if f.members > 0 {
		var out []mailapp.PersonHit
		for i := range f.members {
			out = append(out, mailapp.PersonHit{Name: "Member", Email: "m" + strconv.Itoa(i) + "@corp.example", Kind: mailapp.KindPerson, UserID: int64(100 + i)})
		}
		return out, nil
	}
	return []mailapp.PersonHit{
		{Name: "Bob Builder", Email: "Bob@corp.example", Kind: mailapp.KindPerson, UserID: 2},
		{Name: "Bo Friend", Email: "bo@example.org", Kind: mailapp.KindContact},
	}, nil
}

type fakeCalendars struct{}

func (fakeCalendars) UserByID(_ context.Context, id int64) (pim.User, error) {
	return pim.User{ID: id}, nil
}

func (fakeCalendars) FreeBusy(_ context.Context, owner pim.User, from, _ time.Time) ([]pim.Busy, error) {
	if owner.ID != 2 {
		return nil, errors.New("asked for the wrong person")
	}
	// In another zone: the answer must be UTC.
	z := time.FixedZone("x", 3600)
	return []pim.Busy{{Start: from.Add(time.Hour).In(z), End: from.Add(2 * time.Hour).In(z), Type: "BUSY"}}, nil
}

type result struct {
	status int
	header http.Header
	body   map[string]any
	raw    string
}

func call(t *testing.T, h http.Handler, method, target, key string) result {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := result{status: w.Code, header: w.Header(), raw: w.Body.String()}
	if err := json.Unmarshal(w.Body.Bytes(), &out.body); err != nil {
		t.Fatalf("%s %s: the answer is not JSON: %q", method, target, out.raw)
	}
	return out
}

func newTest() (http.Handler, *fakeMail, *bytes.Buffer) {
	var logs bytes.Buffer
	m := &fakeMail{}
	h := New(Deps{Key: testKey, Mail: m, Calendars: fakeCalendars{}, Signin: &fakeSignin{}, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	return h, m, &logs
}

func TestKeyIsRequiredEverywhere(t *testing.T) {
	// A clock a minute on at every request, so each refusal is logged
	// (TestRefusalsLoggedAtAPace holds the pace).
	var logs bytes.Buffer
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	h := newServer(Deps{Key: testKey, Mail: &fakeMail{}, Calendars: fakeCalendars{}, Log: slog.New(slog.NewTextHandler(&logs, nil))},
		func() time.Time { at = at.Add(time.Minute); return at }).mux()
	for _, target := range []string{Prefix + "contacts/known?account=ada@corp.example&emails=a@b.c", Prefix + "people?account=ada@corp.example&q=b", Prefix + "auth", Prefix + "nothing", "/", "/healthz"} {
		for name, key := range map[string]string{"none": "", "wrong": "0123456789abcdef0123456789abcdeX", "a prefix": testKey[:31], "longer": testKey + "0"} {
			logs.Reset()
			r := call(t, h, "GET", target, key)
			if r.status != 401 || r.body["error"] != "unauthorized" {
				t.Fatalf("%s with %s key: %d %s", target, name, r.status, r.raw)
			}
			line := logs.String()
			if !strings.Contains(line, "without the key") || !strings.Contains(line, "remote=") {
				t.Fatalf("%s with %s key: no log line naming the caller: %q", target, name, line)
			}
			if key != "" && strings.Contains(line, key) {
				t.Fatalf("the key that was sent is in the log: %q", line)
			}
		}
	}
	// Not Bearer: refused as well.
	r := httptest.NewRequest("GET", Prefix+"people?account=ada@corp.example", nil)
	r.Header.Set("Authorization", "Basic "+testKey)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("a Basic header: %d", w.Code)
	}
}

func TestPathsAndMethods(t *testing.T) {
	h, _, _ := newTest()
	for _, target := range []string{Prefix + "nothing", Prefix, "/", "/healthz", "/api/v1/boot", Prefix + "events", Prefix + "auth/x"} {
		if r := call(t, h, "GET", target, testKey); r.status != 404 || r.body["error"] != "not_found" {
			t.Fatalf("%s: %d %s", target, r.status, r.raw)
		}
	}
	for target, only := range map[string]string{Prefix + "contacts/known": "GET", Prefix + "people": "GET", Prefix + "auth": "POST"} {
		other := map[string]string{"GET": "POST", "POST": "GET"}[only]
		r := call(t, h, other, target, testKey)
		if r.status != 405 || r.body["error"] != "method_not_allowed" || r.header.Get("Allow") != only {
			t.Fatalf("%s %s: %d %s", other, target, r.status, r.raw)
		}
	}
}

func TestKnown(t *testing.T) {
	h, m, _ := newTest()
	r := call(t, h, "GET", Prefix+"contacts/known?account=Ada@Corp.example&emails=Friend@Example.org,%20stranger@example.org", testKey)
	if r.status != 200 || r.raw != `{"known":["friend@example.org"]}`+"\n" || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") {
		t.Fatalf("%d %q %v", r.status, r.raw, r.header)
	}
	// A mailbox Hearth does not know: the empty answer, as a list.
	if r := call(t, h, "GET", Prefix+"contacts/known?account=who@elsewhere.example&emails=friend@example.org", testKey); r.status != 200 || r.raw != `{"known":[]}`+"\n" {
		t.Fatalf("unknown account: %d %q", r.status, r.raw)
	}
	for name, q := range map[string]string{"no account": "emails=a@b.c", "no addresses": "account=ada@corp.example", "blank addresses": "account=ada@corp.example&emails=,%20,"} {
		if r := call(t, h, "GET", Prefix+"contacts/known?"+q, testKey); r.status != 400 || r.body["error"] != "bad_request" {
			t.Fatalf("%s: %d %s", name, r.status, r.raw)
		}
	}
	fifty := strings.TrimSuffix(strings.Repeat("a@b.c,", 50), ",")
	if r := call(t, h, "GET", Prefix+"contacts/known?account=ada@corp.example&emails="+fifty, testKey); r.status != 200 {
		t.Fatalf("50 addresses: %d %s", r.status, r.raw)
	}
	if r := call(t, h, "GET", Prefix+"contacts/known?account=ada@corp.example&emails="+fifty+",x@y.z", testKey); r.status != 400 || r.body["error"] != "too_many_addresses" {
		t.Fatalf("51 addresses: %d %s", r.status, r.raw)
	}
	// Hearth's own failure is "internal", with nothing of the error.
	m.err = errors.New("the database is away: secret detail")
	if r := call(t, h, "GET", Prefix+"contacts/known?account=ada@corp.example&emails=a@b.c", testKey); r.status != 500 || r.raw != `{"error":"internal"}`+"\n" {
		t.Fatalf("failure: %d %q", r.status, r.raw)
	}
}

func TestPeople(t *testing.T) {
	h, m, _ := newTest()
	r := call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=bo", testKey)
	want := `{"people":[{"name":"Bob Builder","email":"bob@corp.example","kind":"person","photo":""},{"name":"Bo Friend","email":"bo@example.org","kind":"contact","photo":""}]}` + "\n"
	if r.status != 200 || r.raw != want {
		t.Fatalf("%d %q", r.status, r.raw)
	}
	if m.askedQ != "bo" || m.askedLim != 20 {
		t.Fatalf("asked %q, limit %d; want the default 20", m.askedQ, m.askedLim)
	}
	call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=bo&limit=7", testKey)
	if m.askedLim != 7 {
		t.Fatalf("limit=7 asked %d", m.askedLim)
	}
	call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=bo&limit=5000", testKey)
	if m.askedLim != 100 {
		t.Fatalf("limit=5000 asked %d; want the most, 100", m.askedLim)
	}
	for _, bad := range []string{"0", "-1", "many"} {
		if r := call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=bo&limit="+bad, testKey); r.status != 400 || r.body["error"] != "bad_limit" {
			t.Fatalf("limit=%s: %d %s", bad, r.status, r.raw)
		}
	}
	if r := call(t, h, "GET", Prefix+"people?q=bo", testKey); r.status != 400 {
		t.Fatalf("no account: %d", r.status)
	}
	if r := call(t, h, "GET", Prefix+"people?account=who@elsewhere.example&q=bo", testKey); r.status != 200 || r.raw != `{"people":[]}`+"\n" {
		t.Fatalf("unknown account: %d %q", r.status, r.raw)
	}

	// Busy times: for the member only, in UTC; the contact has none.
	r = call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=bo&availability=2027-01-15T08:00:00Z,2027-01-15T18:00:00Z", testKey)
	people, _ := r.body["people"].([]any)
	if r.status != 200 || len(people) != 2 {
		t.Fatalf("%d %q", r.status, r.raw)
	}
	busy, _ := people[0].(map[string]any)["busy"].([]any)
	if len(busy) != 1 || busy[0].(map[string]any)["start"] != "2027-01-15T09:00:00Z" || busy[0].(map[string]any)["end"] != "2027-01-15T10:00:00Z" || len(busy[0].(map[string]any)) != 2 {
		t.Fatalf("the member's busy times: %v", people[0])
	}
	if _, has := people[1].(map[string]any)["busy"]; has {
		t.Fatalf("a contact was given busy times: %v", people[1])
	}
	for name, a := range map[string]string{"one time": "2027-01-15T08:00:00Z", "not a time": "today,tomorrow", "backwards": "2027-01-15T18:00:00Z,2027-01-15T08:00:00Z",
		"too long": "2027-01-01T00:00:00Z,2027-06-01T00:00:00Z", "empty": ""} {
		if r := call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=bo&availability="+a, testKey); r.status != 400 || r.body["error"] != "bad_availability" {
			t.Fatalf("availability %s: %d %s", name, r.status, r.raw)
		}
	}
}

// TestRefusalsLoggedAtAPace: requests without the key from one address
// are logged once a minute at most, the next line saying how many were
// held back; another address is logged at once.
func TestRefusalsLoggedAtAPace(t *testing.T) {
	var logs bytes.Buffer
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	s := newServer(Deps{Key: testKey, Mail: &fakeMail{}, Calendars: fakeCalendars{}, Log: slog.New(slog.NewTextHandler(&logs, nil))},
		func() time.Time { return at })
	h := s.mux()
	knock := func(from string) {
		r := httptest.NewRequest("GET", Prefix+"people?account=ada@corp.example", nil)
		r.RemoteAddr = from
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("a request without the key: %d", w.Code)
		}
	}
	lines := func() []string { return strings.Split(strings.TrimSpace(logs.String()), "\n") }
	for i := range 500 {
		knock("198.51.100.7:" + strconv.Itoa(40000+i))
		at = at.Add(100 * time.Millisecond)
	}
	// 500 knocks over 50 seconds: one line.
	if got := lines(); len(got) != 1 || !strings.Contains(got[0], "heldBack=0") {
		t.Fatalf("500 refusals within a minute logged %d lines: %q", len(got), got)
	}
	knock("203.0.113.9:1234")
	if got := lines(); len(got) != 2 || !strings.Contains(got[1], "remote=203.0.113.9:1234") {
		t.Fatalf("another address was not logged at once: %q", got)
	}
	at = at.Add(11 * time.Second)
	knock("198.51.100.7:50000")
	if got := lines(); len(got) != 3 || !strings.Contains(got[2], "heldBack=499") {
		t.Fatalf("a minute on, the line does not count the 499 held back: %q", got)
	}
}

// TestNewRefusesAnEmptyKey: every caller would match an empty key.
func TestNewRefusesAnEmptyKey(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New served a channel without a key")
		}
	}()
	New(Deps{Key: " ", Mail: &fakeMail{}, Calendars: fakeCalendars{}, Log: slog.Default()})
}

// countingCalendars counts busy-time reads and notes whether each ran
// under the answer's deadline.
type countingCalendars struct {
	reads        int
	lateDeadline bool
}

func (c *countingCalendars) UserByID(_ context.Context, id int64) (pim.User, error) {
	return pim.User{ID: id}, nil
}

func (c *countingCalendars) FreeBusy(ctx context.Context, _ pim.User, _, _ time.Time) ([]pim.Busy, error) {
	c.reads++
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > peopleDeadline {
		c.lateDeadline = true
	}
	return nil, nil
}

// TestPeopleBusyBounded: busy times for the first 20 members found only
// (the rest come without, as not known), each read under the answer's
// two-second deadline.
func TestPeopleBusyBounded(t *testing.T) {
	cals := &countingCalendars{}
	h := New(Deps{Key: testKey, Mail: &fakeMail{members: 100}, Calendars: cals, Log: slog.Default()})
	r := call(t, h, "GET", Prefix+"people?account=ada@corp.example&q=m&limit=100&availability=2027-01-15T08:00:00Z,2027-01-15T18:00:00Z", testKey)
	people, _ := r.body["people"].([]any)
	if r.status != 200 || len(people) != 100 {
		t.Fatalf("%d, %d people", r.status, len(people))
	}
	with := 0
	for i, p := range people {
		if _, has := p.(map[string]any)["busy"]; has {
			with++
			if i >= maxBusyPeople {
				t.Fatalf("person %d has busy times; only the first %d may", i, maxBusyPeople)
			}
		}
	}
	if with != maxBusyPeople || cals.reads != maxBusyPeople {
		t.Fatalf("%d people with busy times, %d calendar reads; want %d each", with, cals.reads, maxBusyPeople)
	}
	if cals.lateDeadline {
		t.Fatal("busy times were read without the answer's deadline")
	}
}
