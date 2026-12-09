package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/pim"
)

// The Copilot's my_day (internal/copilot/tools/day): today's events not
// yet over in the person's Hearth time zone, on a 24-hour clock (12 for
// American English), tasks due today or
// overdue, and Talk chats with unread messages (by the other person's
// name in a direct chat; muted ones left out), each a numbered source
// the answer cites; nothing of another person's; the calendar kept from
// the Copilot is not read.
func TestCopilotMyDay(t *testing.T) {
	e := newCopilotEnv(t, func(c *config.Config) { c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true} })
	ctx := context.Background()
	al := newTalker(t, e.env, "alice")
	bo := newTalker(t, e.env, "bob")
	must(t, al.do("PUT", "/api/v1/me/timezone", map[string]string{"timeZone": "Europe/London"}), 200)

	P := e.app.PIM
	alice, err := P.UserByID(ctx, al.p.User)
	if err != nil {
		t.Fatal(err)
	}
	zone, _ := time.LoadLocation("Europe/London")
	now := time.Now().In(zone)
	today := now.Format(time.DateOnly)
	cals, err := P.Collections(ctx, alice, pim.KindCalendar)
	if err != nil || len(cals) == 0 {
		t.Fatal(err, cals)
	}
	// Late tonight, so it is still today and not over whenever this runs
	// but in the day's last ten minutes, when the test does not run.
	at := time.Date(now.Year(), now.Month(), now.Day(), 23, 30, 0, 0, zone)
	if now.After(at.Add(10 * time.Minute)) {
		t.Skip("London's day is nearly over: the event would have ended")
	}
	if _, err := P.CreateEvent(ctx, alice, cals[0], pim.Event{Title: "Kestrel review", Location: "Room 4",
		Start: at.Format("2006-01-02T15:04:05"), End: at.Add(20 * time.Minute).Format("2006-01-02T15:04:05"), TimeZone: "Europe/London"}); err != nil {
		t.Fatal(err)
	}
	lists, err := P.TaskLists(ctx, alice)
	if err != nil || len(lists) == 0 {
		t.Fatal(err, lists)
	}
	if _, err := P.CreateTask(ctx, alice, lists[0], pim.TaskEdit{Summary: sp("Send the quartz quote"), Due: sp(today)}); err != nil {
		t.Fatal(err)
	}
	plans := int64(must(t, al.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Plans", "members": []int64{bo.p.User}, "standard": true}), 200).body["id"].(float64))
	quiet := int64(must(t, al.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "group", "name": "Quiet", "members": []int64{bo.p.User}, "standard": true}), 200).body["id"].(float64))
	direct := int64(must(t, al.do("POST", "/api/v1/talk/rooms", map[string]any{"kind": "direct", "members": []int64{bo.p.User}, "standard": true}), 200).body["id"].(float64))
	bo.say(t, plans, "Lunch at one?")
	bo.say(t, plans, "Or two")
	bo.say(t, quiet, "Nothing urgent")
	bo.say(t, direct, "Call me")
	must(t, al.do("PUT", fmt.Sprintf("/api/v1/talk/rooms/%d/mute", quiet), map[string]any{"on": true}), 204)

	ask := func(c *client, lang string) (turn, string) {
		if lang != "" {
			c.extra = http.Header{"Accept-Language": {lang}}
		}
		tr := c.stream("/api/v1/copilot/send", map[string]any{"chat": 0, "text": "What's my day?"})
		if tr.status != 200 {
			t.Fatalf("status %d: %s", tr.status, tr.raw)
		}
		return tr, e.toolResults(tr.chat())
	}

	tr, got := ask(al.client, "")
	for _, want := range []string{"23:30 to 23:50, Room 4", "Send the quartz quote (task, due today)",
		"Chat bob: 1 unread message", "Chat Plans: 2 unread messages", "Today is " + now.Format("Monday 2 January 2006")} {
		if !strings.Contains(got, want) {
			t.Errorf("my_day's result has no %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Quiet") {
		t.Errorf("a muted chat is in the day:\n%s", got)
	}
	// Chats come latest first: the direct chat, then Plans.
	if strings.Index(got, "Chat bob") > strings.Index(got, "Chat Plans") {
		t.Errorf("chats out of order:\n%s", got)
	}
	if text := tr.text(); !strings.Contains(text, "Kestrel review [") {
		t.Errorf("answer %q", text)
	}
	var kinds []string
	for _, ev := range tr.of("source") {
		kinds = append(kinds, ev.Source.Kind)
	}
	if strings.Join(kinds, ",") != "event,task" {
		t.Errorf("sources %v", kinds)
	}

	// American English: a 12-hour clock.
	if _, got := ask(al.client, "en-US,en;q=0.9"); !strings.Contains(got, "11:30 PM to 11:50 PM, Room 4") {
		t.Errorf("12-hour clock:\n%s", got)
	}

	// Bob's day has none of hers.
	if _, got := ask(bo.client, ""); strings.Contains(got, "Kestrel") || strings.Contains(got, "quartz") {
		t.Errorf("another person's day:\n%s", got)
	}

	// The calendar kept from the Copilot: not read, and said so.
	uses(t, al.client, map[string]any{"calendar": false})
	if _, got := ask(al.client, ""); strings.Contains(got, "Kestrel") || strings.Contains(got, "quartz") || !strings.Contains(got, "keeps their calendar") {
		t.Errorf("calendar off:\n%s", got)
	}
}
