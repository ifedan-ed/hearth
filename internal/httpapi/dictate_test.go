package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"hearth/internal/config"
)

// speechStandIn is a stand-in LiteLLM with two speech models: "fast"
// answers with fixed words, "broke" fails as a provider out of credit
// does. It counts the pieces it was sent.
func speechStandIn(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var pieces atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/model/info":
			_, _ = io.WriteString(w, `{"data":[{"model_name":"fast","model_info":{"mode":"audio_transcription"}},
				{"model_name":"broke","model_info":{"mode":"audio_transcription"}},
				{"model_name":"bge","model_info":{"mode":"embedding"}}]}`)
		case "/audio/transcriptions":
			pieces.Add(1)
			if r.FormValue("model") == "broke" {
				w.WriteHeader(402)
				_, _ = io.WriteString(w, `{"error":{"message":"litellm.PaymentRequiredError: DeepgramException - {\"err_msg\":\"No credits.\"}"}}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"text": "Hello comma world full stop new line " + r.FormValue("language")})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &pieces
}

func wavBytes(n int) []byte {
	b := make([]byte, 44+n)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	return b
}

// Dictate end to end on a stand-in LiteLLM: the admins' model, a
// person's own model and language, a piece of speech as text with the
// commands applied, the errors people see, and the microphone allowed on
// Hearth's own pages.
func TestDictate(t *testing.T) {
	llm, pieces := speechStandIn(t)
	e := newEnv(t, func(c *config.Config) { c.LiteLLM = config.LiteLLM{URL: llm.URL, Key: "key"} })
	e.user("root", true, "user")
	e.user("ada", false, "user")
	admin, ada, nobody := e.client(), e.client(), e.client()
	must(t, admin.signin("root", pw), 200)
	must(t, ada.signin("ada", pw), 200)

	// The default model is a stored value, as the migration wrote it.
	a := must(t, admin.do("GET", "/api/v1/admin/dictate", nil), 200).body
	if a["model"] != "groq-whisper-large-v3-turbo" || len(a["models"].([]any)) != 2 {
		t.Fatalf("admin settings: %v", a)
	}
	// Only a model LiteLLM offers, and only admins.
	must(t, admin.do("PUT", "/api/v1/admin/dictate", map[string]string{"model": "nope"}), 422)
	must(t, ada.do("PUT", "/api/v1/admin/dictate", map[string]string{"model": "fast"}), 403)
	must(t, admin.do("PUT", "/api/v1/admin/dictate", map[string]string{"model": "fast"}), 200)

	s := must(t, ada.do("GET", "/api/v1/me/dictate", nil), 200).body
	if s["enabled"] != true || s["model"] != "instance" || s["defaultModel"] != "fast" || s["language"] != "en" {
		t.Fatalf("personal settings: %v", s)
	}
	must(t, nobody.do("GET", "/api/v1/me/dictate", nil), 401)

	// A piece of speech, with the admins' model and English.
	r := must(t, ada.do("POST", "/api/v1/dictate/transcribe", wavBytes(3200)), 200).body
	if r["text"] != "Hello, world.\nEn" {
		t.Fatalf("text %q", r["text"])
	}
	// Their own language.
	must(t, ada.do("PUT", "/api/v1/me/dictate", map[string]string{"model": "instance", "language": "xx"}), 422)
	must(t, ada.do("PUT", "/api/v1/me/dictate", map[string]string{"model": "gone", "language": "fr"}), 422)
	must(t, ada.do("PUT", "/api/v1/me/dictate", map[string]string{"model": "instance", "language": "fr"}), 200)
	if r := must(t, ada.do("POST", "/api/v1/dictate/transcribe", wavBytes(3200)), 200).body; !strings.HasSuffix(r["text"].(string), "\nFr") {
		t.Fatalf("language not sent: %q", r["text"])
	}

	// A model that fails says which and why.
	must(t, ada.do("PUT", "/api/v1/me/dictate", map[string]string{"model": "broke", "language": "en"}), 200)
	f := must(t, ada.do("POST", "/api/v1/dictate/transcribe", wavBytes(3200)), 502)
	if f.code() != "model_failed" || !strings.Contains(f.body["message"].(string), "broke failed: No credits.") {
		t.Fatalf("model failure: %s", f.raw)
	}

	// Only WAV, only up to 1 MB, and never sent on.
	before := pieces.Load()
	must(t, ada.do("POST", "/api/v1/dictate/transcribe", []byte("not audio at all, just some words here to pass the header length")), 422)
	must(t, ada.do("POST", "/api/v1/dictate/transcribe", wavBytes(1<<20)), 413)
	must(t, nobody.do("POST", "/api/v1/dictate/transcribe", wavBytes(3200)), 401)
	if pieces.Load() != before {
		t.Fatal("refused audio reached the model")
	}

	// The page may use the microphone; frames may not.
	res, _ := ada.get("/")
	if pp := res.Header.Get("Permissions-Policy"); !strings.Contains(pp, "microphone=(self)") {
		t.Fatalf("Permissions-Policy %q", pp)
	}
}

// Without LiteLLM, Dictate says it is off and the microphone is not
// offered.
func TestDictateOff(t *testing.T) {
	e := newEnv(t)
	e.user("ada", false, "user")
	ada := e.client()
	must(t, ada.signin("ada", pw), 200)
	if s := must(t, ada.do("GET", "/api/v1/me/dictate", nil), 200).body; s["enabled"] != false {
		t.Fatalf("settings: %v", s)
	}
	if r := must(t, ada.do("POST", "/api/v1/dictate/transcribe", wavBytes(3200)), 503); r.code() != "dictate_off" {
		t.Fatalf("off: %s", r.raw)
	}
}
