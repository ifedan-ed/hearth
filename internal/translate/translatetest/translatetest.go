// Package translatetest is a stand-in for LibreTranslate, for tests only:
// the Go tests (internal/translate, internal/httpapi) and the browser
// tests' server (scripts/standin-translate). Its answers follow one rule,
// each text tagged with its target and source ("[fr<en] The fox."), so a
// test can tell what was asked from what came back.
package translatetest

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Languages is the /languages answer: English, Spanish and French, each
// to the other two.
const Languages = `[{"code":"en","name":"English","targets":["es","fr"]},{"code":"es","name":"Spanish","targets":["en","fr"]},{"code":"fr","name":"French","targets":["en","es"]}]`

// Server answers /translate and /languages.
type Server struct {
	mu sync.Mutex
	// Got are the /translate requests' bodies, in order.
	Got []map[string]any
	// Refuse, when set, is the error every /translate answers (400).
	Refuse string
	// Langs replaces Languages when set.
	Langs string
	// Delay holds each /translate answer back, so a stream is seen
	// arriving in parts.
	Delay time.Duration
}

// Set changes the server's answers (Refuse, Langs, Delay) while it runs.
func (s *Server) Set(f func(*Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// Requests are the /translate requests so far.
func (s *Server) Requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.Got...)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	langs, refuse, delay := s.Langs, s.Refuse, s.Delay
	s.mu.Unlock()
	switch r.URL.Path {
	case "/languages":
		if langs == "" {
			langs = Languages
		}
		_, _ = w.Write([]byte(langs))
		return
	case "/translate":
	default:
		http.NotFound(w, r)
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.Got = append(s.Got, body)
	s.mu.Unlock()
	time.Sleep(delay)
	w.Header().Set("Content-Type", "application/json")
	if refuse != "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": refuse})
		return
	}
	tag := "[" + str(body["target"]) + "<" + str(body["source"]) + "] "
	var out []string
	switch q := body["q"].(type) {
	case []any:
		for _, t := range q {
			out = append(out, tag+str(t))
		}
	case string:
		_ = json.NewEncoder(w).Encode(map[string]any{"translatedText": tag + q})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"translatedText": out})
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
