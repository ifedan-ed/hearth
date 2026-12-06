package ocrtext

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestLiteLLMReads: with OCR_INDEX_MODEL naming a LiteLLM model, a
// picture goes to the proxy's /v1/ocr (a stand-in here) with Hearth's
// key, the model named and the picture as a data URL; the pages' Markdown
// comes back as the text, without the image references, read by that
// model, and Choose names it whatever the load. A failing proxy is the
// reading's failure: no other reader is tried (there is none to try).
func TestLiteLLMReads(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/ocr" || r.Header.Get("Authorization") != "Bearer sk-hearth" {
			http.Error(w, "wrong path or key: "+r.URL.Path, http.StatusUnauthorized)
			return
		}
		if fail.Load() {
			http.Error(w, `{"error":"provider down"}`, http.StatusBadGateway)
			return
		}
		var in struct {
			Model    string            `json:"model"`
			Document map[string]string `json:"document"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Model != "mistral-ocr" || in.Document["type"] != "image_url" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		data, ok := strings.CutPrefix(in.Document["image_url"], "data:image/png;base64,")
		raw, err := base64.StdEncoding.DecodeString(data)
		if !ok || err != nil {
			http.Error(w, "not a PNG data URL", http.StatusBadRequest)
			return
		}
		if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
			http.Error(w, "not a PNG", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "ocr", "model": in.Model, "pages": []map[string]any{
			{"index": 0, "markdown": "# HELLO OCR WORLD\n\n![img-0.jpeg](img-0.jpeg)\n\nSEARCHABLE TEXT"}}})
	}))
	defer standin.Close()

	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewGray(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	r := NewLiteLLM(standin.URL+"/", "sk-hearth", "mistral-ocr", nil, nil)
	model, _ := r.Choose()
	if model != "mistral-ocr" {
		t.Fatalf("Choose: %q", model)
	}
	got, err := r.Recognise(context.Background(), "scan.png", "image/png", pic.Bytes(), 1, model)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "# HELLO OCR WORLD\n\nSEARCHABLE TEXT" || got.Pages != 1 || got.Model != "mistral-ocr" {
		t.Fatalf("reading: %+v", got)
	}

	fail.Store(true)
	if _, err := r.Recognise(context.Background(), "scan.png", "image/png", pic.Bytes(), 1, model); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("a failing proxy: %v", err)
	}
	// A picture the proxy is not sent as it is, with no picture engine
	// to draw it: not read, and nothing sent.
	before := calls.Load()
	if _, err := r.Recognise(context.Background(), "scan.tiff", "image/tiff", []byte("II*\x00"), 1, model); err != ErrNotReadable {
		t.Fatalf("a TIFF without the picture engine: %v", err)
	}
	if calls.Load() != before {
		t.Fatal("the TIFF was sent")
	}
}
