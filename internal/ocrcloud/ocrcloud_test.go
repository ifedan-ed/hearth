package ocrcloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"hearth/internal/ocrengine"
)

// blank is a PNG of w x h, the size of the page the recording was made
// of (the words' boxes are in its pixels; the stand-ins never look at
// the pixels).
func blank(t *testing.T, w, h int) ocrengine.Picture {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return ocrengine.Picture{Data: b.Bytes(), Ext: "png"}
}

// testdata/vision-contract-p1.json is Google Vision's real answer
// (DOCUMENT_TEXT_DETECTION, 2026-12-06) for page 1 of
// web/e2e/fixtures/scanned-contract.pdf as Recognise text draws it
// (ocr_render: 2544 x 3293), kept to the fields read: pages, blocks,
// paragraphs, words with their boxes, their symbols' text and breaks.

// TestVisionReadsWordsWithBoxes: the key goes in the X-Goog-Api-Key
// header (never the address), the picture as content with
// DOCUMENT_TEXT_DETECTION, and the recorded answer becomes the helper's
// lines: every word with its box inside the picture, lines ended at
// Vision's line breaks, in Vision's order.
func TestVisionReadsWordsWithBoxes(t *testing.T) {
	recorded, err := os.ReadFile("testdata/vision-contract-p1.json")
	if err != nil {
		t.Fatal(err)
	}
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Requests []struct {
				Image    struct{ Content string } `json:"image"`
				Features []struct{ Type string }  `json:"features"`
			} `json:"requests"`
		}
		if r.Header.Get("X-Goog-Api-Key") != "AIza-test" || r.URL.RawQuery != "" {
			http.Error(w, "the key, in the header only", http.StatusForbidden)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Requests) != 1 || len(in.Requests[0].Features) != 1 ||
			in.Requests[0].Features[0].Type != "DOCUMENT_TEXT_DETECTION" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if _, err := base64.StdEncoding.DecodeString(in.Requests[0].Image.Content); err != nil {
			http.Error(w, "bad picture", http.StatusBadRequest)
			return
		}
		_, _ = w.Write(recorded)
	}))
	defer standin.Close()

	v := NewVision("AIza-test", standin.URL)
	if !v.Placed() {
		t.Fatal("Vision's words are placed")
	}
	pages, err := v.Read(context.Background(), ModelVision, []ocrengine.Picture{blank(t, 2544, 3293)})
	if err != nil {
		t.Fatal(err)
	}
	p := pages[0]
	if p.Err != nil || p.Width != 2544 || p.Height != 3293 || p.Model != ModelVision {
		t.Fatalf("page: %+v", p)
	}
	words, found := 0, false
	for _, l := range p.Lines {
		for _, w := range l.Words {
			words++
			for i, c := range w.Quad {
				lim := 2544.0
				if i%2 == 1 {
					lim = 3293
				}
				if c < -100 || c > lim+100 {
					t.Fatalf("a box off the page: %q %v", w.Text, w.Quad)
				}
			}
			if strings.EqualFold(strings.Trim(w.Text, "()"), "signature") {
				found = true
			}
		}
	}
	if words < 350 || len(p.Lines) < 60 || !found {
		t.Fatalf("%d words on %d lines, signature found %v", words, len(p.Lines), found)
	}
	if text := p.Text(); !strings.Contains(text, "DESIGNATION, CHANGE, OR REVOCATION OF BENEFICIARY") {
		t.Fatalf("the title line: %q", text[:min(400, len(text))])
	}
}

// TestVisionFailures: a refusal is the reading's failure, saying what
// Google said, and never carries the key; the refusal of one picture is
// that page's alone.
func TestVisionFailures(t *testing.T) {
	var status atomic.Int32
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status.Load() == 200 {
			_, _ = w.Write([]byte(`{"responses":[{"error":{"code":8,"message":"Quota exceeded."}}]}`))
			return
		}
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"API key not valid."}}`))
	}))
	defer standin.Close()
	v := NewVision("AIza-secret-key", standin.URL)
	pic := blank(t, 40, 20)
	for _, c := range []struct {
		status int32
		want   string
	}{{403, "API key not valid"}, {400, "API key not valid"}, {200, "Quota exceeded"}} {
		status.Store(c.status)
		_, err := v.Read(context.Background(), ModelVision, []ocrengine.Picture{pic})
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "AIza-secret-key") {
			t.Fatalf("%d: %v", c.status, err)
		}
	}
}

// A page too large for one request is sent smaller, in the same pixels; one
// that Vision refuses is that page's failure, and the others are read.
func TestVisionLargeAndRefusedPages(t *testing.T) {
	var asked atomic.Int32
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var in struct {
			Requests []struct{ Image struct{ Content []byte } }
		}
		if err := json.Unmarshal(raw, &in); err != nil || len(raw) > 10_000_000 {
			t.Errorf("a request of %d bytes: %v", len(raw), err)
		}
		switch asked.Add(1) {
		case 1:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Request payload size exceeds the limit."}}`))
		case 2:
			_, _ = w.Write([]byte(`{"responses":[{"error":{"code":3,"message":"Bad image data."}}]}`))
		default:
			if cfg, kind, err := image.DecodeConfig(bytes.NewReader(in.Requests[0].Image.Content)); err != nil || kind != "jpeg" || cfg.Width != 1800 || cfg.Height != 1700 {
				t.Errorf("the large page was sent as %s, %d x %d: %v", kind, cfg.Width, cfg.Height, err)
			}
			_, _ = w.Write([]byte(`{"responses":[{}]}`))
		}
	}))
	defer standin.Close()
	grain := image.NewNRGBA(image.Rect(0, 0, 1800, 1700))
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range grain.Pix {
		grain.Pix[i] = 0xFF
		if i%4 != 3 {
			grain.Pix[i] = uint8(rnd.Uint32())
		}
	}
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, grain); err != nil || b.Len() <= maxPicture {
		t.Fatalf("the large page has %d bytes: %v", b.Len(), err)
	}
	pages, err := NewVision("key", standin.URL).Read(context.Background(), ModelVision,
		[]ocrengine.Picture{blank(t, 40, 20), blank(t, 40, 20), {Data: b.Bytes(), Ext: "png"}})
	if err != nil || len(pages) != 3 {
		t.Fatalf("%d pages: %v", len(pages), err)
	}
	if pages[0].Err == nil || pages[1].Err == nil || pages[2].Err != nil || pages[2].Width != 1800 {
		t.Fatalf("the pages: %v, %v, %v (%d wide)", pages[0].Err, pages[1].Err, pages[2].Err, pages[2].Width)
	}
}

// TestMistralReadsTextAsOneBlock: Mistral OCR through the LiteLLM
// proxy's /v1/ocr (a stand-in here) with Hearth's key and the model
// mistral-ocr; its Markdown, without picture references, comes back as
// one word over the whole picture, as it has no word boxes. A failing
// proxy is the reading's failure.
func TestMistralReadsTextAsOneBlock(t *testing.T) {
	var fail atomic.Bool
	standin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string            `json:"model"`
			Document map[string]string `json:"document"`
		}
		if r.URL.Path != "/v1/ocr" || r.Header.Get("Authorization") != "Bearer sk-hearth" ||
			json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != MistralModel || !strings.HasPrefix(in.Document["image_url"], "data:image/png;base64,") {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if fail.Load() {
			http.Error(w, `{"error":"provider down"}`, http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "ocr", "pages": []map[string]any{
			{"index": 0, "markdown": "# HELLO OCR WORLD\n\n![img-0.jpeg](img-0.jpeg)\n\nSIGNATURE: ____"}}})
	}))
	defer standin.Close()
	m := NewMistral(standin.URL+"/", "sk-hearth")
	if m.Placed() {
		t.Fatal("Mistral's words have no places")
	}
	pages, err := m.Read(context.Background(), ModelMistral, []ocrengine.Picture{blank(t, 300, 400)})
	if err != nil {
		t.Fatal(err)
	}
	p := pages[0]
	if len(p.Lines) != 1 || len(p.Lines[0].Words) != 1 {
		t.Fatalf("lines: %+v", p.Lines)
	}
	w := p.Lines[0].Words[0]
	if w.Text != "# HELLO OCR WORLD SIGNATURE: ____" || w.Quad != [8]float64{0, 0, 300, 0, 300, 400, 0, 400} || p.Width != 300 || p.Height != 400 {
		t.Fatalf("the block: %+v (%d x %d)", w, p.Width, p.Height)
	}
	fail.Store(true)
	if _, err := m.Read(context.Background(), ModelMistral, []ocrengine.Picture{blank(t, 30, 40)}); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("a failing proxy: %v", err)
	}
}
