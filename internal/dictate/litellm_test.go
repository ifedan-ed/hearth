package dictate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// standIn is a stand-in LiteLLM: /model/info with two speech models and
// an embedding model, and /audio/transcriptions answering with fixed
// text, or with an error for the model named "broke".
type standIn struct {
	srv        *httptest.Server
	infoCalls  int
	lastForm   map[string]string
	lastAudio  []byte
	transcript string
}

func newStandIn(t *testing.T) *standIn {
	s := &standIn{transcript: "hello comma world full stop"}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			http.Error(w, `{"error":{"message":"bad key"}}`, 401)
			return
		}
		switch r.URL.Path {
		case "/model/info":
			s.infoCalls++
			_, _ = io.WriteString(w, `{"data":[
				{"model_name":"whisper","model_info":{"mode":"audio_transcription"}},
				{"model_name":"bge","model_info":{"mode":"embedding"}},
				{"model_name":"broke","model_info":{"mode":"audio_transcription"}},
				{"model_name":"whisper","model_info":{"mode":"audio_transcription"}}]}`)
		case "/audio/transcriptions":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			s.lastForm = map[string]string{}
			for k, v := range r.MultipartForm.Value {
				s.lastForm[k] = v[0]
			}
			f, h, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			s.lastForm["file.type"] = h.Header.Get("Content-Type")
			s.lastAudio, _ = io.ReadAll(f)
			if s.lastForm["model"] == "broke" {
				w.WriteHeader(402)
				_, _ = io.WriteString(w, `{"error":{"message":"litellm.PaymentRequiredError: DeepgramException - {\"err_code\":\"ASR_PAYMENT_REQUIRED\",\"err_msg\":\"Project does not have enough credits.\"}\n\nLiteLLM: model group 'broke' failed with the error above and no fallback model group was found"}}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"text": s.transcript})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func TestModelsListsSpeechModelsOnce(t *testing.T) {
	s := newStandIn(t)
	c := newLiteLLM(s.srv.URL+"/", "key")
	for range 2 {
		m, err := c.Models(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(m, ",") != "broke,whisper" {
			t.Fatalf("models %v", m)
		}
	}
	if s.infoCalls != 1 {
		t.Fatalf("asked LiteLLM %d times, want once while the list is fresh", s.infoCalls)
	}
	// A wrong key is an error, never an empty list.
	if _, err := newLiteLLM(s.srv.URL, "wrong").Models(context.Background()); err == nil {
		t.Fatal("a refused /model/info gave no error")
	}
}

func TestTranscribeSendsTheAudioAndModel(t *testing.T) {
	s := newStandIn(t)
	c := newLiteLLM(s.srv.URL, "key")
	wav := fakeWAV(100)
	text, err := c.Transcribe(context.Background(), "whisper", "fr", wav)
	if err != nil || text != s.transcript {
		t.Fatalf("got %q, %v", text, err)
	}
	if s.lastForm["model"] != "whisper" || s.lastForm["language"] != "fr" || s.lastForm["file.type"] != "audio/wav" || string(s.lastAudio) != string(wav) {
		t.Fatalf("sent %v (%d bytes)", s.lastForm, len(s.lastAudio))
	}
	_, err = c.Transcribe(context.Background(), "broke", "en", wav)
	var me *modelError
	if !errors.As(err, &me) || me.Status != 402 || me.Reason != "Project does not have enough credits." {
		t.Fatalf("model error: %#v", err)
	}
}

// fakeWAV is a RIFF/WAVE header and n bytes of silence.
func fakeWAV(n int) []byte {
	b := make([]byte, 44+n)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	return b
}

// TestRealLiteLLM sends a short recorded sentence (web/e2e/fixtures/
// dictate.wav) through the real LiteLLM, proving the path end to end.
// It runs only with DICTATE_LITELLM_URL and DICTATE_LITELLM_KEY_FILE set
// (and DICTATE_LITELLM_MODEL, the model to try); it calls a paid model.
func TestRealLiteLLM(t *testing.T) {
	url, keyFile, model := os.Getenv("DICTATE_LITELLM_URL"), os.Getenv("DICTATE_LITELLM_KEY_FILE"), os.Getenv("DICTATE_LITELLM_MODEL")
	if url == "" || keyFile == "" || model == "" {
		t.Skip("DICTATE_LITELLM_URL, DICTATE_LITELLM_KEY_FILE and DICTATE_LITELLM_MODEL not set")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile("../../web/e2e/fixtures/dictate.wav")
	if err != nil {
		t.Fatal(err)
	}
	c := newLiteLLM(url, strings.TrimSpace(string(key)))
	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("speech models: %v", models)
	start := time.Now()
	raw, err := c.Transcribe(context.Background(), model, "en", wav)
	if err != nil {
		t.Fatal(err)
	}
	text := ApplyCommands(raw)
	t.Logf("%s in %v: %q -> %q", model, time.Since(start).Round(time.Millisecond), raw, text)
	for _, want := range []string{"Adams", "stable.\n\nIs the echo booked?"} {
		if !strings.Contains(text, want) {
			t.Errorf("text %q lacks %q", text, want)
		}
	}
}
