// Package translate is Look up's translation of phrases and sentences, by
// the LibreTranslate server this deployment runs (LIBRETRANSLATE_URL),
// asked server to server: the browser never reaches it, and nothing is
// kept (the text lives in one request's memory). Single words come from
// the dictionaries first (internal/dict).
//
// The answer is streamed: a selection is cut into sentences, the first is
// sent alone so its translation shows at once, and the rest go in a few
// batches (LibreTranslate takes a list of texts in one request). A
// paragraph of ten sentences is three requests, which keeps within the
// server's per-client rate limit, Hearth being one client for everyone.
package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"hearth/internal/fault"
	"hearth/internal/telemetry"
)

// MaxText is the most text translated at once, in characters: a few
// paragraphs, and LibreTranslate's own limit per request on this
// deployment (LT_CHAR_LIMIT).
const MaxText = 5000

// batchChars is how much text one request after the first carries.
const batchChars = 1200

// Languages are those Look up translates between.
var Languages = []string{"en", "es", "fr"}

var (
	// ErrOff: no LibreTranslate server is set up.
	ErrOff = fault.New(503, "translate_off", "Translation is not set up on this server")
	// ErrUnavailable: it is set up and does not answer, or refused.
	ErrUnavailable = fault.New(502, "translate_unavailable", "The translation server cannot be reached")
	errLanguage    = fault.Invalid("bad_language", "Translation is into English, Spanish or French")
	errEmpty       = fault.Invalid("empty", "Nothing to translate")
	errTooLong     = fault.Invalid("too_long", fmt.Sprintf("At most %d characters are translated at once", MaxText))
)

// Client asks one LibreTranslate server. A nil *Client is "not set up".
type Client struct {
	base string
	http *http.Client
	// slots bounds requests in flight across everyone: LibreTranslate
	// translates on the processor and a queue there helps nobody.
	slots chan struct{}
}

// New is a client for the server at base (http://libretranslate:5000);
// an empty base gives nil.
func New(base string) *Client {
	if base == "" {
		return nil
	}
	// A batch of 1,200 characters takes a few seconds on this server's
	// processors; 60 s covers a cold model's first load.
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 60 * time.Second, Transport: telemetry.Transport("libretranslate", nil)}, slots: make(chan struct{}, 4)}
}

// Piece is one sentence translated, with the space that followed it in
// the text (a paragraph's break stays a break).
type Piece struct {
	Text string `json:"text"`
}

// Stream is a translation under way: First is ready when Start returns,
// Rest asks for the others in order.
type Stream struct {
	c        *Client
	from, to string
	First    []Piece
	batches  [][]span
}

// span is one sentence of the text and the space after it.
type span struct{ text, gap string }

// Start checks the request and translates the first sentence, so a
// refusal or an unreachable server is an ordinary error before anything
// is streamed. from "" lets LibreTranslate tell the language.
func (c *Client) Start(ctx context.Context, text, from, to string) (*Stream, error) {
	if c == nil {
		return nil, ErrOff
	}
	if !slices.Contains(Languages, to) || (from != "" && !slices.Contains(Languages, from)) {
		return nil, errLanguage
	}
	text = strings.TrimSpace(text)
	switch n := utf8.RuneCountInString(text); {
	case n == 0:
		return nil, errEmpty
	case n > MaxText:
		return nil, errTooLong
	}
	parts := sentences(text)
	s := &Stream{c: c, from: from, to: to, batches: batch(parts[1:])}
	first, err := c.translate(ctx, parts[:1], from, to)
	if err != nil {
		return nil, err
	}
	s.First = first
	return s, nil
}

// Rest translates the remaining batches in order, handing each piece to
// emit as its batch comes back.
func (s *Stream) Rest(ctx context.Context, emit func(Piece) error) error {
	for _, b := range s.batches {
		pieces, err := s.c.translate(ctx, b, s.from, s.to)
		if err != nil {
			return err
		}
		for _, p := range pieces {
			if err := emit(p); err != nil {
				return err
			}
		}
	}
	return nil
}

// translate sends one batch.
func (c *Client) translate(ctx context.Context, spans []span, from, to string) ([]Piece, error) {
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	q := make([]string, len(spans))
	for i, s := range spans {
		q[i] = s.text
	}
	source := from
	if source == "" {
		source = "auto"
	}
	body, _ := json.Marshal(map[string]any{"q": q, "source": source, "target": to, "format": "text"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/translate", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	var out struct {
		Translated []string `json:"translatedText"`
		Error      string   `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&out); err != nil || res.StatusCode != http.StatusOK {
		// Its refusal says what was wrong (a language it does not
		// have, its rate limit); it is passed on as the server's.
		if out.Error != "" {
			return nil, fault.New(502, "translate_refused", "The translation server refused: "+out.Error)
		}
		return nil, ErrUnavailable
	}
	if len(out.Translated) != len(spans) {
		return nil, ErrUnavailable
	}
	pieces := make([]Piece, len(spans))
	for i, t := range out.Translated {
		pieces[i] = Piece{Text: t + spans[i].gap}
	}
	return pieces, nil
}

// sentences cuts text after each sentence's end (., !, ?, … with what
// closes it) where white space follows, and at a paragraph's break (an
// empty line), keeping the space after each for its translation. A
// single line break is a PDF's line, inside a sentence. Never empty for
// text that is not.
func sentences(text string) []span {
	var out []span
	start := 0
	rs := []rune(text)
	for i := 0; i < len(rs); i++ {
		end := strings.ContainsRune(".!?…", rs[i]) || (rs[i] == '\n' && paragraph(rs[i+1:]))
		if !end {
			continue
		}
		j := i + 1
		for j < len(rs) && strings.ContainsRune(`"'”’)]»`, rs[j]) {
			j++
		}
		if j < len(rs) && !unicode.IsSpace(rs[j]) {
			continue
		}
		k := j
		for k < len(rs) && unicode.IsSpace(rs[k]) {
			k++
		}
		if t := strings.TrimSpace(string(rs[start:j])); t != "" {
			out = append(out, span{text: t, gap: gapOf(string(rs[j:k]))})
		}
		start, i = k, k-1
	}
	if t := strings.TrimSpace(string(rs[start:])); t != "" {
		out = append(out, span{text: t})
	}
	return out
}

// paragraph says whether what follows a line break is another before any
// other text: an empty line.
func paragraph(after []rune) bool {
	for _, r := range after {
		if r == '\n' {
			return true
		}
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return false
}

// gapOf keeps a paragraph's break as a break and any other run of space
// as one space.
func gapOf(s string) string {
	switch {
	case s == "":
		return ""
	case strings.Count(s, "\n") >= 2:
		return "\n\n"
	}
	return " "
}

// batch groups sentences into requests of about batchChars each.
func batch(spans []span) [][]span {
	var out [][]span
	var cur []span
	size := 0
	for _, s := range spans {
		n := utf8.RuneCountInString(s.text)
		if len(cur) > 0 && size+n > batchChars {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, s)
		size += n
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// ltLanguage is one language of LibreTranslate's /languages.
type ltLanguage struct {
	Code    string   `json:"code"`
	Targets []string `json:"targets"`
}

// Check asks the server for its languages: Administration's state line.
// It says whether English, Spanish and French are all there.
func (c *Client) Check(ctx context.Context) error {
	if c == nil {
		return ErrOff
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/languages", nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	var langs []ltLanguage
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&langs) != nil {
		return ErrUnavailable
	}
	for _, a := range Languages {
		i := slices.IndexFunc(langs, func(l ltLanguage) bool { return l.Code == a })
		if i < 0 {
			return fault.New(502, "translate_languages", "The translation server lacks "+a)
		}
		for _, b := range Languages {
			if b != a && !slices.Contains(langs[i].Targets, b) {
				return fault.New(502, "translate_languages", fmt.Sprintf("The translation server does not translate %s to %s", a, b))
			}
		}
	}
	return nil
}
