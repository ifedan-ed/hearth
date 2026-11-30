package embed

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"sync/atomic"
	"unicode/utf8"
)

// Packing texts into calls the model accepts.
//
// A provider limits one call twice: the tokens of each text, and the
// tokens of all the texts together. Cloudflare's bge-m3, for one, takes at
// most 8 192 tokens a text and 60 000 a call, and refuses a call over
// either whole (HTTP 400 "Max context reached 63424 tokens but model
// supports only 60000", or 413 "exceeded this model context window
// limit"). Thirty-two parts of dense text (tables, figures, symbols) came
// to 63 424 and stopped the index's backfill on 2026-11-27, so a count of
// texts alone is not a safe batch.
//
// Tokens are estimated, not counted: Hearth has no tokenizer for every
// model, and each provider counts its own way. The estimate is one token a
// character plus two for the text's start and end marks. Measured on
// bge-m3, English runs about four characters a token and a line of
// symbols just under one, so the estimate is above the real count for any
// text; it costs calls on plain prose (a call of 32 short parts is cut
// into two) and never a refusal. A refusal that comes anyway (a provider
// counting more than it says) is answered by halving the call, down to one
// text, and then by halving that text; the limit a refusal names replaces
// the one assumed.

const (
	// DefaultInput is the most tokens one text may hold when LiteLLM's
	// /model/info does not say (bge-m3's 8 192).
	DefaultInput = 8192
	// DefaultRequest is the most tokens one call may hold until a
	// provider's refusal names its own limit (Cloudflare's 60 000; LiteLLM
	// does not publish one).
	DefaultRequest = 60000
	// margin keeps the packing this far under each limit, for a provider
	// whose estimate runs above its own count (Cloudflare's ran 4% above).
	margin = 0.9
	// marks are the tokens a model adds to each text (start and end).
	marks = 2
	// minRunes: a text cut to fewer characters than this and still
	// refused is not refused for its length.
	minRunes = 64
)

// Estimate is the tokens a text is taken to hold: never fewer than a
// model counts (see above).
func Estimate(s string) int { return utf8.RuneCountInString(s) + marks }

// limits are one model's, safe for every caller of the client at once.
type limits struct {
	// known: /model/info was read (or the client was checked).
	known atomic.Bool
	// input and request are 0 until set: the defaults apply.
	input, request atomic.Int64
}

// learn takes what /model/info says of the model.
func (l *limits) learn(m Model) {
	if m.MaxInputTokens > 0 {
		l.input.Store(int64(m.MaxInputTokens))
	}
	l.known.Store(true)
}

// budgets are the most estimated tokens one text and one call may hold,
// with the margin taken off.
func (l *limits) budgets() (input, request int) {
	in, req := int(l.input.Load()), int(l.request.Load())
	if in <= 0 {
		in = DefaultInput
	}
	if req <= 0 {
		req = DefaultRequest
	}
	return int(float64(in) * margin), int(float64(req) * margin)
}

// named finds the limit a refusal names: Cloudflare's "supports only
// 60000" and "context window limit (60000)", OpenAI's "maximum context
// length is 8192".
var named = regexp.MustCompile(`(?i)(?:supports only|window limit \(|context length is)\s*(\d+)`)

// lower takes the limit a refusal names, when it is smaller than the one
// in use. Only Cloudflare's names the call's limit; OpenAI's names the
// text's, which also bounds the call, so either is safe to take for the
// call.
func (l *limits) lower(body []byte) {
	m := named.FindSubmatch(body)
	if m == nil {
		return
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil || n <= 0 {
		return
	}
	for {
		cur := l.request.Load()
		if cur > 0 && cur <= int64(n) || cur <= 0 && n >= DefaultRequest {
			return
		}
		if l.request.CompareAndSwap(cur, int64(n)) {
			return
		}
	}
}

// overWords are what a refusal for size says, in the providers' words.
var overWords = regexp.MustCompile(`(?i)context|too many tokens|too long|input length`)

// over says whether an answer is a refusal for size.
func over(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge {
		return false
	}
	return overWords.Match(bytes.ToLower(body))
}

// tooLong is a call refused for its size: smaller calls may pass.
type tooLong struct{ err error }

func (e tooLong) Error() string { return e.err.Error() }
func (e tooLong) Unwrap() error { return e.err }

// cut keeps a text's first n characters.
func cut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	i := 0
	for k := range s {
		if i == n {
			return s[:k]
		}
		i++
	}
	return s
}

// pack splits texts into consecutive calls of at most Batch texts and
// request estimated tokens each. A text over request on its own gets a
// call of its own (the caller has cut texts to the input budget, which is
// smaller).
func pack(texts []string, request int) [][2]int {
	var out [][2]int
	start, sum := 0, 0
	for i, t := range texts {
		e := Estimate(t)
		if i > start && (i-start == Batch || sum+e > request) {
			out = append(out, [2]int{start, i})
			start, sum = i, 0
		}
		sum += e
	}
	if start < len(texts) {
		out = append(out, [2]int{start, len(texts)})
	}
	return out
}

// Embed returns one vector per text, in order. Texts over the model's
// input budget are cut to it (only their start is embedded: the index's
// parts are far smaller, so this guards against a caller's mistake), and
// the texts go in calls packed to the call budget.
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	c.ensureLimits(ctx)
	input, request := c.lim.budgets()
	in := make([]string, len(texts))
	for i, t := range texts {
		in[i] = t
		if Estimate(t) > input {
			in[i] = cut(t, input-marks)
		}
	}
	out := make([][]float32, len(texts))
	for _, r := range pack(in, request) {
		if err := c.send(ctx, in[r[0]:r[1]], out[r[0]:r[1]]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ensureLimits reads the model's limits once. When /model/info cannot be
// read the defaults serve this call and the next call tries again.
func (c *Client) ensureLimits(ctx context.Context) {
	if c.lim.known.Load() {
		return
	}
	models, err := Models(ctx, c.http, c.baseURL, c.key)
	if err != nil {
		return
	}
	c.lim.learn(models[c.model])
}

// send embeds one packed call into out. A call refused for its size is
// halved and each half sent; one text refused is halved, its start kept.
func (c *Client) send(ctx context.Context, texts []string, out [][]float32) error {
	vecs, err := c.batch(ctx, texts)
	if err == nil {
		copy(out, vecs)
		return nil
	}
	if !errors.As(err, new(tooLong)) {
		return err
	}
	if len(texts) > 1 {
		h := len(texts) / 2
		if err := c.send(ctx, texts[:h], out[:h]); err != nil {
			return err
		}
		return c.send(ctx, texts[h:], out[h:])
	}
	n := utf8.RuneCountInString(texts[0])
	if n < minRunes {
		return err
	}
	return c.send(ctx, []string{cut(texts[0], n/2)}, out)
}
