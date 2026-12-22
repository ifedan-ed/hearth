package appointments

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// A page saved before there were several ways to meet, with the row's
// rules written as the older server wrote them, and a form its visitor had
// open across the update: shown, booked and moved without a question about
// how to meet, and by the older addresses.
func TestPageFromBefore(t *testing.T) {
	e := newEnv(t)
	ada := e.user("ada", "Africa/Lagos")
	p := e.page(ada, nil)
	e.exec(`UPDATE appt_pages SET rules = rules - 'meet' - 'splitName' || '{"location":"","link":"","callback":true}' WHERE id = $1`, p.ID)
	slot := "/p/book/" + p.Slug + "/" + strconv.FormatInt(lagos(t, "2026-11-30 09:00").Unix(), 10) + "?len=30"
	for _, path := range []string{"/p/book/" + p.Slug, "/p/book/" + p.Slug + "?d=2026-11-30&len=30", slot} {
		w := bookingForm(e, path, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "the organiser will call you") || strings.Contains(w.Body.String(), "How to meet") {
			t.Fatalf("%s: %d\n%s", path, w.Code, w.Body.String())
		}
	}
	// The older form had no country list: a local number is asked about,
	// with everything typed still there, and one with its code is taken.
	fields := renderedRevision(t, e, slot, "pageRevision")
	for k, v := range map[string]string{"name": "Sam", "email": "sam@hearth.test", "q0": "The plan", "phone": "0801 234 5678", "tz": "Africa/Lagos"} {
		fields.Set(k, v)
	}
	w := bookingForm(e, slot, fields)
	if html := w.Body.String(); w.Code != http.StatusUnprocessableEntity || !strings.Contains(html, "Choose the country") || !strings.Contains(html, `value="0801 234 5678"`) || !strings.Contains(html, "The plan</textarea>") {
		t.Fatalf("local number: %d\n%s", w.Code, html)
	}
	fields.Set("phone", "+234 801 234 5678")
	w = bookingForm(e, slot, fields)
	at, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || err != nil {
		t.Fatalf("booking: %d", w.Code)
	}
	token := strings.TrimPrefix(at.Path, "/p/booking/")
	if _, err := e.s.Reschedule(e.ctx, token, lagos(t, "2026-11-30 10:00")); err != nil {
		t.Fatal(err)
	}
	if html := unescape.Replace(bookingForm(e, at.Path, nil).Body.String()); !strings.Contains(html, "calls you on +234 801 234 5678") {
		t.Fatal(html)
	}
}
