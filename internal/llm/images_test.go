package llm

import (
	"bytes"
	"context"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hearth/internal/llm/llmtest"
)

// TestToolPicturesLeadIsTheStandIns: the stand-in model knows the message
// that carries tool pictures by the same words.
func TestToolPicturesLeadIsTheStandIns(t *testing.T) {
	if ToolPictures != llmtest.ToolPictures {
		t.Fatal("llm.ToolPictures and llmtest.ToolPictures differ")
	}
}

// TestImages: a picture is made and changed through LiteLLM's image
// endpoints, the picture to change going as the bytes themselves; the
// image models are listed by their mode; a chat model is refused with
// LiteLLM's reason; an answer with only a link is refused, never fetched.
func TestImages(t *testing.T) {
	stand := llmtest.New()
	srv := httptest.NewServer(stand)
	defer srv.Close()
	c := New(srv.URL, llmtest.Key)
	ctx := context.Background()
	models, err := c.Models(ctx, ModeImage)
	if err != nil || len(models) != 1 || models[0] != llmtest.ImageModel {
		t.Fatalf("image models %v %v", models, err)
	}
	img, err := c.Generate(ctx, ImageRequest{Model: llmtest.ImageModel, Prompt: "a lighthouse", Size: "1024x1024"})
	if err != nil || !bytes.HasPrefix(img.Data, []byte("\x89PNG")) {
		t.Fatalf("generate: %v %d bytes", err, len(img.Data))
	}
	src := llmtest.Picture(8, 8, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	if _, err := c.Edit(ctx, ImageRequest{Model: llmtest.ImageModel, Prompt: "brighter", Source: src, SourceType: "image/png"}); err != nil {
		t.Fatal(err)
	}
	calls := stand.ImageCalls()
	if len(calls) != 2 || calls[0].Edit || !calls[1].Edit || calls[1].SourceType != "image/png" || calls[1].SourceSize != len(src) || calls[1].Prompt != "brighter" {
		t.Fatalf("calls %+v", calls)
	}
	if _, err := c.Generate(ctx, ImageRequest{Model: "standin", Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "not an image model") {
		t.Fatalf("a chat model: %v", err)
	}
	link := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"url":"https://provider.example/p.png"}]}`))
	}))
	defer link.Close()
	if _, err := New(link.URL, "k").Generate(ctx, ImageRequest{Model: "m", Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "link instead") {
		t.Fatalf("a link: %v", err)
	}
}
