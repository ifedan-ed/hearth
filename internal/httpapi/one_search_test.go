package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/pim"
)

// One search over the suite (docs/mail-integration.md, sections 8 and 9;
// steps 10 and 11), against real Postgres, Qdrant and a throwaway mail
// server: one query finds a file, a message and an event of the person,
// through the index's API and through the Copilot's one search; the
// header's groups ask it apart (In contents without mail, events and
// contacts; Events by kind); another person finds only their own. The
// environment and its helpers are copilot_search_areas_test.go's
// (oneSearchEnv, kindsFound, copilotSearch), shared with the Copilot's
// areas test.

func TestOneSearchFileMailEvent(t *testing.T) {
	o := newOneSearchEnv(t)
	ctx := context.Background()
	e, run := o.env, o.run

	// A file, an event and a message of ada's, all with the run's word.
	must(t, o.ada.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Fair"}), 201)
	o.ada.put("/Fair/Stalls "+run+".txt", "The "+run+" stall plan for the spring fair: twelve tables by the gate.")
	adaPIM, err := e.app.PIM.UserByID(ctx, o.adaID)
	if err != nil {
		t.Fatal(err)
	}
	cals, err := e.app.PIM.Collections(ctx, adaPIM, pim.KindCalendar)
	if err != nil || len(cals) == 0 {
		t.Fatal(err, cals)
	}
	if _, err := e.app.PIM.CreateEvent(ctx, adaPIM, cals[0], pim.Event{Title: "Fair committee " + run, Location: "Village hall",
		Description: "Agree the stall plan.", Start: "2027-03-04T18:00:00", End: "2027-03-04T19:00:00", TimeZone: "Europe/London"}); err != nil {
		t.Fatal(err)
	}
	o.bob.send(o.b1, o.jb, o.mailUsers[1].login, o.mailUsers[0].login, "Fair stalls "+run, "Can we have two more "+run+" tables by the gate?")
	eventually(t, "the message in ada's inbox", 30*time.Second, func() bool {
		return len(o.ada.query(o.a1, o.ja, o.ada.boxes(o.a1, o.ja)["inbox"], run)) == 1
	})
	// What the push watcher does when a message arrives.
	if err := e.app.ContentMail.Changed(ctx, int64(o.a1)); err != nil {
		t.Fatal(err)
	}
	pimSettle(t, e)
	var found map[string]string
	eventually(t, "the three found by one query", 60*time.Second, func() bool {
		found = kindsFound(search(t, o.ada, run))
		return found["file"] != "" && found["mail"] != "" && found["event"] != ""
	})
	if !strings.HasPrefix(found["mail"], fmt.Sprintf("/mail?open=%d:", o.a1)) || found["event"] != "/calendar/day/2027-03-04" ||
		!strings.HasPrefix(found["file"], "/files/") {
		t.Fatalf("each opens in its app: %v", found)
	}

	// The same through the Copilot's one search.
	got := o.copilotSearch(o.ada, fmt.Sprintf(`{"query":%q,"match":"words"}`, run))
	for _, want := range []string{"Stalls " + run + ".txt", "Fair stalls " + run, "Fair committee " + run} {
		if !strings.Contains(got, want) {
			t.Fatalf("the Copilot's search misses %q:\n%s", want, got)
		}
	}

	// The header's groups: In contents leaves mail, events and contacts to
	// their own groups; Events lists the event.
	if k := kindsFound(search(t, o.ada, run, "without=mail,event,contact")); k["mail"] != "" || k["event"] != "" || k["file"] == "" {
		t.Fatalf("In contents: %v", k)
	}
	if k := kindsFound(search(t, o.ada, run, "kind=event")); len(k) != 1 || k["event"] == "" {
		t.Fatalf("Events: %v", k)
	}

	// Bob finds only his own copy of the message he sent (his Sent),
	// nothing of ada's.
	if err := e.app.ContentMail.Changed(ctx, int64(o.b1)); err != nil {
		t.Fatal(err)
	}
	settle(t, e)
	for kind, link := range kindsFound(search(t, o.bob, run)) {
		if kind != "mail" || !strings.HasPrefix(link, fmt.Sprintf("/mail?open=%d:", o.b1)) {
			t.Fatalf("bob found ada's %s: %s", kind, link)
		}
	}
}
