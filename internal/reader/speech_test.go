package reader

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A sentence whose audio never ends gives its place back in time, for the
// next one waiting.
func TestSpeechPlaceIsGivenBack(t *testing.T) {
	was := SpeechTime
	SpeechTime = 200 * time.Millisecond
	t.Cleanup(func() { SpeechTime = was })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/model/info" {
			_, _ = io.WriteString(w, `{"data":[{"model_name":"m","model_info":{"mode":"audio_speech"}}]}`)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = io.WriteString(w, "ID3")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	s := &Service{tts: newSpeech(srv.URL, "k"), log: slog.New(slog.DiscardHandler), slots: make(chan struct{}, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range 2 {
		a, err := s.speak(ctx, "m", "v", "Hello.")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(a.Body); err == nil || string(got) != "ID3" {
			t.Errorf("read %q, %v: want what came, and the end of its time", got, err)
		}
		_ = a.Body.Close()
	}
	if ctx.Err() != nil {
		t.Error("the place was kept")
	}
}
