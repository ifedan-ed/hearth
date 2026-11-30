package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"hearth/internal/config"
	"hearth/internal/reader"
)

// readerBook is a small EPUB: two chapters, a picture, a script that must
// never reach the browser.
func readerBook(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OPS/book.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Reader Test</dc:title><dc:creator>A. Writer</dc:creator></metadata>
<manifest><item id="nav" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>
<item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/>
<item id="p" href="p.png" media-type="image/png"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OPS/nav.xhtml": `<html><body><nav epub:type="toc"><ol><li><a href="a.xhtml">One</a></li><li><a href="b.xhtml">Two</a></li></ol></nav></body></html>`,
		"OPS/a.xhtml":   `<html><body><h1>One</h1><p>It was a dark night.<script>alert(1)</script></p><img src="p.png" alt="pic"/></body></html>`,
		"OPS/b.xhtml":   `<html><body><p>The end.</p></body></html>`,
		"OPS/p.png":     "\x89PNG picture",
	} {
		w, _ := z.Create(name)
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestReaderEPUBAndPermissions: an EPUB opens, its chapters come cleaned,
// progress and marks are kept per person, and someone the file is not
// shared with reaches none of it; once shared, they see the book but not
// the owner's marks; once unshared, nothing again.
func TestReaderEPUBAndPermissions(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	eve := e.user("eve", false, "user")
	d, ev := e.client(), e.client()
	must(t, d.signin("dan", pw), 200)
	must(t, ev.signin("eve", pw), 200)

	id := upload(t, d, "/book.epub", string(readerBook(t)))
	pdf, err := os.ReadFile("../../web/e2e/fixtures/doc.pdf")
	if err != nil {
		t.Fatal(err)
	}
	pdfID := upload(t, d, "/doc.pdf", string(pdf))
	txtID := upload(t, d, "/notes.txt", "not a book")
	base := "/api/v1/reader/" + itoa(id)

	o := must(t, d.do("POST", base+"/open", nil), 200)
	if o.body["kind"] != "epub" || o.body["title"] != "Reader Test" || o.body["author"] != "A. Writer" || len(o.body["chapters"].([]any)) != 2 || len(o.body["toc"].([]any)) != 2 {
		t.Fatalf("open: %s", o.raw)
	}
	ch := must(t, d.do("GET", base+"/chapters/0", nil), 200)
	html := ch.body["html"].(string)
	if strings.Contains(html, "script") || !strings.Contains(html, "It was a dark night.") || !strings.Contains(html, `src="/api/v1/reader/`+itoa(id)+`/resource?path=OPS%2Fp.png"`) {
		t.Fatalf("chapter: %s", html)
	}
	must(t, d.do("GET", base+"/chapters/2", nil), 404)
	res, pic := d.raw("GET", "/api/v1/reader/"+itoa(id)+"/resource?path="+q("OPS/p.png"), nil, nil)
	if res.StatusCode != 200 || string(pic) != "\x89PNG picture" || res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("picture: %d %q %v", res.StatusCode, pic, res.Header)
	}
	// Only pictures the book lists: not its package document.
	if res, _ := d.raw("GET", "/api/v1/reader/"+itoa(id)+"/resource?path="+q("OPS/book.opf"), nil, nil); res.StatusCode != 404 {
		t.Fatalf("package served: %d", res.StatusCode)
	}

	// Progress: saved, and back on the next open; shapes are checked.
	must(t, d.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"chapter": 1, "at": 0.5}, "percent": 75}), 200)
	must(t, d.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"page": 1, "at": 0.5}, "percent": 75}), 422)
	must(t, d.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"chapter": 1, "at": 2}, "percent": 75}), 422)
	o = must(t, d.do("POST", base+"/open", nil), 200)
	if p := o.body["progress"].(map[string]any); p["percent"].(float64) != 75 || p["position"].(map[string]any)["chapter"].(float64) != 1 {
		t.Fatalf("progress not kept: %s", o.raw)
	}

	// Marks: add, change, list; bad anchors refused.
	m := must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 0, "start": 3, "end": 9}, "quote": "a dark", "note": "mood"}), 201)
	mid := int64(m.body["id"].(float64))
	if m.body["color"] != "yellow" {
		t.Fatalf("mark: %s", m.raw)
	}
	must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 0, "start": 9, "end": 3}, "quote": "x"}), 422)
	must(t, d.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"page": 1, "rects": [][]float64{{0, 0, 1, 1}}}, "quote": "x"}), 422)
	must(t, d.do("PUT", base+"/marks/"+itoa(mid), map[string]any{"note": "gloomy", "color": "blue"}), 200)
	if r := must(t, d.do("GET", base+"/marks", nil), 200); !strings.Contains(string(r.raw), `"note":"gloomy"`) || !strings.Contains(string(r.raw), `"color":"blue"`) {
		t.Fatalf("marks: %s", r.raw)
	}

	// A PDF: its marks are page boxes; a text file is not for the reader.
	pbase := "/api/v1/reader/" + itoa(pdfID)
	if r := must(t, d.do("POST", pbase+"/open", nil), 200); r.body["kind"] != "pdf" || r.body["chapters"] != nil {
		t.Fatalf("pdf: %s", r.raw)
	}
	must(t, d.do("POST", pbase+"/marks", map[string]any{"anchor": map[string]any{"page": 1, "rects": [][]float64{{0.1, 0.1, 0.5, 0.12}}}, "quote": "Hello"}), 201)
	must(t, d.do("PUT", pbase+"/progress", map[string]any{"position": map[string]any{"page": 1, "at": 0}, "percent": 100, "title": "The PDF's own title"}), 200)
	// A PDF's zoom is kept with its place: a factor in the range or a fit.
	must(t, d.do("PUT", pbase+"/progress", map[string]any{"position": map[string]any{"page": 1, "at": 0, "zoom": 2.5}, "percent": 100}), 200)
	must(t, d.do("PUT", pbase+"/progress", map[string]any{"position": map[string]any{"page": 1, "at": 0, "zoom": "width"}, "percent": 100}), 200)
	for _, z := range []any{9, 0.1, "huge", true} {
		must(t, d.do("PUT", pbase+"/progress", map[string]any{"position": map[string]any{"page": 1, "at": 0, "zoom": z}, "percent": 100}), 422)
	}
	if r := must(t, d.do("POST", pbase+"/open", nil), 200); r.body["progress"].(map[string]any)["position"].(map[string]any)["zoom"] != "width" {
		t.Fatalf("zoom not kept: %s", r.raw)
	}
	must(t, d.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"chapter": 1, "at": 0.5, "zoom": 2}, "percent": 75}), 422)
	must(t, d.do("PUT", pbase+"/progress", map[string]any{"position": map[string]any{"page": 1, "at": 0}, "percent": 100, "title": "The PDF's own title"}), 200)
	must(t, d.do("GET", pbase+"/chapters/0", nil), 422)
	must(t, d.do("POST", "/api/v1/reader/"+itoa(txtID)+"/open", nil), 422)

	lib := must(t, d.do("GET", "/api/v1/reader/library", nil), 200)
	items := lib.body["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["title"] != "The PDF's own title" || items[1].(map[string]any)["marks"].(float64) != 1 {
		t.Fatalf("library: %s", lib.raw)
	}

	// Eve, with no share: the file, its chapters, pictures, progress and
	// marks are not found; dan's mark cannot be changed or removed.
	for _, r := range []resp{
		ev.do("POST", base+"/open", nil),
		ev.do("GET", base+"/chapters/0", nil),
		ev.do("GET", base+"/resource?path="+q("OPS/p.png"), nil),
		ev.do("GET", base+"/marks", nil),
		ev.do("PUT", base+"/progress", map[string]any{"position": map[string]any{"chapter": 0, "at": 0}, "percent": 1}),
		ev.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 0, "start": 0, "end": 1}, "quote": "I"}),
		ev.do("PUT", base+"/marks/"+itoa(mid), map[string]any{"note": "mine now", "color": "pink"}),
		ev.do("DELETE", base+"/marks/"+itoa(mid), nil),
	} {
		if r.status != 404 {
			t.Fatalf("eve reached dan's book: %d %s", r.status, r.raw)
		}
	}
	if r := must(t, ev.do("GET", "/api/v1/reader/library", nil), 200); len(r.body["items"].([]any)) != 0 {
		t.Fatalf("eve's library: %s", r.raw)
	}

	// Shared read-only: eve reads it, with her own progress and no sight of
	// dan's marks; her mark is hers alone.
	s := shareTo(t, d, map[string]any{"path": "/book.epub", "type": "user", "withId": eve.ID, "permissions": 1})
	o = must(t, ev.do("POST", base+"/open", nil), 200)
	if len(o.body["marks"].([]any)) != 0 || o.body["progress"].(map[string]any)["percent"].(float64) != 0 {
		t.Fatalf("eve sees dan's marks or progress: %s", o.raw)
	}
	must(t, ev.do("GET", base+"/chapters/1", nil), 200)
	must(t, ev.do("POST", base+"/marks", map[string]any{"anchor": map[string]any{"chapter": 1, "start": 0, "end": 3}, "quote": "The"}), 201)
	if r := must(t, d.do("GET", base+"/marks", nil), 200); len(r.body["marks"].([]any)) != 1 {
		t.Fatalf("dan sees eve's mark: %s", r.raw)
	}
	must(t, ev.do("DELETE", base+"/marks/"+itoa(mid), nil), 404)

	// Unshared: gone from eve's reach and her Library.
	must(t, d.do("DELETE", "/api/v1/shares/"+itoa(int64(s.body["id"].(float64))), nil), 204)
	must(t, ev.do("POST", base+"/open", nil), 404)
	if r := must(t, ev.do("GET", "/api/v1/reader/library", nil), 200); len(r.body["items"].([]any)) != 0 {
		t.Fatalf("eve's library after unsharing: %s", r.raw)
	}

	// Removing from the Library keeps the marks; removing a mark works.
	must(t, d.do("DELETE", base, nil), 204)
	if r := must(t, d.do("GET", "/api/v1/reader/library", nil), 200); len(r.body["items"].([]any)) != 1 {
		t.Fatalf("library after forgetting: %s", r.raw)
	}
	must(t, d.do("DELETE", base+"/marks/"+itoa(mid), nil), 204)
	must(t, d.do("DELETE", base+"/marks/"+itoa(mid), nil), 404)

	// Read aloud is off without LiteLLM, and says so.
	if r := d.do("POST", "/api/v1/reader/speech", map[string]any{"text": "Hello."}); r.status != 503 || r.code() != "speech_off" {
		t.Fatalf("speech without LiteLLM: %d %s", r.status, r.raw)
	}
	// The reading theme starts on Auto (Hearth's own light or dark), is
	// kept once chosen, and Auto can be chosen again.
	if r := must(t, d.do("GET", "/api/v1/me/reader", nil), 200); r.body["speech"] != false || r.body["theme"] != "auto" {
		t.Fatalf("settings: %s", r.raw)
	}
	set := map[string]any{"model": "instance", "voice": "", "speed": 1, "theme": "light", "fontSize": 18, "width": "normal"}
	if r := must(t, d.do("PUT", "/api/v1/me/reader", set), 200); r.body["theme"] != "light" {
		t.Fatalf("an explicit Light: %s", r.raw)
	}
	if r := must(t, d.do("GET", "/api/v1/me/reader", nil), 200); r.body["theme"] != "light" {
		t.Fatalf("an explicit Light not kept: %s", r.raw)
	}
	set["theme"] = "auto"
	if r := must(t, d.do("PUT", "/api/v1/me/reader", set), 200); r.body["theme"] != "auto" {
		t.Fatalf("Auto again: %s", r.raw)
	}
	set["theme"] = "night"
	must(t, d.do("PUT", "/api/v1/me/reader", set), 422)
}

// TestReaderSpeech: read aloud goes to LiteLLM's /audio/speech with the
// admins' model and voice, or the person's own, and the audio comes back
// as it is; the admins choose among the models LiteLLM lists as speech.
// A model of a known family (by its litellm_params.model) lists its
// voices and takes only those; any other model's typed voice is tried
// once when saved, and refused when the model refuses it. Play sample
// reads a fixed sentence; Gemini's speech is asked for as WAV.
func TestReaderSpeech(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]string
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"openrouter-kokoro-82m-tts","litellm_params":{"model":"openai/hexgrad/kokoro-82m"},"model_info":{"mode":"audio_speech"}},
				{"model_name":"other-tts","litellm_params":{"model":"openai/acme/voice-9"},"model_info":{"mode":"audio_speech"}},
				{"model_name":"gem-tts","litellm_params":{"model":"gemini/gemini-2.5-flash-preview-tts"},"model_info":{"mode":"audio_speech"}},
				{"model_name":"whisper","model_info":{"mode":"audio_transcription"}}]}`))
		case "/audio/speech":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			got = append(got, body)
			mu.Unlock()
			if body["voice"] == "bad" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"litellm.BadRequestError: OpenAIException - Voice 'bad' is not available. Available voices: af_heart\n\nLiteLLM: model group x"}}`))
				return
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = io.WriteString(w, "ID3 audio of "+body["input"])
		}
	}))
	defer llm.Close()
	calls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(got)
	}
	last := func() map[string]string {
		mu.Lock()
		defer mu.Unlock()
		return got[len(got)-1]
	}
	e := newEnv(t, func(c *config.Config) { c.LiteLLM = config.LiteLLM{URL: llm.URL, Key: "sk-test"} })
	e.user("ada", true, "user")
	a := e.client()
	must(t, a.signin("ada", pw), 200)

	res, b := a.raw("POST", "/api/v1/reader/speech", strings.NewReader(`{"text":"Call me Ishmael."}`), map[string]string{"Content-Type": "application/json"})
	if res.StatusCode != 200 || string(b) != "ID3 audio of Call me Ishmael." || res.Header.Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("speech: %d %q", res.StatusCode, b)
	}
	if got[0]["model"] != "openrouter-kokoro-82m-tts" || got[0]["voice"] != "af_heart" || got[0]["response_format"] != "mp3" {
		t.Fatalf("sent %v", got[0])
	}
	// The models with their voices: Kokoro's and Gemini's known, the
	// other typed.
	r := must(t, a.do("GET", "/api/v1/reader/models", nil), 200)
	var listed struct {
		Models []struct {
			Name   string
			Voices []struct{ ID, Label string }
		}
	}
	if err := json.Unmarshal(r.raw, &listed); err != nil || len(listed.Models) != 3 {
		t.Fatalf("models: %s", r.raw)
	}
	byName := map[string]int{}
	for _, m := range listed.Models {
		byName[m.Name] = len(m.Voices)
	}
	if byName["openrouter-kokoro-82m-tts"] != 54 || byName["gem-tts"] != 30 || byName["other-tts"] != 0 {
		t.Fatalf("voices: %v", byName)
	}
	if v := listed.Models[slices.IndexFunc(listed.Models, func(m struct {
		Name   string
		Voices []struct{ ID, Label string }
	}) bool {
		return m.Name == "openrouter-kokoro-82m-tts"
	})].Voices[0]; v.ID != "af_heart" || v.Label != "Heart, American English, woman" {
		t.Fatalf("first Kokoro voice: %+v", v)
	}

	// Admins: only speech models, and only their voices.
	if r := must(t, a.do("GET", "/api/v1/admin/reader", nil), 200); len(r.body["models"].([]any)) != 3 {
		t.Fatalf("admin: %s", r.raw)
	}
	must(t, a.do("PUT", "/api/v1/admin/reader", map[string]any{"model": "whisper", "voice": "x"}), 422)
	if r := a.do("PUT", "/api/v1/admin/reader", map[string]any{"model": "openrouter-kokoro-82m-tts", "voice": "nova"}); r.status != 422 || r.code() != "bad_voice" {
		t.Fatalf("a voice Kokoro has not: %d %s", r.status, r.raw)
	}
	// A typed voice is tried once: refused when the model refuses it,
	// kept when it speaks.
	n := calls()
	if r := a.do("PUT", "/api/v1/admin/reader", map[string]any{"model": "other-tts", "voice": "bad"}); r.status != 422 || r.code() != "voice_refused" || !strings.Contains(string(r.raw), "Available voices: af_heart") {
		t.Fatalf("a refused typed voice: %d %s", r.status, r.raw)
	}
	must(t, a.do("PUT", "/api/v1/admin/reader", map[string]any{"model": "other-tts", "voice": "nova"}), 200)
	if calls() != n+2 || last()["voice"] != "nova" {
		t.Fatalf("typed voices tried: %d calls, last %v", calls()-n, last())
	}
	// Saving it again unchanged asks nothing of the model.
	must(t, a.do("PUT", "/api/v1/admin/reader", map[string]any{"model": "other-tts", "voice": "nova"}), 200)
	if calls() != n+2 {
		t.Fatalf("an unchanged voice was tried again")
	}

	// A person: their own model and voice, checked the same way.
	must(t, a.do("PUT", "/api/v1/me/reader", map[string]any{"model": "openrouter-kokoro-82m-tts", "voice": "", "speed": 1.25, "theme": "sepia", "fontSize": 20, "width": "wide"}), 422)
	if r := a.do("PUT", "/api/v1/me/reader", map[string]any{"model": "openrouter-kokoro-82m-tts", "voice": "bad", "speed": 1.25, "theme": "sepia", "fontSize": 20, "width": "wide"}); r.code() != "bad_voice" {
		t.Fatalf("own voice not Kokoro's: %d %s", r.status, r.raw)
	}
	r = must(t, a.do("PUT", "/api/v1/me/reader", map[string]any{"model": "openrouter-kokoro-82m-tts", "voice": "bm_george", "speed": 1.25, "theme": "sepia", "fontSize": 20, "width": "wide"}), 200)
	if r.body["defaultModel"] != "other-tts" || r.body["voice"] != "bm_george" || r.body["theme"] != "sepia" || r.body["speed"].(float64) != 1.25 {
		t.Fatalf("settings: %s", r.raw)
	}
	// The reading view saving its colours keeps the voice and asks
	// nothing of the model.
	n = calls()
	must(t, a.do("PUT", "/api/v1/me/reader", map[string]any{"model": "openrouter-kokoro-82m-tts", "voice": "bm_george", "speed": 1, "theme": "dark", "fontSize": 20, "width": "wide"}), 200)
	if calls() != n {
		t.Fatalf("a colour change reached LiteLLM")
	}
	must(t, a.do("POST", "/api/v1/reader/speech", map[string]any{"text": "Hello."}), 200)
	if last()["voice"] != "bm_george" {
		t.Fatalf("own voice not used: %v", last())
	}

	// Play sample: the fixed sentence in the voice asked for; Gemini's
	// as WAV; a refusal reaches the person, LiteLLM's advice cut off.
	res, b = a.raw("POST", "/api/v1/reader/voices/sample", strings.NewReader(`{"model":"gem-tts","voice":"Kore"}`), map[string]string{"Content-Type": "application/json"})
	if res.StatusCode != 200 || string(b) != "ID3 audio of "+reader.SampleText {
		t.Fatalf("sample: %d %q", res.StatusCode, b)
	}
	if l := last(); l["model"] != "gem-tts" || l["voice"] != "Kore" || l["response_format"] != "wav" {
		t.Fatalf("sample sent %v", l)
	}
	if r := a.do("POST", "/api/v1/reader/voices/sample", map[string]any{"model": "other-tts", "voice": "bad"}); r.status != 502 || !strings.Contains(string(r.raw), "Available voices: af_heart") || strings.Contains(string(r.raw), "model group") {
		t.Fatalf("refusal: %d %s", r.status, r.raw)
	}
	must(t, a.do("POST", "/api/v1/reader/voices/sample", map[string]any{"model": "whisper", "voice": "x"}), 422)
	must(t, a.do("POST", "/api/v1/reader/speech", map[string]any{"text": strings.Repeat("a", 2001)}), 422)
}
