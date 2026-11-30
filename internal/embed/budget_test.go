package embed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// provider is a LiteLLM in front of a provider with Cloudflare's limits:
// it counts each text's tokens as perRune a character (plus the marks),
// refuses a call whose texts come to more than callLimit with Cloudflare's
// HTTP 400, and a text over textLimit the same way. Each vector is the
// text's length in characters, so order and cuts can be checked.
type provider struct {
	perRune              int
	callLimit, textLimit int
	maxInputTokens       string // /model/info's max_input_tokens ("null" by default)
	refuseOther          bool   // answer every call with a 400 that is not about size

	mu       sync.Mutex
	calls    int // embeddings calls answered with vectors
	refused  int // calls refused for size
	longest  int // most characters seen in one text
	infoHits int
}

func (p *provider) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch r.URL.Path {
		case "/model/info":
			p.infoHits++
			mit := p.maxInputTokens
			if mit == "" {
				mit = "null"
			}
			fmt.Fprintf(w, `{"data":[{"model_name":"embedder","model_info":{"mode":"embedding","max_input_tokens":%s}}]}`, mit)
		case "/v1/embeddings":
			var in struct {
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if p.refuseOther {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
				return
			}
			total := 0
			for _, s := range in.Input {
				n := utf8.RuneCountInString(s)
				p.longest = max(p.longest, n)
				tok := n*p.perRune + marks
				total += tok
				if p.textLimit > 0 && tok > p.textLimit {
					p.refused++
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprintf(w, `{"error":{"message":"AiError: input too long: %d tokens"}}`, tok)
					return
				}
			}
			if total > p.callLimit {
				p.refused++
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":{"message":"litellm.BadRequestError: AiError: Max context reached %d tokens but model supports only %d"}}`, total, p.callLimit)
				return
			}
			p.calls++
			data := make([]map[string]any, len(in.Input))
			for i, s := range in.Input {
				data[i] = map[string]any{"index": i, "embedding": []float32{float32(utf8.RuneCountInString(s)), 1}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// texts are n distinct texts of size characters each, with a non-ASCII
// letter so characters and bytes differ.
func texts(n, size int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = cut(strings.Repeat(fmt.Sprintf("é%d ", i), size), size)
	}
	return out
}

func TestPack(t *testing.T) {
	// The token budget closes a call before the count does.
	got := pack(texts(10, 998), 3000) // 1000 estimated tokens each
	if len(got) != 4 || got[0] != [2]int{0, 3} || got[3] != [2]int{9, 10} {
		t.Fatalf("token budget: %v", got)
	}
	// The count closes it for short texts.
	got = pack(texts(70, 10), 1_000_000)
	if len(got) != 3 || got[0] != [2]int{0, Batch} || got[2] != [2]int{2 * Batch, 70} {
		t.Fatalf("count: %v", got)
	}
	// A text over the budget alone goes alone, never as an empty call.
	got = pack([]string{"a", strings.Repeat("x", 5000), "b"}, 1000)
	if len(got) != 3 || got[1] != [2]int{1, 2} {
		t.Fatalf("one big: %v", got)
	}
	if pack(nil, 1000) != nil {
		t.Fatal("nothing to pack")
	}
}

func TestEstimateAboveRealCount(t *testing.T) {
	// The estimate must not fall under a real count: one token a
	// character is the worst a model's tokenizer does (bge-m3 counted
	// 2 490 tokens for 2 600 symbols, 682 for 2 600 characters of
	// English).
	if Estimate(strings.Repeat("!", 2600)) < 2490+marks || Estimate("") != marks {
		t.Fatal("estimate under the measured count")
	}
	if cut("héllo", 2) != "hé" || cut("hé", 5) != "hé" || cut("hé", 0) != "" {
		t.Fatal("cut by characters")
	}
}

// The incident of 2026-11-27: thirty-two dense parts came to more than
// Cloudflare's 60 000 tokens a call. Packed to the budget, none is refused.
func TestEmbedStaysUnderCallLimit(t *testing.T) {
	p := &provider{perRune: 1, callLimit: DefaultRequest, textLimit: DefaultInput}
	srv := p.serve(t)
	in := texts(100, 2600)
	vecs, err := New(srv.URL, "key", "embedder", 2).Embed(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if p.refused != 0 {
		t.Fatalf("%d calls refused", p.refused)
	}
	// 2 602 estimated tokens each, 54 000 a call: 20 a call, 5 calls.
	if p.calls != 5 {
		t.Fatalf("calls: %d", p.calls)
	}
	for i := range in {
		if vecs[i][0] != 2600 {
			t.Fatalf("vector %d: %v", i, vecs[i])
		}
	}
	if p.infoHits != 1 {
		t.Fatalf("/model/info read %d times", p.infoHits)
	}
}

// A text over the model's input limit is cut to it before it is sent,
// with the limit from /model/info when LiteLLM gives one.
func TestEmbedCutsLongText(t *testing.T) {
	for _, tc := range []struct {
		info  string
		limit int
	}{{"null", DefaultInput}, {"512", 512}} {
		p := &provider{perRune: 1, callLimit: DefaultRequest, textLimit: tc.limit, maxInputTokens: tc.info}
		srv := p.serve(t)
		vecs, err := New(srv.URL, "key", "embedder", 2).Embed(context.Background(), []string{strings.Repeat("ü", 20000), "short"})
		if err != nil {
			t.Fatalf("%s: %v", tc.info, err)
		}
		want := int(float64(tc.limit)*margin) - marks
		if p.refused != 0 || p.longest != want || vecs[0][0] != float32(want) || vecs[1][0] != 5 {
			t.Fatalf("%s: refused %d, longest %d (want %d), vectors %v", tc.info, p.refused, p.longest, want, vecs)
		}
	}
}

// A provider that counts more tokens than the estimate refuses a call:
// the call is halved until each half passes, the limit it names is taken,
// and every vector still lands in its place.
func TestEmbedSplitsRefusedCall(t *testing.T) {
	p := &provider{perRune: 3, callLimit: 20000}
	srv := p.serve(t)
	c := New(srv.URL, "key", "embedder", 2)
	in := texts(40, 1500) // 4 502 tokens each to the provider
	vecs, err := c.Embed(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if p.refused == 0 {
		t.Fatal("the provider refused nothing: the test proves nothing")
	}
	for i := range in {
		if vecs[i][0] != 1500 {
			t.Fatalf("vector %d: %v", i, vecs[i])
		}
	}
	if _, req := c.lim.budgets(); req != int(20000*margin) {
		t.Fatalf("named limit not taken: %d", req)
	}
	if !c.Healthy() {
		t.Fatal("unhealthy after the calls passed")
	}
}

// One text refused alone is halved, its start embedded.
func TestEmbedHalvesRefusedText(t *testing.T) {
	p := &provider{perRune: 4, callLimit: DefaultRequest, textLimit: 4000}
	srv := p.serve(t)
	vecs, err := New(srv.URL, "key", "embedder", 2).Embed(context.Background(), []string{strings.Repeat("a", 3000)})
	if err != nil {
		t.Fatal(err)
	}
	// 3000 → 1500 → 750 characters (3 002 tokens to the provider).
	if vecs[0][0] != 750 || p.refused != 2 {
		t.Fatalf("vector %v, refused %d", vecs[0], p.refused)
	}
}

// A refusal that is not about size is not retried in pieces.
func TestEmbedOtherRefusal(t *testing.T) {
	p := &provider{perRune: 1, callLimit: DefaultRequest, refuseOther: true}
	srv := p.serve(t)
	_, err := New(srv.URL, "key", "embedder", 2).Embed(context.Background(), texts(10, 100))
	if !errors.Is(err, ErrModel) || errors.As(err, new(tooLong)) {
		t.Fatalf("err: %v", err)
	}
}

func TestOver(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{400, "Max context reached 63424 tokens but model supports only 60000", true},
		{413, "The estimated number of input and maximum output tokens (65084) exceeded this model context window limit (60000).", true},
		{400, "This model's maximum context length is 8192 tokens", true},
		{400, "model not found", false},
		{500, "context", false},
	} {
		if got := over(tc.status, []byte(tc.body)); got != tc.want {
			t.Errorf("%d %q: %v", tc.status, tc.body, got)
		}
	}
	var l limits
	l.lower([]byte("exceeded this model context window limit (60000)"))
	if _, req := l.budgets(); req != int(DefaultRequest*margin) || l.request.Load() != 0 {
		t.Fatal("the default is not raised or set by an equal limit")
	}
	l.lower([]byte("maximum context length is 8192 tokens"))
	l.lower([]byte("supports only 30000"))
	if l.request.Load() != 8192 {
		t.Fatalf("lowest named limit kept: %d", l.request.Load())
	}
}
