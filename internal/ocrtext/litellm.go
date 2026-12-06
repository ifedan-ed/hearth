package ocrtext

// Reading through a LiteLLM OCR model (OCR_INDEX_MODEL; Maintainer,
// 2026-12-06: Mistral OCR by default, a Vertex one selectable, Hearth's
// own helper still a choice). Every model call goes through the proxy,
// never to a provider; its key is Hearth's LiteLLM key. The proxy's
// /v1/ocr answers each page's text as Markdown, without word positions,
// which is all the content index keeps: Recognise text and the detection
// of places to sign, which need positions, stay on the helper.
//
// A failure is the reading's failure (the index retries the page and
// then marks it failed); no other reader is tried.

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
	"time"

	"hearth/internal/imageops"
	"hearth/internal/pdfengine"
)

// litellmOCR is a LiteLLM OCR model on the proxy.
type litellmOCR struct {
	url, key, model string
	http            *http.Client
}

// cloudTimeout bounds one page's request: a page is a few megabytes up
// and a few kilobytes back; the provider's own queue is the slow part.
const cloudTimeout = 3 * time.Minute

// NewLiteLLM is the recogniser that reads through the LiteLLM model
// named model at the proxy at url (its key key). pdf draws a PDF's pages
// (nil: PDFs are not read); images draws pictures the model does not
// take as they are (nil: only PNG and JPEG are read).
func NewLiteLLM(url, key, model string, pdf *pdfengine.Engine, images *imageops.Engine) *Recogniser {
	return &Recogniser{pdf: pdf, images: images,
		cloud: &litellmOCR{url: strings.TrimRight(url, "/"), key: key, model: model, http: &http.Client{Timeout: cloudTimeout}}}
}

// cloudDirect are the picture formats sent as they are; any other is
// drawn as a PNG first (the providers' common ground).
var cloudDirect = map[string]string{"image/png": "png", "image/jpeg": "jpg"}

// imageMarks are the Markdown image references a page's text carries for
// pictures cut out of it ("![img-0.jpeg](img-0.jpeg)"): no words to find.
var imageMarks = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)

// blankRuns are the empty lines a dropped reference leaves: one is kept.
var blankRuns = regexp.MustCompile(`\n\s*\n(\s*\n)+`)

// read sends one picture and answers its text.
func (c *litellmOCR) read(ctx context.Context, data []byte, ext string) (string, error) {
	mime := "image/png"
	if ext == "jpg" {
		mime = "image/jpeg"
	}
	body, err := json.Marshal(map[string]any{
		"model": c.model,
		"document": map[string]string{
			"type":      "image_url",
			"image_url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
		},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/ocr", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("ocrtext: %s: %w", c.model, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return "", fmt.Errorf("ocrtext: %s: %w", c.model, err)
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ocrtext: %s answered %d: %s", c.model, res.StatusCode, excerpt(raw))
	}
	var out struct {
		Pages []struct {
			Markdown string `json:"markdown"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("ocrtext: %s: the answer: %w", c.model, err)
	}
	parts := make([]string, 0, len(out.Pages))
	for _, p := range out.Pages {
		if t := strings.TrimSpace(blankRuns.ReplaceAllString(imageMarks.ReplaceAllString(p.Markdown, ""), "\n\n")); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// maxAnswer bounds what is read of an answer: a page's text is
// kilobytes.
const maxAnswer = 16 << 20

// excerpt is the start of an error's body, for the log and the admin.
func excerpt(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
