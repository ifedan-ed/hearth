package sched_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// published reads a published calendar's page and feed.
func (e *env) published(tok string) (page, feed string) {
	e.t.Helper()
	srv := httptest.NewServer(e.mux)
	defer srv.Close()
	read := func(path string) string {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			e.t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			e.t.Fatalf("%s: %d", path, res.StatusCode)
		}
		return string(b)
	}
	return read("/p/calendar/" + tok), read("/p/calendar/" + tok + ".ics")
}

// A series made private or confidential after one of its occurrences was
// changed: the changed one still has the class it had, and the public sees
// it as it sees the series.
func TestPublishedPrivateSeries(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	cal := e.personal(ada)
	day := time.Now().UTC().AddDate(0, 0, 3)
	at := func(days, hour int) string {
		return day.AddDate(0, 0, days).Format("20060102") + "T" + time.Date(1, 1, 1, hour, 0, 0, 0, time.UTC).Format("150405") + "Z"
	}
	series := func(uid, class, title string) {
		if err := e.put(ada, cal, uid+".ics", "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\n"+
			"BEGIN:VEVENT\nUID:"+uid+"\nDTSTAMP:20260101T000000Z\nDTSTART:"+at(0, 9)+"\nDURATION:PT1H\nRRULE:FREQ=DAILY;COUNT=3\n"+class+"SUMMARY:"+title+"\nEND:VEVENT\n"+
			"BEGIN:VEVENT\nUID:"+uid+"\nDTSTAMP:20260101T000000Z\nRECURRENCE-ID:"+at(1, 9)+"\nDTSTART:"+at(1, 14)+"\nDURATION:PT1H\nSUMMARY:"+title+" moved\nLOCATION:"+title+" place\nEND:VEVENT\nEND:VCALENDAR\n"); err != nil {
			t.Fatal(err)
		}
	}
	series("p", "CLASS:PRIVATE\n", "Doctor")
	series("c", "CLASS:CONFIDENTIAL\n", "Interview")
	series("o", "", "Lunch")
	tok, err := e.p.Publish(e.ctx, ada, cal.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	page, feed := e.published(tok)
	for what, body := range map[string]string{"page": page, "feed": feed} {
		if strings.Contains(body, "Doctor") || strings.Contains(body, "Interview") {
			t.Errorf("the %s tells of a private series:\n%s", what, body)
		}
		if !strings.Contains(body, "Busy") || !strings.Contains(body, "Lunch moved") {
			t.Errorf("the %s lost what it may show:\n%s", what, body)
		}
	}
}

// A whole day stands under its own date for an owner west of Greenwich,
// with that day's other events.
func TestPublishedAllDay(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada")
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET timezone = 'America/New_York' WHERE id = $1`, ada.ID); err != nil {
		t.Fatal(err)
	}
	cal := e.personal(ada)
	day := time.Now().UTC().AddDate(0, 0, 5)
	put := func(uid, start string) {
		if err := e.put(ada, cal, uid+".ics", "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//t//EN\nBEGIN:VEVENT\nUID:"+uid+"\nDTSTAMP:20260101T000000Z\nDTSTART"+start+"\nSUMMARY:"+uid+"\nEND:VEVENT\nEND:VCALENDAR\n"); err != nil {
			t.Fatal(err)
		}
	}
	// Eight in the evening before, in New York, is after that day's midnight UTC.
	put("evening", ";TZID=America/New_York:"+day.AddDate(0, 0, -1).Format("20060102")+"T200000\nDURATION:PT1H")
	put("holiday", ";VALUE=DATE:"+day.Format("20060102"))
	tok, err := e.p.Publish(e.ctx, ada, cal.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := e.published(tok)
	before, its := strings.Index(page, day.AddDate(0, 0, -1).Format("Monday 2 January 2006")), strings.Index(page, day.Format("Monday 2 January 2006"))
	evening, holiday := strings.Index(page, "evening"), strings.Index(page, "holiday")
	if before < 0 || evening < before || its < evening || holiday < its {
		t.Fatalf("the evening, then the holiday under its own date:\n%s", page)
	}
}
