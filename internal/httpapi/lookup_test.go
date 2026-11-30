package httpapi_test

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"hearth/internal/config"
	"hearth/internal/dict"
	"hearth/internal/translate/translatetest"
)

// lookupWords imports internal/dict's test dictionaries (made-up
// definitions in WordNet's and kaikki's layouts).
func lookupWords(t *testing.T, e *env) {
	t.Helper()
	d := dict.New(e.app.Pool)
	for source, file := range map[string]string{dict.SourceWordNet: "wordnet.xml", dict.SourceWiktionaryEN: "kaikki-en.jsonl", dict.SourceWiktionaryES: "kaikki-es.jsonl", dict.SourceWiktionaryFR: "kaikki-fr.jsonl"} {
		f, err := os.Open("../dict/testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Import(context.Background(), source, "test", f); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

// TestReaderLookup: a word's definitions and words in Spanish through
// the API, a phrase translated as a stream of JSON lines, the language
// chosen last kept with one's reading settings, Administration's state of
// the dictionaries and the translation server, and who may ask what.
func TestReaderLookup(t *testing.T) {
	lt := httptest.NewServer(&translatetest.Server{})
	t.Cleanup(lt.Close)
	e := newEnv(t, func(c *config.Config) { c.Translate.URL = lt.URL })
	lookupWords(t, e)
	e.user("ann", false, "user")
	e.user("root", true, "user")
	a, root, nobody := e.client(), e.client(), e.client()
	must(t, a.signin("ann", pw), 200)
	must(t, root.signin("root", pw), 200)

	r := must(t, a.do("GET", "/api/v1/reader/lookup?q=Dogs&to=es", nil), 200)
	if r.header.Get("Cache-Control") != "no-store" || r.body["word"] != "dogs" || r.body["phrase"] != false {
		t.Errorf("dogs: %v %s", r.header, r.raw)
	}
	senses, _ := r.body["senses"].([]any)
	tr, _ := r.body["translations"].([]any)
	if len(senses) != 3 || len(tr) != 2 || !strings.Contains(string(r.raw), `"words":["perro","can"]`) {
		t.Errorf("dogs: %s", r.raw)
	}
	r = must(t, a.do("GET", "/api/v1/reader/lookup?q=perros&from=es&to=en", nil), 200)
	if !strings.Contains(string(r.raw), `"words":["dog"]`) {
		t.Errorf("perros: %s", r.raw)
	}
	r = must(t, a.do("GET", "/api/v1/reader/lookup?q=the+quick+brown+fox+jumps&to=fr", nil), 200)
	if r.body["phrase"] != true {
		t.Errorf("a phrase: %s", r.raw)
	}
	must(t, a.do("GET", "/api/v1/reader/lookup?q=dog", nil), 422)
	must(t, a.do("GET", "/api/v1/reader/lookup?q=dog&to=de", nil), 422)
	must(t, nobody.do("GET", "/api/v1/reader/lookup?q=dog&to=es", nil), 401)

	// A phrase: its sentences as lines, then done.
	r = must(t, a.do("POST", "/api/v1/reader/translate", map[string]string{"text": "The quick fox. It jumps.", "to": "fr"}), 200)
	if r.header.Get("Content-Type") != "application/x-ndjson" {
		t.Errorf("content type %q", r.header.Get("Content-Type"))
	}
	if got := string(r.raw); got != "{\"text\":\"[fr<auto] The quick fox. \"}\n{\"text\":\"[fr<auto] It jumps.\"}\n{\"done\":true}\n" {
		t.Errorf("stream %q", got)
	}
	if r := a.do("POST", "/api/v1/reader/translate", map[string]string{"text": "Hola.", "to": "de"}); r.status != 422 {
		t.Errorf("German: %d", r.status)
	}
	must(t, nobody.do("POST", "/api/v1/reader/translate", map[string]string{"text": "Hola.", "to": "en"}), 401)

	// The language kept: saved with the other settings, kept when a
	// later save leaves it out.
	if r := must(t, a.do("GET", "/api/v1/me/reader", nil), 200); r.body["translateTo"] != "es" {
		t.Errorf("default %v", r.body["translateTo"])
	}
	set := map[string]any{"model": "instance", "voice": "", "speed": 1, "theme": "light", "fontSize": 18, "width": "normal", "translateTo": "fr"}
	must(t, a.do("PUT", "/api/v1/me/reader", set), 200)
	delete(set, "translateTo")
	set["theme"] = "dark"
	if r := must(t, a.do("PUT", "/api/v1/me/reader", set), 200); r.body["translateTo"] != "fr" || r.body["theme"] != "dark" {
		t.Errorf("after a save without it: %s", r.raw)
	}
	set["translateTo"] = "de"
	must(t, a.do("PUT", "/api/v1/me/reader", set), 422)

	// Administration's state.
	must(t, a.do("GET", "/api/v1/reader/lookup/state", nil), 403)
	r = must(t, root.do("GET", "/api/v1/reader/lookup/state", nil), 200)
	if srcs, _ := r.body["sources"].([]any); len(srcs) != 4 || r.body["translate"] != "ok" {
		t.Errorf("state %s", r.raw)
	}
	lt.Close()
	if r := must(t, root.do("GET", "/api/v1/reader/lookup/state", nil), 200); r.body["translate"] != "The translation server cannot be reached" {
		t.Errorf("state with the server down: %s", r.raw)
	}
	if r := a.do("POST", "/api/v1/reader/translate", map[string]string{"text": "Hola.", "to": "en"}); r.status != 502 || r.code() != "translate_unavailable" {
		t.Errorf("server down: %d %s", r.status, r.raw)
	}
}

// TestReaderLookupWithoutTranslation: no LIBRETRANSLATE_URL, so phrases
// are refused plainly and the state says off; words still come.
func TestReaderLookupWithoutTranslation(t *testing.T) {
	e := newEnv(t)
	lookupWords(t, e)
	e.user("root", true, "user")
	c := e.client()
	must(t, c.signin("root", pw), 200)
	if r := c.do("POST", "/api/v1/reader/translate", map[string]string{"text": "Hola.", "to": "en"}); r.status != 503 || r.code() != "translate_off" {
		t.Errorf("%d %s", r.status, r.raw)
	}
	if r := must(t, c.do("GET", "/api/v1/reader/lookup/state", nil), 200); r.body["translate"] != "off" {
		t.Errorf("state %s", r.raw)
	}
	must(t, c.do("GET", "/api/v1/reader/lookup?q=palace&to=fr", nil), 200)
}
