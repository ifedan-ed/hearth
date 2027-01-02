package caldav_test

import (
	"strings"
	"testing"

	"hearth/internal/pim"
)

// A shared subscription is a calendar to read here for those it is shared
// with, marked as subscribed, without the address it comes from.
func TestSharedSubscription(t *testing.T) {
	e := newEnv(t)
	ada, bob := e.user("ada", "Ada"), e.user("bob", "Bob")
	u := pim.User{ID: ada.id, Username: "ada"}
	sub, err := e.app.PIM.CreateCollection(t.Context(), u, pim.NewCollection{Kind: pim.KindSubscription, Name: "Rota", URI: "rota", SourceURL: "https://feeds.example/private-key/h.ics"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.PIM.ShareWith(t.Context(), u, sub.ID, "user", bob.id, false); err != nil {
		t.Fatal(err)
	}
	const ask = `<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><d:resourcetype/><cs:source/></d:prop></d:propfind>`
	must(t, e.do(ada, "PROPFIND", "/remote.php/dav/calendars/ada/rota/", ask, "Depth", "0"), 207, "<cs:subscribed/>", "private-key")
	r := must(t, e.do(bob, "PROPFIND", "/remote.php/dav/calendars/bob/rota_shared_by_ada/", ask, "Depth", "0"), 207, "<cs:subscribed/>", "<cal:calendar/>")
	if strings.Contains(r.body, "private-key") {
		t.Errorf("the address is told: %s", r.body)
	}
}
