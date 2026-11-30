package office

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestEditPage: Hearth posts the open's form to the engine's internal
// address, at the action's path and query, with the public address as the
// forwarded host, and takes only a page back.
func TestEditPage(t *testing.T) {
	var got *http.Request
	var form map[string]string
	answer, kind := "<html>the page</html>", "text/html; charset=utf-8"
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_ = r.ParseForm()
		form = map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		w.Header().Set("Content-Type", kind)
		_, _ = w.Write([]byte(answer))
	}))
	defer engine.Close()
	s := &Service{http: &http.Client{Timeout: 5 * time.Second}}
	set := OfficeSettings{HearthOffice: EngineAddrs{URL: "https://office.example", InternalURL: engine.URL}}
	sess := OfficeSession{Action: "https://office.example/hosting/wopi/word/edit?WOPISrc=http%3A%2F%2Fhearth%2Fwopi%2Ffiles%2F7&lang=en",
		Fields: map[string]string{"access_token": "tok", "access_token_ttl": "123", "docs_api_config": `{"a":1}`}}
	page, err := s.editPage(context.Background(), set, sess)
	if err != nil || page != answer {
		t.Fatalf("page %q, %v", page, err)
	}
	if got.Method != http.MethodPost || got.URL.Path != "/hosting/wopi/word/edit" || got.URL.Query().Get("WOPISrc") != "http://hearth/wopi/files/7" {
		t.Fatalf("asked %s %s", got.Method, got.URL)
	}
	if got.Header.Get("X-Forwarded-Host") != "office.example" || got.Header.Get("X-Forwarded-Proto") != "https" || got.Header.Get("X-Forwarded-Prefix") != "" {
		t.Fatalf("forwarded %v", got.Header)
	}
	if form["access_token"] != "tok" || form["access_token_ttl"] != "123" || form["docs_api_config"] != `{"a":1}` {
		t.Fatalf("form %v", form)
	}
	// Anything but a page is refused (an error page of the proxy, JSON).
	kind = "application/json"
	if _, err := s.editPage(context.Background(), set, sess); err == nil || !strings.Contains(err.Error(), "not a page") {
		t.Fatalf("a JSON answer: %v", err)
	}
}
