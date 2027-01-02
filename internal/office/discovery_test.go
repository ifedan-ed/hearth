package office

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestDiscoveryFollowsTheSettings: what was read at one address is not used
// once the settings name another (saved by another process).
func TestDiscoveryFollowsTheSettings(t *testing.T) {
	asked := map[string]int{}
	engine := func(name string) EngineAddrs {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked[name]++
			fmt.Fprint(w, `<wopi-discovery><net-zone><app name="Word"><action name="edit" ext="docx" urlsrc="http://x/edit?"/></app></net-zone></wopi-discovery>`)
		}))
		t.Cleanup(srv.Close)
		return EngineAddrs{URL: "https://" + name + ".example", InternalURL: srv.URL}
	}
	s := &Service{nowFunc: time.Now, http: &http.Client{Timeout: 5 * time.Second}}
	one, two := OfficeSettings{HearthOffice: engine("one")}, OfficeSettings{HearthOffice: engine("two")}
	for _, c := range []struct {
		set        OfficeSettings
		at         string
		one, other int
	}{
		{one, "https://one.example/edit?", 1, 0},
		{one, "https://one.example/edit?", 1, 0},
		{two, "https://two.example/edit?", 1, 1},
		{two, "https://two.example/edit?", 1, 1},
	} {
		d, err := s.discovery(t.Context(), c.set)
		if err != nil {
			t.Fatal(err)
		}
		if at, _, err := d.actionURL("docx", "edit"); err != nil || at != c.at {
			t.Fatalf("opens at %q, %v; want %q", at, err, c.at)
		}
		if asked["one"] != c.one || asked["two"] != c.other {
			t.Fatalf("asked %v, want %d and %d", asked, c.one, c.other)
		}
	}
}
