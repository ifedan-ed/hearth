// Package llm is Hearth's one way to a model: LiteLLM's OpenAI-compatible
// API (never a provider directly). It lists the models LiteLLM offers by
// their /model/info mode, so a model added to LiteLLM shows up in Hearth
// without a change here (Hearth's key is never limited to a model list),
// streams chat completions with tool calls (the Copilot), and turns
// LiteLLM's error answers into a short reason a person can read.
//
// Dictate (speech) and the Copilot (chat) use it; search by meaning keeps
// its own embedding client (internal/embed), which runs in the
// background and has its own retry rules.
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"hearth/internal/netguard"
	"hearth/internal/telemetry"
)

// Modes are /model/info's "mode" values Hearth asks for.
const (
	ModeChat          = "chat"
	ModeTranscription = "audio_transcription"
	ModeSpeech        = "audio_speech"
)

// modelsFor is how long a model list is kept before LiteLLM is asked
// again: the settings screens and every chat ask for it, and models
// change rarely.
const modelsFor = 5 * time.Minute

// Client calls LiteLLM. A nil *Client is "no model proxy set up"; callers
// check Enabled and say so rather than guess another way to a model.
type Client struct {
	baseURL, key string
	// short is for quick calls (the model list); streams use their own
	// client with no overall timeout (an answer streams as long as the
	// model writes).
	short  *http.Client
	stream *http.Client

	// The last /model/info answer, by mode, each model's details, and
	// when it came.
	mu      sync.Mutex
	byMode  map[string][]string
	info    map[string]ModelInfo
	fetched time.Time
	// asking is the one /model/info request under way.
	asking singleflight.Group
}

// ModelInfo is what /model/info says of a model that Hearth uses.
type ModelInfo struct {
	Name string `json:"name"`
	// Vision: it reads pictures (supports_vision).
	Vision bool `json:"vision"`
	// Context is the most tokens it reads (max_input_tokens); 0 unknown.
	Context int `json:"context,omitempty"`
	// Upstream is the model LiteLLM really calls (litellm_params.model,
	// "openai/hexgrad/kokoro-82m"), whatever name the route was given;
	// "" when unknown or when two deployments of the name differ. Read
	// aloud finds a model's voices by it.
	Upstream string `json:"-"`
	// CostIn and CostOut are US dollars per token read and written, at
	// the proxy's prices; 0 when the proxy names none. Not sent to the
	// web app: they price a run (Cost).
	CostIn  float64 `json:"-"`
	CostOut float64 `json:"-"`
}

// Cost is what a call's tokens cost at the model's prices, and whether
// the proxy names a price at all (a model without one costs "unknown",
// never 0).
func (m ModelInfo) Cost(u Usage) (float64, bool) {
	if m.CostIn == 0 && m.CostOut == 0 {
		return 0, false
	}
	return float64(u.PromptTokens)*m.CostIn + float64(u.CompletionTokens)*m.CostOut, true
}

// New is a client for LiteLLM at baseURL (http://litellm:4000) with
// Hearth's key. An empty baseURL gives nil: no model proxy.
func New(baseURL, key string) *Client {
	if baseURL == "" {
		return nil
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"), key: key,
		short:  &http.Client{Timeout: 30 * time.Second, Transport: telemetry.Transport("litellm", nil)},
		stream: &http.Client{Transport: telemetry.Transport("litellm", &http.Transport{DialContext: netguard.Dialer(30 * time.Second).DialContext, ForceAttemptHTTP2: true, Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 2 * time.Minute})},
	}
}

// Enabled says whether a model proxy is set up.
func (c *Client) Enabled() bool { return c != nil }

// Do sends a request with Hearth's key on the short client (callers with
// their own endpoints: /audio/transcriptions).
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+c.key)
	return c.short.Do(req)
}

// DoStream sends a request with Hearth's key on the streaming client
// (no overall limit; the answer's headers within two minutes), for
// answers read as they arrive (/audio/speech).
func (c *Client) DoStream(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+c.key)
	return c.stream.Do(req)
}

// URL is an endpoint's address under the proxy ("/v1/chat/completions").
func (c *Client) URL(path string) string { return c.baseURL + path }

// Models lists the models LiteLLM offers with a mode, by name, sorted,
// each once. The list is kept for modelsFor; a failure is returned, never
// an empty list in its place.
func (c *Client) Models(ctx context.Context, mode string) ([]string, error) {
	if err := c.refresh(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list(mode), nil
}

// Vision says whether a model reads pictures (/model/info's
// supports_vision), from the same kept answer as Models: a message with
// picture parts goes only to such a model, and the person is told before
// sending otherwise (nothing is switched silently).
func (c *Client) Vision(ctx context.Context, model string) (bool, error) {
	if err := c.refresh(ctx); err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info[model].Vision, nil
}

// Infos are the models with a mode and their details, by name, from the
// same kept answer as Models.
func (c *Client) Infos(ctx context.Context, mode string) ([]ModelInfo, error) {
	if err := c.refresh(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	names := c.list(mode)
	out := make([]ModelInfo, len(names))
	for i, n := range names {
		out[i] = c.info[n]
	}
	return out, nil
}

// Kept is one model's details from the kept answer, without asking
// LiteLLM again however old it is (only when nothing was ever fetched):
// for the path of a spoken sentence, where a /model/info call (50 to 100
// ms) every few minutes would be heard. The settings screens' lists keep
// it fresh.
func (c *Client) Kept(ctx context.Context, model string) (ModelInfo, bool, error) {
	c.mu.Lock()
	never := c.info == nil
	c.mu.Unlock()
	if never {
		if err := c.refresh(ctx); err != nil {
			return ModelInfo{}, false, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.info[model]
	return m, ok, nil
}

// Info is one model's details (ok false: the proxy does not offer it).
func (c *Client) Info(ctx context.Context, model string) (ModelInfo, bool, error) {
	if err := c.refresh(ctx); err != nil {
		return ModelInfo{}, false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.info[model]
	return m, ok, nil
}

// refresh asks /model/info again when the kept answer is older than
// modelsFor: once for all who ask meanwhile, and nobody waits longer than
// their own ctx. The caller does not hold mu.
func (c *Client) refresh(ctx context.Context) error {
	c.mu.Lock()
	fresh := c.byMode != nil && time.Since(c.fetched) < modelsFor
	c.mu.Unlock()
	if fresh {
		return nil
	}
	asked := c.asking.DoChan("", func() (any, error) { return nil, c.fetch(context.WithoutCancel(ctx)) })
	select {
	case r := <-asked:
		return r.Err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// fetch asks /model/info and keeps the answer.
func (c *Client) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL("/model/info"), nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("LiteLLM /model/info: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("LiteLLM /model/info answered HTTP %d", resp.StatusCode)
	}
	var info struct {
		Data []struct {
			ModelName string `json:"model_name"`
			Params    struct {
				Model string `json:"model"`
			} `json:"litellm_params"`
			ModelInfo struct {
				Mode    string   `json:"mode"`
				Vision  *bool    `json:"supports_vision"`
				Context *int     `json:"max_input_tokens"`
				CostIn  *float64 `json:"input_cost_per_token"`
				CostOut *float64 `json:"output_cost_per_token"`
			} `json:"model_info"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&info); err != nil {
		return fmt.Errorf("LiteLLM /model/info: %w", err)
	}
	// Every mode is kept from the one answer, so asking for another mode
	// within modelsFor costs no second request.
	byMode, infos := map[string][]string{}, map[string]ModelInfo{}
	for _, m := range info.Data {
		l := byMode[m.ModelInfo.Mode]
		if !slices.Contains(l, m.ModelName) {
			byMode[m.ModelInfo.Mode] = append(l, m.ModelName)
		}
		mi := ModelInfo{Name: m.ModelName, Vision: m.ModelInfo.Vision != nil && *m.ModelInfo.Vision, Upstream: m.Params.Model}
		if m.ModelInfo.Context != nil {
			mi.Context = *m.ModelInfo.Context
		}
		if m.ModelInfo.CostIn != nil {
			mi.CostIn = *m.ModelInfo.CostIn
		}
		if m.ModelInfo.CostOut != nil {
			mi.CostOut = *m.ModelInfo.CostOut
		}
		// A model listed twice (LiteLLM balancing two deployments) may be
		// answered by either: it sees pictures only when every one does,
		// reads only as much as the smaller one, and is priced at the
		// dearer.
		if prev, seen := infos[m.ModelName]; seen {
			mi.Vision = mi.Vision && prev.Vision
			if prev.Context > 0 && (mi.Context == 0 || prev.Context < mi.Context) {
				mi.Context = prev.Context
			}
			mi.CostIn, mi.CostOut = max(mi.CostIn, prev.CostIn), max(mi.CostOut, prev.CostOut)
			if prev.Upstream != mi.Upstream {
				mi.Upstream = ""
			}
		}
		infos[m.ModelName] = mi
	}
	for _, l := range byMode {
		slices.Sort(l)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byMode, c.info, c.fetched = byMode, infos, time.Now()
	return nil
}

// list is one mode's models from the kept answer (empty, never nil, for
// a mode with none). The caller holds mu.
func (c *Client) list(mode string) []string {
	if l := c.byMode[mode]; l != nil {
		return l
	}
	return []string{}
}

// Error is a call LiteLLM or the model behind it refused or failed, with
// the reason it gave (shortened), for the person to see.
type Error struct {
	Status int
	Reason string
}

func (e *Error) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Reason) }

// Reason pulls the provider's own message out of a LiteLLM error answer
// ("Project does not have enough credits..."), without LiteLLM's advice
// about fallbacks that follows it, and keeps it short.
func Reason(data []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(data))
	if json.Unmarshal(data, &e) == nil && e.Error.Message != "" {
		msg = e.Error.Message
	}
	// LiteLLM's message is "litellm.<Kind>: <Provider>Exception - <the
	// provider's answer>\n\nLiteLLM: model group ... no fallback ...".
	msg, _, _ = strings.Cut(msg, "\n\nLiteLLM:")
	if _, after, ok := strings.Cut(msg, "Exception - "); ok {
		msg = after
	}
	// The provider's answer is often JSON with err_msg or message.
	var inner struct {
		ErrMsg  string `json:"err_msg"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(msg), &inner) == nil {
		if inner.ErrMsg != "" {
			msg = inner.ErrMsg
		} else if inner.Message != "" {
			msg = inner.Message
		}
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 200 {
		msg = strings.ToValidUTF8(msg[:200], "") + "..." // the cut may split a letter
	}
	return msg
}
