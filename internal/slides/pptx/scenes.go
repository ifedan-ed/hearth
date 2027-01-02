package pptx

import (
	"math"
	"time"

	"hearth/internal/slides/fonts"
	"hearth/internal/slides/layout"
)

// Write writes laid-out slides as a .pptx: every scene's shapes, lines and
// text boxes as native, editable PowerPoint shapes, its pictures as
// pictures (media gives their bytes; nil: none), with the speaker notes.
// author is the person it is made for (the file's creator), created its
// creation time.
func Write(title, author string, scenes []layout.Scene, created time.Time, media layout.MediaFunc) ([]byte, error) {
	deck := New(title, author, created)
	for _, scene := range scenes {
		slide := deck.AddSlide()
		slide.SetName(scene.Name)
		slide.SetBackground(scene.Background)
		slide.SetNotes(scene.Notes, deck)
		for _, element := range scene.Elements {
			switch e := element.(type) {
			case *layout.Box:
				shape := Shape{Name: e.Name, X: emu(e.X), Y: emu(e.Y), W: emu(e.W), H: emu(e.H), Preset: e.Preset, Fill: e.Fill, Line: e.Line, LineW: emu(e.LineW)}
				if e.Preset == "roundRect" && e.Radius > 0 {
					shape.Adjust = math.Min(0.5, e.Radius/math.Min(e.W, e.H))
				}
				slide.AddShape(shape)
			case *layout.Stroke:
				slide.AddLine(Line{Name: e.Name, X1: emu(e.X1), Y1: emu(e.Y1), X2: emu(e.X2), Y2: emu(e.Y2), Color: e.Color, Width: emu(e.Width), Arrow: e.Arrow})
			case *layout.Text:
				slide.AddText(textBox(e))
			case *layout.Image:
				var m layout.Media
				ok := false
				if media != nil {
					m, ok = media(e.Ref)
				}
				if !ok || (m.Mime != "image/png" && m.Mime != "image/jpeg") {
					// A picture whose bytes are gone stays a grey box in its
					// place, never a broken part.
					slide.AddShape(Shape{Name: e.Name, X: emu(e.X), Y: emu(e.Y), W: emu(e.W), H: emu(e.H), Preset: Rect, Fill: "E2E8F0"})
					continue
				}
				slide.AddPicture(deck, Picture{Name: e.Name, X: emu(e.X), Y: emu(e.Y), W: emu(e.W), H: emu(e.H), Descr: e.Alt, Key: e.Ref,
					Media: m})
			}
		}
	}
	return deck.Bytes()
}

// textBox is a fitted block as a text box: its paragraphs at the fitted
// size, so PowerPoint wraps them where they were measured to wrap. A block
// in which a word was broken (a word too wide for any line) is written as
// its measured lines instead, with a line break where the word was
// broken, since PowerPoint would push the whole word to a line of its own
// and overflow there.
func textBox(t *layout.Text) TextBox {
	box := TextBox{Name: t.Name, X: emu(t.X), Y: emu(t.Y), W: emu(t.W), H: emu(t.H), Anchor: t.Anchor}
	broken := t.Fit.Broken()
	for i, p := range t.Paras {
		paragraph := Paragraph{Align: t.Align, SpaceBefore: p.Gap * t.Fit.LineHeight}
		if t.Spacing != 1 {
			paragraph.LineSpacing = t.Spacing
		}
		if i == 0 {
			paragraph.SpaceBefore = 0
		}
		run := func(text string, face fonts.Face) Run {
			return Run{Text: text, Size: t.Fit.Size, Bold: face.Bold, Italic: face.Italic, Color: t.Color, Font: face.Family}
		}
		if broken {
			paragraph.Runs = linesAsRuns(t.Fit.Lines, i, run)
		} else {
			for _, s := range p.Spans {
				r := run(s.Text, t.Family.Style(s.Bold, s.Italic))
				r.Link = s.Link
				paragraph.Runs = append(paragraph.Runs, r)
			}
		}
		box.Paragraphs = append(box.Paragraphs, paragraph)
	}
	return box
}

// linesAsRuns is paragraph para's measured lines as runs: a space between
// lines that were wrapped at a space (PowerPoint wraps there itself), a
// line break between the two parts of a broken word.
func linesAsRuns(lines []layout.Line, para int, run func(string, fonts.Face) Run) []Run {
	var runs []Run
	for _, l := range lines {
		if l.Para != para {
			continue
		}
		if len(runs) > 0 {
			if l.Joined {
				brk := runs[len(runs)-1]
				brk.Text, brk.Break = "", true
				runs = append(runs, brk)
			} else {
				runs[len(runs)-1].Text += " "
			}
		}
		for _, pc := range l.Pieces {
			if pc.Spaced {
				runs[len(runs)-1].Text += " "
			}
			r := run(pc.Text, pc.Face)
			r.Link = pc.Link
			runs = append(runs, r)
		}
	}
	return runs
}

func emu(points float64) int64 { return int64(math.Round(points * EmuPerPt)) }
