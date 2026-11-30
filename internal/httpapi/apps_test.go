package httpapi_test

import (
	"fmt"
	"slices"
	"testing"
)

// The apps a person has (Boot.apps): the ones the header's row and the
// app menu may show. What lives inside another app is never listed
// (Signing, the Library, Office); the Copilot is listed only where it is
// set up and on (TestCopilotSettingsAndSharing), so not here.
func TestApps(t *testing.T) {
	e := newEnv(t)
	e.user("una", false, "")
	e.user("gus", false, "guest")
	u, g := e.client(), e.client()
	must(t, u.signin("una", pw), 200)
	must(t, g.signin("gus", pw), 200)
	// The default apps, in order; an app added later (Deck, Photos) may
	// stand anywhere among them without breaking this test, but none of
	// these may go missing or move. Every id is listed once.
	core := []string{"home", "mail", "calendar", "contacts", "tasks", "files", "notes", "teams"}
	person := appIDs(must(t, u.do("GET", "/api/v1/auth/me", nil), 200))
	if got := fmt.Sprint(inOrder(person, core)); got != fmt.Sprint(core) {
		t.Fatalf("a person's apps: %v", person)
	}
	if !hasApp(must(t, u.do("GET", "/api/v1/auth/me", nil), 200), "deck") {
		t.Fatalf("a person's apps have no Deck: %v", person)
	}
	// Guests have no mailboxes: the default apps without Mail, and nothing
	// a person does not have.
	guest := appIDs(must(t, g.do("GET", "/api/v1/auth/me", nil), 200))
	noMail := slices.DeleteFunc(slices.Clone(core), func(id string) bool { return id == "mail" })
	if fmt.Sprint(inOrder(guest, core)) != fmt.Sprint(noMail) {
		t.Fatalf("a guest's apps: %v", guest)
	}
	for _, id := range guest {
		if !slices.Contains(person, id) {
			t.Fatalf("a guest has %q, a person not: %v / %v", id, guest, person)
		}
	}
	for _, list := range [][]string{person, guest} {
		seen := map[string]bool{}
		for _, id := range list {
			if seen[id] {
				t.Fatalf("%q listed twice: %v", id, list)
			}
			seen[id] = true
		}
	}

	// With the PDF engine, PDF is an app (Signing is inside it).
	p := pdfEnv(t)
	p.user("pia", false, "")
	c := p.client()
	must(t, c.signin("pia", pw), 200)
	r := must(t, c.do("GET", "/api/v1/auth/me", nil), 200)
	if !hasApp(r, "pdf") || hasApp(r, "signing") || hasApp(r, "reader") || hasApp(r, "copilot") {
		t.Fatalf("apps with the PDF engine: %v", appIDs(r))
	}
}

// inOrder keeps the entries of got that want names, in got's order.
func inOrder(got, want []string) []string {
	var out []string
	for _, x := range got {
		if slices.Contains(want, x) {
			out = append(out, x)
		}
	}
	return out
}
