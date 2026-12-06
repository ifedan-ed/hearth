package ocrcloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/ocrengine"
)

// MistralModel is the LiteLLM model name Mistral OCR is called by (the
// proxy's configuration defines it: mistral/mistral-ocr-latest).
const MistralModel = "mistral-ocr"

// ModelMistral is what Choose names and each page records.
const ModelMistral ocrengine.Model = "mistral"

// Mistral reads through Mistral OCR on the LiteLLM proxy's /v1/ocr.
type Mistral struct {
	url, key string
	http     *http.Client
}

// NewMistral is the reader on the proxy at url with Hearth's LiteLLM key.
func NewMistral(url, key string) *Mistral {
	return &Mistral{url: strings.TrimRight(url, "/"), key: key, http: &http.Client{Timeout: requestTimeout}}
}

// Choose: Mistral, always.
func (m *Mistral) Choose() (ocrengine.Model, string) { return ModelMistral, "" }

// Placed: Mistral OCR answers Markdown per page and boxes only for the
// pictures it cuts out, never for words.
func (m *Mistral) Placed() bool { return false }

// imageMarks are the Markdown references to pictures cut out of a page
// ("![img-0.jpeg](img-0.jpeg)"): no words to find.
var imageMarks = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)

// Read sends each picture in a request of its own. A page's text is one
// word over the whole picture (Placed): the text layer Recognise text
// lays is searchable, and the detection of places skips a line that
// tall, so Fill & Sign suggests nothing it cannot place.
func (m *Mistral) Read(ctx context.Context, _ ocrengine.Model, pics []ocrengine.Picture) ([]ocrengine.Page, error) {
	out := make([]ocrengine.Page, 0, len(pics))
	for _, p := range pics {
		w, h, err := size(p)
		if err != nil {
			out = append(out, ocrengine.Page{Model: ModelMistral, Err: err})
			continue
		}
		text, err := m.read(ctx, p)
		if err != nil {
			return nil, err
		}
		page := ocrengine.Page{Model: ModelMistral, Width: w, Height: h}
		if text != "" {
			fw, fh := float64(w), float64(h)
			page.Lines = []ocrengine.Line{{Words: []ocrengine.Word{{Text: text, Quad: [8]float64{0, 0, fw, 0, fw, fh, 0, fh}, Conf: 1}}}}
		}
		out = append(out, page)
	}
	return out, nil
}

// read sends one picture and answers its text on one line: the text
// layer holds a word on one line, and the index reads words, not lines.
func (m *Mistral) read(ctx context.Context, p ocrengine.Picture) (string, error) {
	body, err := json.Marshal(map[string]any{
		"model": MistralModel,
		"document": map[string]string{
			"type":      "image_url",
			"image_url": "data:" + mimeOf(p) + ";base64," + base64.StdEncoding.EncodeToString(p.Data),
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url+"/v1/ocr", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.key)
	res, err := m.http.Do(req)
	if err != nil {
		return "", fault.New(502, "ocr_provider", "Mistral OCR could not be reached: "+err.Error())
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return "", fmt.Errorf("ocrcloud: mistral: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return "", fault.New(502, "ocr_provider", fmt.Sprintf("Mistral OCR answered %d: %s", res.StatusCode, excerpt(raw)))
	}
	var a struct {
		Pages []struct {
			Markdown string `json:"markdown"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", fmt.Errorf("ocrcloud: mistral: the answer: %w", err)
	}
	var words []string
	for _, pg := range a.Pages {
		words = append(words, strings.Fields(imageMarks.ReplaceAllString(pg.Markdown, ""))...)
	}
	return strings.Join(words, " "), nil
}
