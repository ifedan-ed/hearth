// Package llmtest is a stand-in LiteLLM for tests: /model/info and a
// streaming /v1/chat/completions whose answers are decided by a script,
// so the Copilot's Go and browser tests are deterministic and free. The
// real LiteLLM is exercised by a few tests of its own (TestRealLiteLLM in
// internal/copilot).
//
// The default script, Copilot, reads the person's last words and calls
// the Copilot's tools as a model would (see its rules); a test may set
// its own.
package llmtest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Key is the stand-in's API key.
const Key = "standin-key"

// Vision are the stand-in's models that see pictures.
var Vision = map[string]bool{"standin-large": true}

// Context is the stand-in's chat models' context, in tokens, and Prices
// their dollars per token read and written (standin-large has none, as a
// model the proxy names no price for).
var (
	Context = map[string]int{"standin": 64_000, "standin-large": 200_000}
	Prices  = map[string][2]float64{"standin": {1e-6, 2e-6}}
)

// Models the stand-in offers, by mode.
var Models = map[string][]string{
	"chat":                {"standin", "standin-large"},
	"audio_transcription": {"standin-whisper"},
	"embedding":           {"standin-embed"},
	"image_generation":    {ImageModel},
}

// ImageModel is the stand-in's image model: /v1/images/generations and
// /v1/images/edits answer for it with a small PNG (Picture).
const ImageModel = "standin-image"

// Request is a chat request as the stand-in read it.
type Request struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Tools    []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
	// ToolChoice is "none" for a call that may only answer in words (the
	// Copilot's wrap-up at a turn's limit): the stand-in then calls no
	// tool, whatever its script says, as a model keeps to it.
	ToolChoice string `json:"tool_choice"`
	// Effort is the reasoning effort asked for ("" when not sent).
	Effort string `json:"reasoning_effort"`
	// MaxTokens bounds the answer (0 when not sent).
	MaxTokens int `json:"max_tokens"`
}

// Message is one message of a request. Its content is a text, or a list
// of parts (text and pictures) as the chat-completions API takes them.
type Message struct {
	Role             string          `json:"role"`
	Content          json.RawMessage `json:"content"`
	ReasoningContent string          `json:"reasoning_content"`
	ToolCallID       string          `json:"tool_call_id"`
	ToolCalls        []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// Text is a message's text: its content, or its text parts joined (""
// when absent).
func (m Message) Text() string {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var b strings.Builder
	for _, p := range m.parts() {
		b.WriteString(p.Text)
	}
	return b.String()
}

// Pictures are the addresses of a message's picture parts.
func (m Message) Pictures() []string {
	var out []string
	for _, p := range m.parts() {
		if p.Type == "image_url" {
			out = append(out, p.ImageURL.URL)
		}
	}
	return out
}

// HasContent says whether the message carried a content field at all
// (an assistant message that only calls tools leaves it out).
func (m Message) HasContent() bool { return len(m.Content) > 0 && string(m.Content) != "null" }

type part struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

func (m Message) parts() []part {
	var ps []part
	_ = json.Unmarshal(m.Content, &ps)
	return ps
}

// HasTool says whether the request offered a tool.
func (r Request) HasTool(name string) bool {
	for _, t := range r.Tools {
		if t.Function.Name == name {
			return true
		}
	}
	return false
}

// Reply is what the script answers: reasoning, text, tool calls, or an
// error status with a message.
type Reply struct {
	Reasoning string
	Text      string
	Calls     []Call
	// Status, when set, is an error answer with ErrorMessage.
	Status       int
	ErrorMessage string
}

// Call is one tool call of a reply.
type Call struct {
	Name string
	Args map[string]any
}

// Server is the stand-in.
type Server struct {
	// Script decides each answer.
	Script func(Request) Reply
	// Titles answers the Copilot's chat-title calls before Script (ok:
	// it answered) and they are not in Requests: every chat is named in
	// the background after its answers, so a test's Script and its count
	// of requests never see those calls unless the test sets its own.
	// New sets the package's Titles; nil: Script answers them too.
	Titles func(Request) (Reply, bool)

	// Embed answers /v1/embeddings when set (the evaluation forwards to
	// the real LiteLLM's embedding model this way); nil: the stand-in's
	// own vectors (Embedding), for "standin-embed".
	Embed http.Handler
	// ExtraModels are more models /model/info lists (name to mode): the
	// ones Embed answers for.
	ExtraModels map[string]string

	mu       sync.Mutex
	requests []Request
	// delay is the pause between streamed pieces (SetDelay), held under
	// mu: answers stream while a test changes it.
	delay      time.Duration
	embedCalls int
	images     []ImageCall
}

// ImageCall is one request to the stand-in's image endpoints: which, the
// model, the prompt, and for an edit the picture's type and size.
type ImageCall struct {
	Edit   bool
	Model  string
	Prompt string
	// Size is the size asked for ("" for the model's own).
	Size       string
	SourceType string
	SourceSize int
}

// ImageCalls are the image requests received so far.
func (s *Server) ImageCalls() []ImageCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ImageCall(nil), s.images...)
}

// SetDelay sets the pause between streamed pieces (0, the default, in
// Go tests; the browser tests' stand-in uses a little, so streaming can
// be seen). A test may change it while answers stream: the Copilot names
// a chat in the background after each turn, so a title call can still be
// streaming when the test's next step slows the stand-in down (a plain
// field here was a data race the race detector caught).
func (s *Server) SetDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay = d
}

// pace is the pause between streamed pieces now.
func (s *Server) pace() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delay
}

// New is a stand-in with the Copilot script.
func New() *Server { return &Server{Script: Copilot, Titles: Titles} }

// EmbedCalls is how many embeddings requests came.
func (s *Server) EmbedCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.embedCalls
}

// EmbedDims is the length of the stand-in's vectors.
const EmbedDims = 256

// Embedding is the stand-in's vector for a text: its words (lower case,
// letters and digits) hashed into EmbedDims buckets, normalised. Texts
// sharing words are near each other, so tests of search by meaning are
// deterministic and free; it knows nothing of meaning beyond that.
func Embedding(text string) []float32 {
	v := make([]float32, EmbedDims)
	word := func(w string) {
		if len(w) < 3 {
			return
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%EmbedDims]++
	}
	start := -1
	lower := strings.ToLower(text)
	for i, r := range lower {
		alnum := unicode.IsLetter(r) || unicode.IsDigit(r)
		switch {
		case alnum && start < 0:
			start = i
		case !alnum && start >= 0:
			word(lower[start:i])
			start = -1
		}
	}
	if start >= 0 {
		word(lower[start:])
	}
	var sum float64
	for _, x := range v {
		sum += float64(x * x)
	}
	if sum == 0 {
		v[0] = 1
		return v
	}
	n := float32(math.Sqrt(sum))
	for i := range v {
		v[i] /= n
	}
	return v
}

// Requests are the chat requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// SearchTool is the stand-in's one web search tool, as LiteLLM lists it.
const SearchTool = "standin-search"

// WebTitles and WebPages are the pages the stand-in's web search finds,
// served at /web/<name> on the stand-in's own address.
var (
	WebTitles = map[string]string{"kidney-stones": "Kidney stones in children", "hydration": "Hydration for school children"}
	WebPages  = map[string]string{
		"kidney-stones": `<!doctype html><html><head><title>Kidney stones in children</title></head><body><nav>Home About</nav>` +
			`<article><h1>Kidney stones in children</h1><p>Stones form when urine holds more minerals than it can dissolve. WEB-MARKER-STONES.</p></article>` +
			`<footer>Copyright</footer></body></html>`,
		"hydration": `<!doctype html><html><head><title>Hydration for school children</title></head><body>` +
			`<main><h1>Hydration</h1><p>Children need about six to eight cups of fluid a day. WEB-MARKER-WATER.</p></main></body></html>`,
	}
)

// LastTools are the tools the last chat request declared, comma
// separated (a test of what a turn offers).
func (s *Server) LastTools() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		return ""
	}
	var names []string
	for _, t := range s.requests[len(s.requests)-1].Tools {
		names = append(names, t.Function.Name)
	}
	return strings.Join(names, ",")
}

// ServeHTTP answers /model/info, /v1/chat/completions, /v1/embeddings
// and /audio/speech (speech.go).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The pages its web search finds are served without a key, as any
	// web site (WebPages).
	if strings.HasPrefix(r.URL.Path, "/web/") {
		page, ok := WebPages[strings.TrimPrefix(r.URL.Path, "/web/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+Key {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"Authentication Error, invalid key"}}`)
		return
	}
	switch r.URL.Path {
	case "/model/info":
		var data []map[string]any
		for mode, names := range Models {
			for _, n := range names {
				info := map[string]any{"mode": mode, "supports_vision": Vision[n]}
				if c, ok := Context[n]; ok {
					info["max_input_tokens"] = c
				}
				if p, ok := Prices[n]; ok {
					info["input_cost_per_token"], info["output_cost_per_token"] = p[0], p[1]
				}
				data = append(data, map[string]any{"model_name": n, "model_info": info})
			}
		}
		data = append(data, speechInfo()...)
		for n, mode := range s.ExtraModels {
			data = append(data, map[string]any{"model_name": n, "model_info": map[string]any{"mode": mode}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case "/audio/speech", "/v1/audio/speech":
		speak(w, r)
	case "/v1/embeddings":
		s.mu.Lock()
		s.embedCalls++
		s.mu.Unlock()
		if s.Embed != nil {
			s.Embed.ServeHTTP(w, r)
			return
		}
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "standin-embed" {
			http.Error(w, `{"error":{"message":"bad embeddings request"}}`, http.StatusBadRequest)
			return
		}
		data := make([]map[string]any, len(req.Input))
		for i, text := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": Embedding(text)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case "/v1/search/tools":
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []any{
			map[string]any{"search_tool_name": SearchTool, "search_provider": "standin"}}})
	case "/v1/search/" + SearchTool:
		var req struct {
			Query string `json:"query"`
			Max   int    `json:"max_results"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		base := "http://" + r.Host + "/web/"
		var results []map[string]any
		for _, name := range []string{"kidney-stones", "hydration"} {
			results = append(results, map[string]any{"title": WebTitles[name], "url": base + name,
				"snippet": "A page about " + req.Query + ".", "date": "2026-11-01"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "search", "results": results})
	case "/v1/images/generations", "/v1/images/edits":
		s.image(w, r)
	case "/v1/chat/completions":
		var req Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":{"message":"bad json"}}`, http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		titles := s.Titles
		s.mu.Unlock()
		if titles != nil {
			if rep, ok := titles(req); ok {
				s.answer(w, r, rep)
				return
			}
		}
		s.mu.Lock()
		s.requests = append(s.requests, req)
		s.mu.Unlock()
		rep := s.Script(req)
		if req.ToolChoice == "none" {
			rep.Calls = nil
		}
		s.answer(w, r, rep)
	default:
		http.NotFound(w, r)
	}
}

// answer streams a reply as LiteLLM does: reasoning and text in small
// pieces, then the tool calls (the name first, the arguments after).
func (s *Server) answer(w http.ResponseWriter, r *http.Request, rep Reply) {
	if rep.Status != 0 {
		w.WriteHeader(rep.Status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": rep.ErrorMessage}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	f, _ := w.(http.Flusher)
	send := func(delta map[string]any, finish string) {
		choice := map[string]any{"index": 0, "delta": delta}
		if finish != "" {
			choice["finish_reason"] = finish
		}
		raw, _ := json.Marshal(map[string]any{"choices": []any{choice}})
		fmt.Fprintf(w, "data: %s\n\n", raw)
		if f != nil {
			f.Flush()
		}
		if d := s.pace(); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
			}
		}
	}
	for _, p := range pieces(rep.Reasoning) {
		send(map[string]any{"reasoning_content": p}, "")
	}
	for _, p := range pieces(rep.Text) {
		send(map[string]any{"content": p}, "")
	}
	for i, c := range rep.Calls {
		args, _ := json.Marshal(c.Args)
		send(map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), i),
			"type": "function", "function": map[string]any{"name": c.Name, "arguments": ""}}}}, "")
		send(map[string]any{"tool_calls": []any{map[string]any{"index": i, "function": map[string]any{"arguments": string(args)}}}}, "")
	}
	finish := "stop"
	if len(rep.Calls) > 0 {
		finish = "tool_calls"
	}
	send(map[string]any{}, finish)
	raw, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 20}})
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", raw)
	if f != nil {
		f.Flush()
	}
}

// pieces cuts text into words with their following space, as a model
// streams it.
func pieces(s string) []string {
	var out []string
	for s != "" {
		i := strings.IndexByte(s, ' ')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// image answers an image request as LiteLLM does for an OpenAI-shaped
// model: one picture as b64_json. A model that is not the stand-in's
// image model is refused, as LiteLLM refuses a chat model there.
func (s *Server) image(w http.ResponseWriter, r *http.Request) {
	c := ImageCall{Edit: strings.HasSuffix(r.URL.Path, "/edits")}
	if c.Edit {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, `{"error":{"message":"bad form"}}`, http.StatusBadRequest)
			return
		}
		c.Model, c.Prompt, c.Size = r.FormValue("model"), r.FormValue("prompt"), r.FormValue("size")
		f, h, err := r.FormFile("image")
		if err != nil {
			http.Error(w, `{"error":{"message":"image is required"}}`, http.StatusBadRequest)
			return
		}
		data, _ := io.ReadAll(f)
		_ = f.Close()
		c.SourceType, c.SourceSize = h.Header.Get("Content-Type"), len(data)
	} else {
		var req struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
			Size   string `json:"size"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		c.Model, c.Prompt, c.Size = req.Model, req.Prompt, req.Size
	}
	s.mu.Lock()
	s.images = append(s.images, c)
	s.mu.Unlock()
	if c.Model != ImageModel {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"litellm.BadRequestError: `+c.Model+` is not an image model"}}`)
		return
	}
	shade := color.RGBA{R: 40, G: 120, B: 200, A: 255}
	if c.Edit {
		shade = color.RGBA{R: 200, G: 90, B: 40, A: 255}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"created": time.Now().Unix(),
		"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(Picture(64, 48, shade))}}})
}

// Picture is a small PNG of one colour with a lighter square in it: what
// the stand-in's image model makes (a picture the picture engine reads).
func Picture(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			px := c
			if x > w/4 && x < w*3/4 && y > h/4 && y < h*3/4 {
				px = color.RGBA{R: 240, G: 240, B: 240, A: 255}
			}
			img.SetRGBA(x, y, px)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}
