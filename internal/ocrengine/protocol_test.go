package ocrengine

import (
	"strings"
	"testing"
)

// line is one answer line for picture name.
func line(name, model, body string) string {
	return `{"image":"` + name + `","model":"` + model + `","sandbox":"seccomp+landlock",` + body + "}\n"
}

const page = `"width":200,"height":100,"ms":12,"peak_kb":900,"lines":[` +
	`{"words":[{"text":"Hello","quad":[10,10,60,10,60,30,10,30],"conf":0.97},{"text":"there","quad":[70,10,120,10,120,30,70,30],"conf":0.97}]},` +
	`{"words":[{"text":"next","quad":[10,40,50,40,50,60,10,60],"conf":0.9}]}]`

// The answer is read page by page, in order; a picture the helper could
// not read is its own page's error, the rest stand.
func TestDecodeReadsEveryPicturesAnswer(t *testing.T) {
	out := line("p1.png", "small", page) + line("p2.png", "small", `"error":"the picture cannot be read"`)
	pages, err := decode([]byte(out), []string{"p1.png", "p2.png"}, Small)
	if err != nil || len(pages) != 2 {
		t.Fatalf("%v %v", pages, err)
	}
	p := pages[0]
	if p.Err != nil || p.Width != 200 || p.Height != 100 || p.Model != Small || p.Ms != 12 || p.PeakKB != 900 || p.Sandbox != "seccomp+landlock" {
		t.Fatalf("page 1: %+v", p)
	}
	if len(p.Lines) != 2 || p.Lines[0].Words[1].Text != "there" || p.Lines[0].Words[1].Quad[0] != 70 {
		t.Fatalf("lines: %+v", p.Lines)
	}
	if pages[1].Err == nil || !strings.Contains(pages[1].Err.Error(), "cannot be read") {
		t.Fatalf("page 2: %+v", pages[1])
	}
}

// Anything that is not a page's answer is a broken reading, never
// passed on.
func TestDecodeRefusesBrokenAnswers(t *testing.T) {
	names := []string{"p1.png"}
	word := func(w string) string {
		return `"width":200,"height":100,"lines":[{"words":[` + w + `]}]`
	}
	for what, out := range map[string]string{
		"not JSON":           "{nope\n",
		"another picture":    line("p9.png", "small", page),
		"another model":      line("p1.png", "tiny", page),
		"too many answers":   line("p1.png", "small", page) + line("p1.png", "small", page),
		"none":               "",
		"no size":            line("p1.png", "small", `"width":0,"height":100,"lines":[]`),
		"a box off the page": line("p1.png", "small", word(`{"text":"x","quad":[10,10,900,10,900,30,10,30],"conf":0.5}`)),
		"a confidence of 2":  line("p1.png", "small", word(`{"text":"x","quad":[10,10,20,10,20,30,10,30],"conf":2}`)),
		"an empty word":      line("p1.png", "small", word(`{"text":"  ","quad":[10,10,20,10,20,30,10,30],"conf":0.5}`)),
		"a short box":        line("p1.png", "small", word(`{"text":"x","quad":[10,10,20,10,20,30,10],"conf":0.5}`)),
	} {
		if pages, err := decode([]byte(out), names, Small); err == nil {
			t.Fatalf("%s: accepted: %+v", what, pages)
		}
	}
}

// Text keeps the reading order, a line a line, and breaks the text
// where the page does: a gap of more than a line, or the next column's
// top.
func TestTextBreaksWhereThePageDoes(t *testing.T) {
	w := func(text string, x, y float64) Word {
		return Word{Text: text, Quad: [8]float64{x, y, x + 40, y, x + 40, y + 10, x, y + 10}, Conf: 0.9}
	}
	p := Page{Lines: []Line{
		{Words: []Word{w("Refund", 10, 10), w("policy", 55, 11)}},
		{Words: []Word{w("Within", 10, 24), w("30", 55, 24), w("days", 100, 23)}},
		{Words: []Word{w("Contact", 10, 60)}}, // after a gap of more than a line
		{Words: []Word{w("Second", 300, 10)}}, // the next column's top
		{Words: []Word{w("column", 300, 24)}},
		{},
	}}
	if got, want := p.Text(), "Refund policy\nWithin 30 days\n\nContact\n\nSecond\ncolumn"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if (Page{}).Text() != "" {
		t.Fatal("no lines gave text")
	}
}

// fixed is a machine at the given memory and processor figures.
type fixed struct{ mem, cpu float64 }

func (f fixed) Pressure() (float64, float64) { return f.mem, f.cpu }

func TestChooseTinyWhenBusy(t *testing.T) {
	th := Thresholds{MemoryPercent: 65, CPUPercent: 70}
	for _, c := range []struct {
		load Pressure
		want Model
	}{
		{nil, Small},
		{fixed{40, 50}, Small},
		{fixed{65, 0}, Tiny},
		{fixed{10, 70}, Tiny},
		{fixed{64.9, 69.9}, Small},
	} {
		e := &Engine{cfg: Config{Load: c.load, Tiny: th}}
		if got, why := e.Choose(); got != c.want || (got == Tiny) != (why != "") {
			t.Fatalf("%+v: %s %q, want %s", c.load, got, why, c.want)
		}
	}
	if m, _ := (*Engine)(nil).Choose(); m != Small {
		t.Fatal("no helper chose tiny")
	}
	if m, _ := (&Engine{cfg: Config{Load: fixed{99, 99}}}).Choose(); m != Small {
		t.Fatal("zero thresholds chose tiny")
	}
}
