// Package embed asks LiteLLM, the only way Hearth reaches a model, for
// embeddings: the vectors that let text be found by meaning. The content
// index (internal/index) uses it with the admins' one model setting;
// the HTTP details, batching and the check that a model really is an
// embedding model live here.
//
// The model is one explicit setting of the caller: when it is missing,
// or is not an embedding model, the client says so and never picks
// another.
//
// Each call is packed to the model's token limits (budget.go): a
// provider limits the tokens of one call as well as of one text, and a
// call over either is refused whole.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"hearth/internal/telemetry"
)

// Batch is the most texts one embeddings call holds; the token budget
// (budget.go) usually closes a call first.
const Batch = 32

// ErrModel wraps every failure to get embeddings, so callers can say "the
// embedding model is not reachable" without matching strings.
var ErrModel = errors.New("the embedding model is not reachable")

// Client calls LiteLLM's OpenAI-compatible embeddings API for one model.
type Client struct {
	baseURL, key, model string
	http                *http.Client
	// sem bounds the calls in flight across every caller of this client,
	// so one large backfill cannot flood LiteLLM and the provider behind
	// it.
	sem chan struct{}
	ok  atomic.Bool
	// lim is the model's limits, read from /model/info on first use and
	// lowered when the provider names a smaller one (budget.go).
	lim limits
}

// New is a client for model through the LiteLLM at baseURL with key, at
// most concurrency calls at once.
func New(baseURL, key, model string, concurrency int) *Client {
	c := &Client{baseURL: baseURL, key: key, model: model, http: &http.Client{Timeout: 120 * time.Second, Transport: telemetry.Transport("litellm", nil)},
		sem: make(chan struct{}, max(concurrency, 1))}
	c.ok.Store(true)
	return c
}

// Model is the model's LiteLLM name.
func (c *Client) Model() string { return c.model }

// Healthy is the outcome of the last call the caller waited for (true
// before any: nothing is known against it).
func (c *Client) Healthy() bool { return c.ok.Load() }

// given is a call its own caller gave up: a search typed over, a page left,
// or a search that went on without the meaning leg. That says nothing about
// the model, so Healthy stays as it was.
func (c *Client) given(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrModel, ctx.Err())
	}
	return c.fail("%v", err)
}

func (c *Client) fail(format string, args ...any) error {
	c.ok.Store(false)
	return fmt.Errorf("%w: "+format, append([]any{ErrModel}, args...)...)
}

// Check confirms through /model/info that the model exists and has mode
// "embedding".
func (c *Client) Check(ctx context.Context) error {
	models, err := Models(ctx, c.http, c.baseURL, c.key)
	if err != nil {
		return c.fail("%v", err)
	}
	m, ok := models[c.model]
	mode := m.Mode
	switch {
	case !ok:
		c.ok.Store(false)
		return fmt.Errorf("embedding model %q is not offered by LiteLLM", c.model)
	case mode != "embedding":
		c.ok.Store(false)
		return fmt.Errorf("model %q is a %q model, not an embedding model", c.model, mode)
	}
	c.lim.learn(m)
	c.ok.Store(true)
	return nil
}

// Model is what LiteLLM's /model/info says of one model.
type Model struct {
	// Mode is "chat", "embedding", "rerank"...
	Mode string
	// MaxInputTokens is the most one text may hold, 0 when LiteLLM does
	// not say (it often does not for embedding models).
	MaxInputTokens int
}

// Modes is every model name with its mode. Admin screens list the
// embedding models from it.
func Modes(ctx context.Context, hc *http.Client, baseURL, key string) (map[string]string, error) {
	models, err := Models(ctx, hc, baseURL, key)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(models))
	for name, m := range models {
		out[name] = m.Mode
	}
	return out, nil
}

// Models reads LiteLLM's /model/info: every model name with its mode and
// input limit.
func Models(ctx context.Context, hc *http.Client, baseURL, key string) (map[string]Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/model/info", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LiteLLM /model/info answered HTTP %d", resp.StatusCode)
	}
	var info struct {
		Data []struct {
			ModelName string `json:"model_name"`
			ModelInfo struct {
				Mode           string `json:"mode"`
				MaxInputTokens *int   `json:"max_input_tokens"`
			} `json:"model_info"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&info); err != nil {
		return nil, fmt.Errorf("bad /model/info answer: %v", err)
	}
	out := make(map[string]Model, len(info.Data))
	for _, m := range info.Data {
		out[m.ModelName] = Model{Mode: m.ModelInfo.Mode, MaxInputTokens: max(0, deref(m.ModelInfo.MaxInputTokens))}
	}
	return out, nil
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func (c *Client) batch(ctx context.Context, texts []string) ([][]float32, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.sem }()

	body, err := json.Marshal(map[string]any{"model": c.model, "input": texts})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, c.given(ctx, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, c.given(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		err := c.fail("LiteLLM answered HTTP %d: %s", resp.StatusCode, Shorten(data))
		if over(resp.StatusCode, data) {
			c.lim.lower(data)
			return nil, tooLong{err}
		}
		return nil, err
	}
	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, c.fail("bad embeddings answer: %v", err)
	}
	if len(parsed.Data) != len(texts) {
		return nil, c.fail("asked for %d embeddings, got %d", len(texts), len(parsed.Data))
	}
	vecs := make([][]float32, len(texts))
	for _, d := range parsed.Data {
		if d.Index < 0 || d.Index >= len(texts) || len(d.Embedding) == 0 || vecs[d.Index] != nil {
			return nil, c.fail("malformed embedding at index %d", d.Index)
		}
		vecs[d.Index] = d.Embedding
	}
	c.ok.Store(true)
	return vecs, nil
}

// Shorten keeps an error body readable in a log line.
func Shorten(b []byte) string {
	if len(b) > 300 {
		return string(b[:300]) + "…"
	}
	return string(b)
}
