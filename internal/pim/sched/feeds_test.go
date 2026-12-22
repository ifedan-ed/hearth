package sched_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"hearth/internal/pim"
	"hearth/internal/pim/sched"
)

func feedText(events ...string) string {
	s := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//feed//EN\r\nMETHOD:PUBLISH\r\nX-WR-CALNAME:Holidays\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Europe/Berlin\r\nBEGIN:STANDARD\r\nDTSTART:19701025T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n"
	for _, e := range events {
		s += e
	}
	return s + "END:VCALENDAR\r\n"
}

func holiday(uid, date, name string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;VALUE=DATE:" + date + "\r\nSUMMARY:" + name + "\r\nEND:VEVENT\r\n"
}

// A subscription fetches the feed into a read-only calendar, follows its
// changes (sync token and all), and records a failure instead of losing
// what it had.
func TestSubscriptionRefresh(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	var mu sync.Mutex
	body, status := feedText(holiday("h1", "20261225", "Christmas"), holiday("h2", "20261226", "Boxing Day")), 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer srv.Close()
	sub, err := e.p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindSubscription, Name: "Holidays",
		SourceURL: "webcal://" + strings.TrimPrefix(srv.URL, "http://") + "/h.ics"})
	if err != nil {
		t.Fatal(err)
	}
	// webcal tries https first; this server is plain http, so the second try reads it.
	if err := e.s.RefreshDue(e.ctx); err != nil {
		t.Fatal(err)
	}
	sub, _ = e.p.Collection(e.ctx, ada, sub.ID)
	objs, _ := e.p.Objects(e.ctx, ada, sub)
	if len(objs) != 2 || sub.RefreshErr != "" || sub.RefreshedAt == nil {
		t.Fatalf("%d objects, error %q", len(objs), sub.RefreshErr)
	}
	tok := sub.SyncToken
	mu.Lock()
	body = feedText(holiday("h1", "20261225", "Christmas Day"))
	mu.Unlock()
	if err := e.s.Refresh(e.ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	sub, _ = e.p.Collection(e.ctx, ada, sub.ID)
	ch, _, err := e.p.Changes(e.ctx, ada, sub, tok)
	if err != nil || len(ch) != 2 {
		t.Fatalf("changes %v %v", ch, err)
	}
	objs, _ = e.p.Objects(e.ctx, ada, sub)
	if len(objs) != 1 || !strings.Contains(objs[0].Data, "Christmas Day") || strings.Contains(objs[0].Data, "METHOD") {
		t.Fatalf("%+v", objs)
	}
	// Unchanged feed: nothing written.
	tok = sub.SyncToken
	e.s.Refresh(e.ctx, sub.ID)
	if sub, _ = e.p.Collection(e.ctx, ada, sub.ID); sub.SyncToken != tok {
		t.Fatal("an unchanged feed moved the sync token")
	}
	mu.Lock()
	status = 500
	mu.Unlock()
	if err := e.s.Refresh(e.ctx, sub.ID); err == nil {
		t.Fatal("a failing feed refreshed")
	}
	sub, _ = e.p.Collection(e.ctx, ada, sub.ID)
	if objs, _ := e.p.Objects(e.ctx, ada, sub); len(objs) != 1 || !strings.Contains(sub.RefreshErr, "500") {
		t.Fatalf("after a failure: %d objects, %q", len(objs), sub.RefreshErr)
	}
}

// Without the test switch, a subscription cannot reach this machine.
func TestSubscriptionGuard(t *testing.T) {
	e := newEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, feedText()) }))
	defer srv.Close()
	ada := e.user("ada")
	p := e.p
	s := sched.New(sched.Deps{Pool: e.pool, PIM: pim.New(pim.Deps{Pool: e.pool, Log: slog.Default()}), Jobs: e.jobs, Log: slog.Default(), MasterKey: []byte("k")})
	sub, err := p.CreateCollection(e.ctx, ada, pim.NewCollection{Kind: pim.KindSubscription, Name: "Inside", SourceURL: srv.URL + "/x.ics"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Refresh(e.ctx, sub.ID)
	if err == nil || !strings.Contains(err.Error(), "private address") {
		t.Fatalf("a loopback feed: %v", err)
	}
}

// A published calendar: the feed leaves out private events, attendees
// and alarms, hides confidential details, and answers 304 when unchanged;
// the page lists what is coming.
func TestPublished(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	cal := e.personal(ada)
	put := func(uri, extra, summary string) {
		data := "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:" + uri + "\nDTSTAMP:20260101T000000Z\nDTSTART:20991201T090000Z\nDURATION:PT1H\nSUMMARY:" + summary +
			"\nLOCATION:Room 4\n" + extra + "END:VEVENT\nEND:VCALENDAR\n"
		if err := e.put(ada, cal, uri+".ics", data); err != nil {
			t.Fatal(err)
		}
	}
	put("open", "BEGIN:VALARM\nACTION:DISPLAY\nTRIGGER:-PT5M\nEND:VALARM\n", "Open day")
	put("secret", "CLASS:PRIVATE\n", "Doctor")
	put("conf", "CLASS:CONFIDENTIAL\nX-HEARTH-TALK-MEETING:meeting-token\nX-ALT-DESC;FMTTYPE=text/html:<p>With Sam</p>\nCONFERENCE;VALUE=URI:https://meet.example/abc\nRRULE:FREQ=YEARLY;COUNT=2\n", "Interview")
	tok, err := e.p.Publish(e.ctx, ada, cal.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e.mux)
	defer srv.Close()
	res, err := http.Get(srv.URL + "/p/calendar/" + tok + ".ics")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	feed := string(b)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/calendar") || !strings.Contains(feed, "Open day") ||
		strings.Contains(feed, "Doctor") || strings.Contains(feed, "Interview") || !strings.Contains(feed, "SUMMARY:Busy") ||
		strings.Contains(feed, "VALARM") || strings.Contains(feed, "ORGANIZER") {
		t.Fatalf("%d\n%s", res.StatusCode, feed)
	}
	// A confidential event is its time and nothing else, whatever a
	// calendar app wrote beside the usual fields.
	for _, x := range []string{"meeting-token", "With Sam", "meet.example"} {
		if strings.Contains(feed, x) {
			t.Errorf("the feed tells %q of a confidential event", x)
		}
	}
	if !strings.Contains(feed, "RRULE:FREQ=YEARLY;COUNT=2") {
		t.Error("the confidential event no longer repeats")
	}
	if _, err := pim.ParseICS(b); err != nil {
		t.Fatalf("feed does not parse: %v", err)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/p/calendar/"+tok+".ics", nil)
	req.Header.Set("If-None-Match", res.Header.Get("ETag"))
	if res2, _ := http.DefaultClient.Do(req); res2.StatusCode != 304 {
		t.Fatalf("unchanged feed %d", res2.StatusCode)
	}
	if res, _ := http.Get(srv.URL + "/p/calendar/nope.ics"); res.StatusCode != 404 {
		t.Fatalf("unknown token %d", res.StatusCode)
	}
	res, _ = http.Get(srv.URL + "/p/calendar/" + tok)
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(page), "webcal://") || strings.Contains(string(page), "Doctor") {
		t.Fatalf("page %d\n%s", res.StatusCode, page)
	}
	// Unpublished: gone.
	e.p.Publish(e.ctx, ada, cal.ID, false)
	if res, _ := http.Get(srv.URL + "/p/calendar/" + tok + ".ics"); res.StatusCode != 404 {
		t.Fatalf("unpublished %d", res.StatusCode)
	}
}
