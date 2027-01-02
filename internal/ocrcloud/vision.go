package ocrcloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"strings"

	"hearth/internal/fault"
	"hearth/internal/ocrengine"
)

// VisionEndpoint is Cloud Vision's annotate address.
const VisionEndpoint = "https://vision.googleapis.com/v1/images:annotate"

// ModelVision is what Choose names and each page records.
const ModelVision ocrengine.Model = "google-vision"

// Vision reads through Cloud Vision's DOCUMENT_TEXT_DETECTION.
type Vision struct {
	key, endpoint string
	http          *http.Client
}

// NewVision is the reader with the API key; endpoint "" is Google's
// (tests give a stand-in's).
func NewVision(key, endpoint string) *Vision {
	if endpoint == "" {
		endpoint = VisionEndpoint
	}
	return &Vision{key: key, endpoint: endpoint, http: &http.Client{Timeout: requestTimeout}}
}

// Choose: Vision, always (the server's load is no reason to read less
// well, and nothing here runs on it).
func (v *Vision) Choose() (ocrengine.Model, string) { return ModelVision, "" }

// Placed: Vision boxes every word.
func (v *Vision) Placed() bool { return true }

// maxPicture is the largest picture sent as it is: a request's JSON may be
// at most 10 MB, and carries it a third larger.
const maxPicture = 7 << 20

// errPicture is Vision's refusal of one picture: the others are still read.
type errPicture struct{ error }

// fitting is a picture's bytes as they are sent: a large one (a colour
// page with its paper's grain) as a JPEG of the same size on white.
func fitting(p ocrengine.Picture) ([]byte, error) {
	if len(p.Data) <= maxPicture {
		return p.Data, nil
	}
	img, _, err := image.Decode(bytes.NewReader(p.Data))
	if err != nil {
		return nil, fmt.Errorf("ocrcloud: the picture: %w", err)
	}
	b := img.Bounds()
	flat := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, b.Min, draw.Over)
	var out bytes.Buffer
	for _, quality := range []int{85, 60} {
		out.Reset()
		if err := jpeg.Encode(&out, flat, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if out.Len() <= maxPicture {
			break
		}
	}
	return out.Bytes(), nil
}

// Read sends each picture in a request of its own and makes its words into
// the helper's lines. A picture Vision refuses is that page's failure.
func (v *Vision) Read(ctx context.Context, _ ocrengine.Model, pics []ocrengine.Picture) ([]ocrengine.Page, error) {
	out := make([]ocrengine.Page, 0, len(pics))
	for _, p := range pics {
		w, h, err := size(p)
		if err != nil {
			out = append(out, ocrengine.Page{Model: ModelVision, Err: err})
			continue
		}
		page := ocrengine.Page{Model: ModelVision}
		data, err := fitting(p)
		if err != nil {
			page.Err = err
		} else if page, err = v.read(ctx, data, w, h); err != nil {
			var refused errPicture
			if !errors.As(err, &refused) {
				return nil, err
			}
			page = ocrengine.Page{Model: ModelVision, Err: refused.error}
		}
		out = append(out, page)
	}
	return out, nil
}

// visionAnswer is the part of Vision's answer read: each word's box and
// its symbols, whose last says whether a line ends after it.
type visionAnswer struct {
	Responses []struct {
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		FullTextAnnotation *struct {
			Pages []struct {
				Blocks []struct {
					Paragraphs []struct {
						Words []visionWord `json:"words"`
					} `json:"paragraphs"`
				} `json:"blocks"`
			} `json:"pages"`
		} `json:"fullTextAnnotation"`
	} `json:"responses"`
}

type visionWord struct {
	BoundingBox struct {
		Vertices []struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		} `json:"vertices"`
	} `json:"boundingBox"`
	Symbols []struct {
		Text     string `json:"text"`
		Property *struct {
			DetectedBreak *struct {
				Type string `json:"type"`
			} `json:"detectedBreak"`
		} `json:"property"`
	} `json:"symbols"`
	Confidence float64 `json:"confidence"`
}

// maxWords bounds one page (a dense page has a few thousand).
const maxWords = 50000

func (v *Vision) read(ctx context.Context, picture []byte, w, h int) (ocrengine.Page, error) {
	body, err := json.Marshal(map[string]any{"requests": []any{map[string]any{
		"image":    map[string]string{"content": base64.StdEncoding.EncodeToString(picture)},
		"features": []map[string]string{{"type": "DOCUMENT_TEXT_DETECTION"}},
	}}})
	if err != nil {
		return ocrengine.Page{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.endpoint, bytes.NewReader(body))
	if err != nil {
		return ocrengine.Page{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	// In a header, never the address: an address shows in errors.
	req.Header.Set("X-Goog-Api-Key", v.key)
	res, err := v.http.Do(req)
	if err != nil {
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) && ue.Unwrap() != nil {
			err = ue.Unwrap() // the cause, without the request
		}
		return ocrengine.Page{}, fault.New(502, "ocr_provider", "Google Vision could not be reached: "+err.Error())
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return ocrengine.Page{}, fmt.Errorf("ocrcloud: google-vision: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		err := fault.New(502, "ocr_provider", fmt.Sprintf("Google Vision answered %d: %s", res.StatusCode, excerpt(raw)))
		// A wrong key is a 400 too, and no fault of the picture.
		if res.StatusCode == http.StatusBadRequest && !bytes.Contains(raw, []byte("API key")) && !bytes.Contains(raw, []byte("API_KEY")) {
			return ocrengine.Page{}, errPicture{err}
		}
		return ocrengine.Page{}, err
	}
	var a visionAnswer
	if err := json.Unmarshal(raw, &a); err != nil || len(a.Responses) != 1 {
		return ocrengine.Page{}, fmt.Errorf("ocrcloud: google-vision: an answer of %d responses (%v)", len(a.Responses), err)
	}
	r := a.Responses[0]
	if r.Error != nil {
		err := fault.New(502, "ocr_provider", fmt.Sprintf("Google Vision refused the picture (%d): %s", r.Error.Code, r.Error.Message))
		if r.Error.Code == 3 { // INVALID_ARGUMENT; others are about the account
			return ocrengine.Page{}, errPicture{err}
		}
		return ocrengine.Page{}, err
	}
	page := ocrengine.Page{Model: ModelVision, Width: w, Height: h}
	if r.FullTextAnnotation == nil {
		return page, nil // no text on it
	}
	// A box may reach a little past the picture, never far (as the
	// helper's answers are held, ocrengine check).
	slack := 0.25 * float64(max(w, h))
	words := 0
	var line ocrengine.Line
	// joined: the word before has no break after it (the next is part
	// of it).
	joined := false
	flush := func() {
		if len(line.Words) > 0 {
			page.Lines = append(page.Lines, line)
		}
		line = ocrengine.Line{}
	}
	for _, pg := range r.FullTextAnnotation.Pages {
		for _, b := range pg.Blocks {
			for _, par := range b.Paragraphs {
				for _, vw := range par.Words {
					if words++; words > maxWords {
						return ocrengine.Page{}, errors.New("ocrcloud: google-vision: more words than a page holds")
					}
					word, brk, ok := wordOf(vw, float64(w), float64(h), slack)
					if !ok {
						continue
					}
					if n := len(line.Words); n > 0 && joined {
						// No break after the word before: Vision splits
						// "DESIGNATION," and "(Signature" at their marks,
						// and the text layer writes a space after each
						// word, so they are one word again, its box from
						// the first's left edge to the second's right.
						prev := &line.Words[n-1]
						prev.Text += word.Text
						prev.Quad[2], prev.Quad[3], prev.Quad[4], prev.Quad[5] = word.Quad[2], word.Quad[3], word.Quad[4], word.Quad[5]
						prev.Conf = min(prev.Conf, word.Conf)
					} else {
						line.Words = append(line.Words, word)
					}
					joined = brk == ""
					if brk == "LINE_BREAK" || brk == "EOL_SURE_SPACE" || brk == "HYPHEN" {
						flush()
						joined = false
					}
				}
				flush() // a paragraph ends its line
				joined = false
			}
		}
	}
	return page, nil
}

// wordOf is a Vision word as the helper's: its text, its box (four
// corners from the top left, clockwise, as Vision gives them) and its
// confidence; brk is the break Vision found after it ("" none, SPACE,
// LINE_BREAK...). ok is false for a word with no text or a box that is
// not one.
func wordOf(vw visionWord, w, h, slack float64) (word ocrengine.Word, brk string, ok bool) {
	var text strings.Builder
	for _, s := range vw.Symbols {
		text.WriteString(s.Text)
	}
	if strings.TrimSpace(text.String()) == "" || len(vw.BoundingBox.Vertices) != 4 {
		return word, "", false
	}
	word.Text = text.String()
	for i, p := range vw.BoundingBox.Vertices {
		if p.X < -slack || p.X > w+slack || p.Y < -slack || p.Y > h+slack || math.IsNaN(p.X) || math.IsNaN(p.Y) {
			return word, "", false
		}
		word.Quad[2*i], word.Quad[2*i+1] = p.X, p.Y
	}
	word.Conf = min(1, max(0, vw.Confidence))
	if n := len(vw.Symbols); n > 0 && vw.Symbols[n-1].Property != nil && vw.Symbols[n-1].Property.DetectedBreak != nil {
		brk = vw.Symbols[n-1].Property.DetectedBreak.Type
		if brk == "" {
			brk = "UNKNOWN"
		}
	}
	return word, brk, true
}
