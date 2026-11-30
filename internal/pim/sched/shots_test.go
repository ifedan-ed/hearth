package sched_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPagesForScreenshots serves the public pages (an answer page, a
// published calendar) for the browser screenshots (scripts in
// web/screenshots); it runs only with SCHED_SHOTS set to a folder, writes
// the pages' addresses there and waits for a "done" file.
func TestPagesForScreenshots(t *testing.T) {
	dir := os.Getenv("SCHED_SHOTS")
	if dir == "" {
		t.Skip("SCHED_SHOTS not set")
	}
	e := newEnv(t)
	ada := e.user("ada")
	cal := e.personal(ada)
	now := time.Now().UTC()
	for i, s := range []string{"Team planning", "Lunch with the design group", "Quarterly review"} {
		start := now.AddDate(0, 0, 2+i*3).Truncate(time.Hour).Add(time.Duration(i) * time.Hour)
		data := strings.Replace(strings.Replace(event(start.Format("20060102T150405Z"), s, "carol@example.net"), "UID:meet-1", "UID:e"+string(rune('0'+i)), 1),
			"SUMMARY:", "LOCATION:Room 4\\, second floor\nSUMMARY:", 1)
		if err := e.put(ada, cal, "e"+string(rune('0'+i))+".ics", data); err != nil {
			t.Fatal(err)
		}
	}
	e.jobs.run(t, "pim.imip")
	sent := e.mail.take()
	link := ""
	for _, l := range strings.Split(sent[0].Text, "\n") {
		if strings.HasPrefix(l, "Accept: ") {
			link = strings.TrimPrefix(strings.TrimPrefix(l, "Accept: "), "https://hearth.test")
		}
	}
	tok, _ := e.p.Publish(e.ctx, ada, cal.ID, true)
	srv := httptest.NewServer(e.mux)
	defer srv.Close()
	urls := srv.URL + link + "\n" + srv.URL + "/p/calendar/" + tok + "\n"
	os.WriteFile(filepath.Join(dir, "urls.txt"), []byte(urls), 0o644)
	for i := 0; i < 240; i++ {
		if _, err := os.Stat(filepath.Join(dir, "done")); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatal("no screenshots taken")
}
