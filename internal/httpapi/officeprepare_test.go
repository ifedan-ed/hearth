package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/config"
	"hearth/internal/office"
)

// Office documents converted ahead of their open (internal/office
// prepare.go): a job per written office document asks the engine's POST
// /hearth/prepare, which converts it as an open would. This stand-in
// engine does what the real one does with Hearth (CheckFileInfo and
// GetFile with the token it was given) and records it. The real engine
// is proven by hearth-office's private/proof/prepare.mjs.

// prepareCall is what the stand-in engine saw of one request.
type prepareCall struct {
	jwtOK     bool
	forwarded string
	wopiSrc   string
	token     string
	info      map[string]any
	content   string
}

// prepareEngine is a stand-in Hearth Office for discovery and
// /hearth/prepare.
type prepareEngine struct {
	srv *httptest.Server
	mu  sync.Mutex
	// result is what it answers ("prepared" unless set).
	result string
	calls  []prepareCall
}

func newPrepareEngine(t *testing.T) *prepareEngine {
	t.Helper()
	pe := &prepareEngine{result: "prepared"}
	pe.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hosting/discovery":
			var acts strings.Builder
			for _, ext := range []string{"docx", "xlsx", "pptx"} {
				fmt.Fprintf(&acts, `<action name="edit" ext="%s" urlsrc="http://%s/hosting/wopi/word/edit?"/>`, ext, r.Host)
			}
			fmt.Fprintf(w, `<?xml version="1.0"?><wopi-discovery><net-zone name="external-http"><app name="Word">%s</app></net-zone></wopi-discovery>`, acts.String())
		case "/hearth/prepare":
			pe.prepare(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(pe.srv.Close)
	return pe
}

// prepare checks the request's signature as the engine does (HS256 with
// the inbox secret, the claims equal to the body), then reads the file
// through Hearth's WOPI host with the token.
func (pe *prepareEngine) prepare(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(convertSecret), nil }, jwt.WithValidMethods([]string{"HS256"}))
	c := prepareCall{jwtOK: err == nil && claims["wopisrc"] == body["wopisrc"] && claims["access_token"] == body["access_token"],
		forwarded: r.Header.Get("X-Forwarded-Proto") + "://" + r.Header.Get("X-Forwarded-Host")}
	c.wopiSrc, _ = body["wopisrc"].(string)
	c.token, _ = body["access_token"].(string)
	if res, err := http.Get(c.wopiSrc + "?access_token=" + url.QueryEscape(c.token)); err == nil {
		_ = json.NewDecoder(res.Body).Decode(&c.info)
		res.Body.Close()
	}
	if res, err := http.Get(c.wopiSrc + "/contents?access_token=" + url.QueryEscape(c.token)); err == nil {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		c.content = string(b)
	}
	pe.mu.Lock()
	pe.calls = append(pe.calls, c)
	result := pe.result
	pe.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"result": result, "ms": 7})
}

// waitCall waits for the engine's n-th request (from 1).
func (pe *prepareEngine) waitCall(t *testing.T, n int) prepareCall {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		pe.mu.Lock()
		if len(pe.calls) >= n {
			c := pe.calls[n-1]
			pe.mu.Unlock()
			return c
		}
		pe.mu.Unlock()
	}
	t.Fatalf("the engine was not asked to prepare (call %d)", n)
	return prepareCall{}
}

// prepareWaiting is the payload of the waiting conversion job with this
// key ("" when none): f<file id>, and f<file id>.r<n> for the n-th retry.
func prepareWaiting(t *testing.T, e *env, key string) string {
	t.Helper()
	ws, err := e.app.Jobs.WaitingByPrefix(context.Background(), key, office.KindPrepare)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.Key == key {
			return string(w.Payload)
		}
	}
	return ""
}

// runPrepare makes the waiting job with this key due and waits for the engine's
// n-th request.
func runPrepare(t *testing.T, e *env, pe *prepareEngine, key string, n int) prepareCall {
	t.Helper()
	if ok, err := e.app.Jobs.RunNow(context.Background(), office.KindPrepare, key); err != nil || !ok {
		t.Fatalf("no conversion job %s waiting (%v)", key, err)
	}
	return pe.waitCall(t, n)
}

// TestOfficePrepare: a written office document is converted ahead as its
// writer would open it, with a token that ends with the job; the engine's
// cache key (CheckFileInfo's Version) is the same for the job and every
// open of one version, and moves with a new version; other files, and a
// document someone has open, are left alone or tried again.
func TestOfficePrepare(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Office.JWTSecret = convertSecret })
	pe := newPrepareEngine(t)
	e.useEngine(t, true, pe.srv.URL, e.base, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = e.app.Jobs.Run(ctx) }()
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)

	c.putBytes("/Docs/photo.jpg", []byte("not a document"))
	c.putBytes("/Docs/report.docx", []byte("first version"))
	id := fileID(t, c, "/Docs/report.docx")
	if prepareWaiting(t, e, fmt.Sprintf("f%d", fileID(t, c, "/Docs/photo.jpg"))) != "" {
		t.Error("a picture was queued for conversion")
	}
	key := fmt.Sprintf("f%d", id)
	if prepareWaiting(t, e, key) == "" {
		t.Fatal("the document was not queued for conversion")
	}
	first := runPrepare(t, e, pe, key, 1)
	if !first.jwtOK || first.forwarded != pe.srv.URL || first.wopiSrc != fmt.Sprintf("%s/api/v1/wopi/files/%d", e.base, id) {
		t.Fatalf("the request: %+v", first)
	}
	if first.content != "first version" || first.info["UserCanWrite"] != true || first.info["BaseFileName"] != "report.docx" {
		t.Fatalf("what the engine read: %+v", first)
	}
	// The token ends with the job.
	waitUntil(t, func() bool {
		res, err := http.Get(first.wopiSrc + "?access_token=" + url.QueryEscape(first.token))
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusUnauthorized
	}, "the job's token revoked")

	// The engine's cache key: one Version for the job and every open of
	// this version, so an open reuses the converted copy.
	version := func() (string, string) {
		r := must(t, c.do("POST", "/api/v1/office/open", map[string]any{"fileId": id, "mode": "edit"}), 200)
		tok := r.body["fields"].(map[string]any)["access_token"].(string)
		res, err := http.Get(first.wopiSrc + "?access_token=" + url.QueryEscape(tok))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var info map[string]any
		_ = json.NewDecoder(res.Body).Decode(&info)
		return fmt.Sprint(info["Version"]), fmt.Sprint(info["LastModifiedTime"])
	}
	v1, m1 := version()
	if v2, m2 := version(); v1 != first.info["Version"] || v2 != v1 || m1 != first.info["LastModifiedTime"] || m2 != m1 || v1 == "" {
		t.Fatalf("Version %q, %q and %v; LastModifiedTime %q, %q and %v", v1, v2, first.info["Version"], m1, m2, first.info["LastModifiedTime"])
	}

	// A new version: a new key, a new job, the new bytes converted.
	time.Sleep(10 * time.Millisecond)
	c.putBytes("/Docs/report.docx", []byte("second version"))
	if v3, _ := version(); v3 == v1 {
		t.Fatal("a new version kept the old Version")
	}
	second := runPrepare(t, e, pe, key, 2)
	if second.content != "second version" || second.info["Version"] == v1 {
		t.Fatalf("after the change: %+v", second)
	}

	// Open, or a save pending: tried again a minute later, three times at
	// most.
	pe.mu.Lock()
	pe.result = "busy"
	pe.mu.Unlock()
	c.putBytes("/Docs/report.docx", []byte("third version"))
	runPrepare(t, e, pe, key, 3)
	waitUntil(t, func() bool { return prepareWaiting(t, e, key+".r1") != "" }, "the busy document queued again")
	runPrepare(t, e, pe, key+".r1", 4)
	waitUntil(t, func() bool { return prepareWaiting(t, e, key+".r2") != "" }, "queued a second time")
	runPrepare(t, e, pe, key+".r2", 5)
	time.Sleep(300 * time.Millisecond)
	if w := prepareWaiting(t, e, key+".r3"); w != "" {
		t.Fatalf("still queued after three tries: %s", w)
	}
}
