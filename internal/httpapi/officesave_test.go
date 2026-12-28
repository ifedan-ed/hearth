package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
)

// An open document written to Files when it is sent (internal/office
// save.go). The stand-in engine takes the command as the real one does
// (signed, the file's id as the document's key) and writes the file
// through Hearth a moment later. The real engine's part is
// web/e2e/send-open-file.spec.ts.

type saveEngine struct {
	srv *httptest.Server
	mu  sync.Mutex
	// answer is the number it answers with; write, when set, is run a
	// moment after the answer.
	answer int
	write  func()
	asked  []jwt.MapClaims
}

func newSaveEngine(t *testing.T) *saveEngine {
	t.Helper()
	se := &saveEngine{}
	se.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hosting/discovery":
			fmt.Fprintf(w, `<?xml version="1.0"?><wopi-discovery><net-zone name="external-http"><app name="Word"><action name="edit" ext="docx" urlsrc="http://%s/hosting/wopi/word/edit?"/></app></net-zone></wopi-discovery>`, r.Host)
		case "/coauthoring/CommandService.ashx":
			claims := jwt.MapClaims{}
			tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			answer := 6 // the engine's "invalid token"
			se.mu.Lock()
			defer se.mu.Unlock()
			if _, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(convertSecret), nil }, jwt.WithValidMethods([]string{"HS256"})); err == nil {
				answer = se.answer
				if se.write != nil {
					time.AfterFunc(300*time.Millisecond, se.write)
				}
			}
			se.asked = append(se.asked, claims)
			_ = json.NewEncoder(w).Encode(map[string]any{"key": claims["key"], "error": answer})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(se.srv.Close)
	return se
}

func (se *saveEngine) set(answer int, write func()) {
	se.mu.Lock()
	defer se.mu.Unlock()
	se.answer, se.write = answer, write
}

func TestOfficeSaveOpen(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Office.JWTSecret = convertSecret })
	se := newSaveEngine(t)
	e.useEngine(t, true, se.srv.URL, e.base, nil)
	o := &officeEnv{env: e, eng: &fakeEngine{}}
	e.user("alice", false, "user")
	reader := e.user("bob", false, "user")
	alice, bob := e.client(), e.client()
	must(t, alice.signin("alice", pw), 200)
	must(t, bob.signin("bob", pw), 200)
	id := upload(t, alice, "/report.docx", "as opened")
	token, sess := o.open(t, alice, id, "edit")
	if sess["canShare"] != true {
		t.Fatalf("her own file, not to be shared: %v", sess)
	}
	wantStatus(t, "LOCK", o.wopi(t, "POST", id, "", token, map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": "L1"}, nil), 200)
	stored := func() string {
		_, b := alice.raw("GET", "/api/v1/files/content?path="+q("/report.docx"), nil, nil)
		return string(b)
	}
	put := func(text string) func() {
		return func() {
			o.wopi(t, "POST", id, "/contents", token, map[string]string{"X-WOPI-Lock": "L1"}, []byte(text))
		}
	}
	save := map[string]any{"file": id}

	// The answer comes when the new text is in Files.
	se.set(0, put("newest text"))
	must(t, alice.do("POST", "/api/v1/office/save", save), 204)
	if got := stored(); got != "newest text" {
		t.Fatalf("answered with %q in Files", got)
	}
	if c := se.asked[0]; c["c"] != "forcesave" || c["key"] != fmt.Sprint(id) {
		t.Fatalf("the command: %v", c)
	}
	// A Save pressed just before is on its way: the engine says there is
	// nothing to save, and it is waited for.
	se.set(4, put("pressed Save"))
	must(t, alice.do("POST", "/api/v1/office/save", save), 204)
	if got := stored(); got != "pressed Save" {
		t.Fatalf("answered with %q in Files", got)
	}
	// Nothing changed, and not open at all.
	for _, answer := range []int{4, 1} {
		se.set(answer, nil)
		must(t, alice.do("POST", "/api/v1/office/save", save), 204)
	}
	// The engine could not.
	se.set(3, nil)
	if r := must(t, alice.do("POST", "/api/v1/office/save", save), 502); r.body["code"] != "office_not_saved" {
		t.Fatalf("an engine's error: %v", r.body)
	}
	// Not somebody else's file, nor one shared to read.
	must(t, bob.do("POST", "/api/v1/office/save", save), 404)
	must(t, alice.do("POST", "/api/v1/shares", map[string]any{"path": "/report.docx", "type": "user", "withId": reader.ID, "permissions": 1}), 201)
	must(t, bob.do("POST", "/api/v1/office/save", save), 403)
	if _, sess := o.open(t, bob, id, "edit"); sess["canShare"] != false || sess["mode"] != "view" {
		t.Fatalf("shared to read: %v", sess)
	}
}
