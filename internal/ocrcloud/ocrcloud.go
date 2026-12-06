// Package ocrcloud reads the words of pictures through a provider
// instead of Hearth's own helper (OCR_PROVIDER; decisions.md, "One text
// recognition provider"):
//
//   - google-vision: Cloud Vision's DOCUMENT_TEXT_DETECTION, called
//     directly at vision.googleapis.com with the key in
//     GOOGLE_VISION_API_KEY_FILE (Maintainer's choice: it is not a language
//     model, so not through LiteLLM). Every word comes with its box, so
//     Recognise text lays a selectable layer and Fill & Sign finds places
//     on scans as with the helper.
//   - mistral: Mistral OCR through the LiteLLM proxy's /v1/ocr (model
//     mistral-ocr). Text only: a page's text is one word over the whole
//     picture, searchable but not selectable word by word, and no place
//     can be found from it.
//
// Both are ocrengine.Readers, so the index (internal/ocrtext) and
// Recognise text (internal/pdfops) use whichever is set without knowing
// which. A provider's failure is the reading's failure: nothing else is
// tried. The key never reaches a log: Vision's goes in a header, not the
// address, and errors carry the provider's message, never the request.
package ocrcloud

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg" // the pictures' sizes
	_ "image/png"
	"strings"
	"time"

	"hearth/internal/ocrengine"
)

// requestTimeout bounds one picture's request: a page is a few megabytes
// up and some kilobytes back; the provider's queue is the slow part.
const requestTimeout = 3 * time.Minute

// maxAnswer bounds what is read of an answer: Vision's for a dense page
// (every symbol with its box) is a few megabytes.
const maxAnswer = 64 << 20

// size is a picture's width and height in pixels, which the words' boxes
// are in and which Recognise text checks against the page it drew.
func size(p ocrengine.Picture) (int, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(p.Data))
	if err != nil {
		return 0, 0, fmt.Errorf("ocrcloud: the picture: %w", err)
	}
	return cfg.Width, cfg.Height, nil
}

// mimeOf is a picture's type from its extension: the drawings are PNG,
// pictures sent as they are PNG or JPEG (ocrtext).
func mimeOf(p ocrengine.Picture) string {
	switch strings.ToLower(p.Ext) {
	case "jpg", "jpeg":
		return "image/jpeg"
	}
	return "image/png"
}

// excerpt is the start of an error's body: what the provider said.
func excerpt(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
