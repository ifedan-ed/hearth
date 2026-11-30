package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
)

// Pictures from an image model, through LiteLLM's image endpoints
// (POST /v1/images/generations and /v1/images/edits, the OpenAI shape):
// the provider and its key live in LiteLLM, Hearth names only the model an
// admin chose (/model/info mode image_generation). A picture comes back as
// data (b64_json), never as a link Hearth would have to fetch from a
// provider; and a picture sent to be edited goes as the bytes themselves,
// so no Hearth address ever reaches a provider.

// ModeImage is /model/info's mode of image models.
const ModeImage = "image_generation"

// MaxImage is the largest picture read back from an image model (a
// 4096-pixel PNG is about 30 MB; a model's usual 1024 to 1536 pixels a few).
const MaxImage = 40 << 20

// Image is a picture an image model made.
type Image struct {
	// Data is the picture's bytes as the model gave them (PNG, JPEG or
	// WebP); the caller has the picture engine check it before use.
	Data []byte
	// Revised is the prompt as the model rewrote it, when it says.
	Revised string
}

// ImageRequest is one picture to make: Prompt says what; Size is the
// model's size ("1024x1024", "1536x1024", "auto"; "" leaves it to the
// model). Source, for an edit, is the picture to change and SourceType
// its MIME type.
type ImageRequest struct {
	Model      string
	Prompt     string
	Size       string
	Source     []byte
	SourceType string
}

// Generate asks an image model for one picture.
func (c *Client) Generate(ctx context.Context, r ImageRequest) (Image, error) {
	body := map[string]any{"model": r.Model, "prompt": r.Prompt, "n": 1}
	if r.Size != "" {
		body["size"] = r.Size
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Image{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL("/v1/images/generations"), bytes.NewReader(raw))
	if err != nil {
		return Image{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.image(req)
}

// Edit asks an image model to change a picture (r.Source) as r.Prompt
// says, for one new picture. The picture goes as a file in the request.
func (c *Client) Edit(ctx context.Context, r ImageRequest) (Image, error) {
	if len(r.Source) == 0 || !strings.HasPrefix(r.SourceType, "image/") {
		return Image{}, fmt.Errorf("llm: an edit needs the picture and its image type")
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	field := func(k, v string) { _ = w.WriteField(k, v) }
	field("model", r.Model)
	field("prompt", r.Prompt)
	field("n", "1")
	if r.Size != "" {
		field("size", r.Size)
	}
	ext := strings.TrimPrefix(r.SourceType, "image/")
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="image"; filename="picture.`+ext+`"`)
	h.Set("Content-Type", r.SourceType)
	part, err := w.CreatePart(h)
	if err != nil {
		return Image{}, err
	}
	if _, err := part.Write(r.Source); err != nil {
		return Image{}, err
	}
	if err := w.Close(); err != nil {
		return Image{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL("/v1/images/edits"), &b)
	if err != nil {
		return Image{}, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	return c.image(req)
}

// image sends an image request on the streaming client (a picture can
// take a minute or two to make; the caller's context bounds it) and reads
// the one picture back.
func (c *Client) image(req *http.Request) (Image, error) {
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.stream.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return Image{}, req.Context().Err()
		}
		return Image{}, &Error{Status: http.StatusBadGateway, Reason: "LiteLLM did not answer"}
	}
	defer resp.Body.Close()
	// Base64 is a third larger than the picture.
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxImage*4/3+(1<<20)))
	if err != nil {
		return Image{}, &Error{Status: http.StatusBadGateway, Reason: "the image model's answer broke off"}
	}
	if resp.StatusCode != http.StatusOK {
		return Image{}, &Error{Status: resp.StatusCode, Reason: Reason(data)}
	}
	var out struct {
		Data []struct {
			B64     string `json:"b64_json"`
			URL     string `json:"url"`
			Revised string `json:"revised_prompt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return Image{}, &Error{Status: http.StatusBadGateway, Reason: "the image model's answer was not JSON"}
	}
	if len(out.Data) == 0 {
		return Image{}, &Error{Status: http.StatusBadGateway, Reason: "the image model made no picture"}
	}
	d := out.Data[0]
	if d.B64 == "" {
		// A link would have to be fetched from the provider; Hearth takes
		// pictures only as data.
		return Image{}, &Error{Status: http.StatusBadGateway, Reason: "the image model answered with a link instead of the picture"}
	}
	pic, err := base64.StdEncoding.DecodeString(d.B64)
	if err != nil || len(pic) == 0 || len(pic) > MaxImage {
		return Image{}, &Error{Status: http.StatusBadGateway, Reason: "the image model's picture could not be read"}
	}
	return Image{Data: pic, Revised: d.Revised}, nil
}
