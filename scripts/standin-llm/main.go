// Command standin-llm serves the stand-in model (internal/llm/llmtest) on
// an address, for the browser tests (scripts/e2e-server.sh): a LiteLLM
// look-alike whose answers follow fixed rules, streamed a word at a time
// so the tests see an answer being written. Its key is llmtest.Key.
//
//	go run ./scripts/standin-llm 127.0.0.1:18940
//
// For the Copilot's evaluation (scripts/eval-copilot.sh), embeddings can
// come from the real LiteLLM while the chat stays the stand-in's: with
// STANDIN_EMBED_UPSTREAM (LiteLLM's address), STANDIN_EMBED_KEY_FILE (a
// key for it) and STANDIN_EMBED_MODELS (its embedding models' names,
// comma-separated), /v1/embeddings is passed on to it and /model/info
// lists those models as embedding models.
package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"hearth/internal/llm/llmtest"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: standin-llm ADDRESS")
	}
	s := llmtest.New()
	s.SetDelay(25 * time.Millisecond)
	if up := os.Getenv("STANDIN_EMBED_UPSTREAM"); up != "" {
		target, err := url.Parse(up)
		if err != nil {
			log.Fatal(err)
		}
		key, err := os.ReadFile(os.Getenv("STANDIN_EMBED_KEY_FILE"))
		if err != nil {
			log.Fatal("STANDIN_EMBED_KEY_FILE: ", err)
		}
		proxy := httputil.NewSingleHostReverseProxy(target)
		auth := "Bearer " + strings.TrimSpace(string(key))
		next := proxy.Director
		proxy.Director = func(r *http.Request) {
			next(r)
			r.Host = target.Host
			r.Header.Set("Authorization", auth)
		}
		s.Embed = proxy
		s.ExtraModels = map[string]string{}
		for _, m := range strings.Split(os.Getenv("STANDIN_EMBED_MODELS"), ",") {
			if m = strings.TrimSpace(m); m != "" {
				s.ExtraModels[m] = "embedding"
			}
		}
	}
	log.Fatal(http.ListenAndServe(os.Args[1], s))
}
