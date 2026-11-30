package ocrengine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// The helper's answer, protocol "hearth-ocr/1" (ocr/src/main.rs): one
// JSON line per picture, in the order given:
//
//	{"image":"p1.png","model":"small","width":2480,"height":3508,"ms":1840,
//	 "peak_kb":1012345,"sandbox":"seccomp+landlock",
//	 "lines":[{"words":[{"text":"Dear","quad":[x0,y0,...,y3],"conf":0.98}]}]}
//	{"image":"p2.png","model":"small","error":"the picture cannot be read: ..."}
//
// Everything is checked before Hearth uses it: a line naming another
// picture or model, a box that is not finite or lies far off the
// picture, more words than a page holds, are a broken answer (the
// reading fails), never something to pass on to the PDF engine or the
// index.

// Page is one picture's reading.
type Page struct {
	// Model is the model that read it (as the helper says).
	Model Model
	// Width and Height are the picture's, in pixels: the words' boxes
	// are in them.
	Width, Height int
	// Lines are in reading order (columns one after the other).
	Lines []Line
	// Ms is the helper's own time for the picture; PeakKB its process's
	// peak memory after it (the speed and memory budget's figures).
	Ms, PeakKB int64
	// Sandbox is what confinement held ("seccomp+landlock").
	Sandbox string
	// Err is the helper's refusal of this picture (it could not be
	// decoded); the others are still read.
	Err error
}

// Line is one line of a page.
type Line struct {
	Words []Word
}

// Word is a word and its box: four corners in the picture's pixels, top
// left first and clockwise (x right, y down), and its line's confidence,
// 0 to 1.
type Word struct {
	Text string
	Quad [8]float64
	Conf float64
}

// answer is one line as the helper writes it. A box is read as a list,
// so one of the wrong length is refused rather than filled with zeros.
type answer struct {
	Image   string `json:"image"`
	Model   string `json:"model"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Ms      int64  `json:"ms"`
	PeakKB  int64  `json:"peak_kb"`
	Sandbox string `json:"sandbox"`
	Lines   []struct {
		Words []struct {
			Text string    `json:"text"`
			Quad []float64 `json:"quad"`
			Conf float64   `json:"conf"`
		} `json:"words"`
	} `json:"lines"`
	Error string `json:"error"`
}

// Limits on one page's answer, past which it is not a page but a fault.
const (
	maxWords     = 65536
	maxTextBytes = 4 << 20
)

// decode reads the helper's answer for the pictures names, read with
// model.
func decode(out []byte, names []string, model Model) ([]Page, error) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 1<<20), maxAnswer)
	pages := make([]Page, 0, len(names))
	for sc.Scan() {
		if len(pages) == len(names) {
			return nil, errors.New("ocrengine: more answers than pictures")
		}
		var a answer
		if err := json.Unmarshal(sc.Bytes(), &a); err != nil {
			return nil, fmt.Errorf("ocrengine: an answer is not JSON: %w", err)
		}
		if a.Image != names[len(pages)] || a.Model != string(model) {
			return nil, fmt.Errorf("ocrengine: an answer for %q by %q, not %q by %q", a.Image, a.Model, names[len(pages)], model)
		}
		p := Page{Model: model, Ms: a.Ms, PeakKB: a.PeakKB, Sandbox: a.Sandbox}
		if a.Error != "" {
			p.Err = errors.New(a.Error)
		} else {
			lines, err := check(a)
			if err != nil {
				return nil, err
			}
			p.Width, p.Height, p.Lines = a.Width, a.Height, lines
		}
		pages = append(pages, p)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("ocrengine: the answer: %w", err)
	}
	if len(pages) != len(names) {
		return nil, fmt.Errorf("ocrengine: %d answers for %d pictures", len(pages), len(names))
	}
	return pages, nil
}

// check holds a page's answer to what a page can be, and gives its
// lines.
func check(a answer) ([]Line, error) {
	if a.Width <= 0 || a.Height <= 0 || a.Width > 100000 || a.Height > 100000 {
		return nil, fmt.Errorf("ocrengine: a picture of %d x %d", a.Width, a.Height)
	}
	// A box may reach a little past the picture (the detector widens a
	// line's box), never far.
	slack := 0.25 * float64(max(a.Width, a.Height))
	words, text := 0, 0
	lines := make([]Line, 0, len(a.Lines))
	for _, l := range a.Lines {
		line := Line{Words: make([]Word, 0, len(l.Words))}
		for _, w := range l.Words {
			words++
			text += len(w.Text)
			if words > maxWords || text > maxTextBytes {
				return nil, errors.New("ocrengine: more words than a page holds")
			}
			if strings.TrimSpace(w.Text) == "" || math.IsNaN(w.Conf) || w.Conf < 0 || w.Conf > 1 {
				return nil, fmt.Errorf("ocrengine: a word %q of confidence %v", w.Text, w.Conf)
			}
			if len(w.Quad) != 8 {
				return nil, fmt.Errorf("ocrengine: a box of %d numbers", len(w.Quad))
			}
			out := Word{Text: w.Text, Conf: w.Conf}
			for i, v := range w.Quad {
				lim := float64(a.Width)
				if i%2 == 1 {
					lim = float64(a.Height)
				}
				if math.IsNaN(v) || math.IsInf(v, 0) || v < -slack || v > lim+slack {
					return nil, fmt.Errorf("ocrengine: a box off the picture: %v", w.Quad)
				}
				out.Quad[i] = v
			}
			line.Words = append(line.Words, out)
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// Text is the page's words as text: a line a line, words apart by a
// space, and a blank line where the page breaks into another block (a
// gap of more than a line, or the next column's top), so the index's
// parts break where the page does.
func (p Page) Text() string {
	var b strings.Builder
	var lastTop, lastBottom, lastH float64
	for _, l := range p.Lines {
		if len(l.Words) == 0 {
			continue
		}
		top, bottom := l.extent()
		h := bottom - top
		if b.Len() > 0 {
			gap := top - lastBottom
			switch {
			case gap > math.Max(h, lastH) || top < lastTop-math.Max(h, lastH):
				b.WriteString("\n\n")
			default:
				b.WriteByte('\n')
			}
		}
		for j, w := range l.Words {
			if j > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(strings.TrimSpace(w.Text))
		}
		lastTop, lastBottom, lastH = top, bottom, h
	}
	return b.String()
}

// extent is the line's top and bottom: the median of its words' tops and
// bottoms, so one tall word (a capital, a tilted line's end) does not
// stretch it.
func (l Line) extent() (top, bottom float64) {
	tops, bottoms := make([]float64, len(l.Words)), make([]float64, len(l.Words))
	for i, w := range l.Words {
		q := w.Quad
		tops[i] = math.Min(math.Min(q[1], q[3]), math.Min(q[5], q[7]))
		bottoms[i] = math.Max(math.Max(q[1], q[3]), math.Max(q[5], q[7]))
	}
	return median(tops), median(bottoms)
}

func median(v []float64) float64 {
	slices.Sort(v)
	return v[len(v)/2]
}
