package gen

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"time"
)

// mediaSet names a notebook's resource files by kind, for pages to show.
type mediaSet struct {
	pictures, ink, sketches, attachments []string
}

// media makes a notebook's resource files: n of each kind, named as
// Hearth names resources (an 8-hex prefix, then the name).
func (g *gen) media(n int) ([]Resource, mediaSet) {
	var rs []Resource
	var set mediaSet
	add := func(list *[]string, name string, data []byte) {
		name = fmt.Sprintf("%08x-%s", g.r.Uint32(), name)
		rs = append(rs, Resource{Name: name, Data: data})
		*list = append(*list, name)
	}
	for i := range n {
		add(&set.pictures, fmt.Sprintf("picture-%d.png", i+1), g.picture(120+g.r.IntN(200), 80+g.r.IntN(120)))
		add(&set.ink, "ink.ink.svg", g.ink(800, 200+g.r.IntN(200)))
		add(&set.sketches, "sketch.excalidraw.png", g.sketch())
	}
	add(&set.attachments, "lab-results.pdf", g.pdf())
	add(&set.attachments, "dataset.zip", g.zipFile())
	add(&set.attachments, "readme.txt", []byte(g.sentences(6)+"\n"))
	return rs, set
}

// picture is a PNG of soft colour bands.
func (g *gen) picture(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	c0 := [3]int{g.r.IntN(256), g.r.IntN(256), g.r.IntN(256)}
	c1 := [3]int{g.r.IntN(256), g.r.IntN(256), g.r.IntN(256)}
	for y := range h {
		for x := range w {
			t := float64(x+y) / float64(w+h)
			band := 0.5 + 0.5*math.Sin(float64(y)/7)
			img.Set(x, y, color.RGBA{
				uint8(float64(c0[0])*(1-t) + float64(c1[0])*t*band),
				uint8(float64(c0[1])*(1-t) + float64(c1[1])*t),
				uint8(float64(c0[2])*(1-t)*band + float64(c1[2])*t), 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img) // writing to memory cannot fail
	return b.Bytes()
}

// inkFile is the JSON Hearth keeps in an ink file's metadata (see
// web/src/screens/notes/ink.ts): the drawing's size and its strokes, each
// a list of points with pen pressure.
type inkFile struct {
	V       int         `json:"v"`
	W       int         `json:"w"`
	H       int         `json:"h"`
	Strokes []inkStroke `json:"strokes"`
}

type inkStroke struct {
	ID string       `json:"id"`
	C  string       `json:"c"`
	S  float64      `json:"s"`
	P  [][3]float64 `json:"p"`
}

// ink is a handwriting-like ink file: a few strokes of wavy lines, with
// the raw points (and pressure) in the metadata as Hearth writes it, and
// a simple filled outline per stroke so any viewer shows it.
func (g *gen) ink(w, h int) []byte {
	f := inkFile{V: 1, W: w, H: h}
	colors := []string{"#1d1d1f", "#0070ad", "#c90000"}
	for i := range 3 + g.r.IntN(6) {
		y0 := 30 + float64(i%6)*float64(h-60)/6
		x0 := 20 + float64(g.r.IntN(80))
		var pts [][3]float64
		for k := range 20 + g.r.IntN(40) {
			x := x0 + float64(k)*8
			if x > float64(w-20) {
				break
			}
			y := y0 + 12*math.Sin(float64(k)/2+float64(i))
			pts = append(pts, [3]float64{math.Round(x*10) / 10, math.Round(y*10) / 10, math.Round((0.3+0.5*float64(k%10)/10)*100) / 100})
		}
		f.Strokes = append(f.Strokes, inkStroke{ID: fmt.Sprintf("%012x", g.r.Uint64()&0xffffffffffff), C: colors[i%len(colors)], S: 4, P: pts})
	}
	meta, _ := json.Marshal(f) // plain data: cannot fail
	var paths strings.Builder
	for _, s := range f.Strokes {
		if len(s.P) < 2 {
			continue
		}
		// The outline: along the points 1.5 units above, back 1.5 below.
		var d strings.Builder
		for i, p := range s.P {
			fmt.Fprintf(&d, "%s%.1f,%.1f ", map[bool]string{true: "M", false: "L"}[i == 0], p[0], p[1]-1.5)
		}
		for i := len(s.P) - 1; i >= 0; i-- {
			fmt.Fprintf(&d, "L%.1f,%.1f ", s.P[i][0], s.P[i][1]+1.5)
		}
		fmt.Fprintf(&paths, `<path d="%sZ" fill="%s"/>`, d.String(), s.C)
	}
	return fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d"><metadata id="hearth-ink">%s</metadata>%s</svg>`+"\n",
		w, h, w, h, meta, paths.String())
}

// sketch is an Excalidraw-shaped PNG: a picture with the scene (two
// shapes) embedded in a tEXt chunk as Excalidraw's own export does
// (uncompressed form), so the sketch editor can open it.
func (g *gen) sketch() []byte {
	type el struct {
		ID              string `json:"id"`
		Type            string `json:"type"`
		X               int    `json:"x"`
		Y               int    `json:"y"`
		W               int    `json:"width"`
		H               int    `json:"height"`
		StrokeColor     string `json:"strokeColor"`
		BackgroundColor string `json:"backgroundColor"`
		Version         int    `json:"version"`
		Seed            int    `json:"seed"`
	}
	scene := map[string]any{
		"type": "excalidraw", "version": 2, "source": "hearth-notes-gen",
		"elements": []el{
			{ID: fmt.Sprintf("r%d", g.r.IntN(1e6)), Type: "rectangle", X: 20, Y: 20, W: 140, H: 80, StrokeColor: "#1e1e1e", BackgroundColor: "transparent", Version: 1, Seed: g.r.IntN(1e6)},
			{ID: fmt.Sprintf("e%d", g.r.IntN(1e6)), Type: "ellipse", X: 200, Y: 40, W: 90, H: 60, StrokeColor: "#1971c2", BackgroundColor: "transparent", Version: 1, Seed: g.r.IntN(1e6)},
		},
		"appState": map[string]any{"viewBackgroundColor": "#ffffff"},
		"files":    map[string]any{},
	}
	sj, _ := json.Marshal(scene)
	wrap, _ := json.Marshal(map[string]any{"version": "1", "encoding": "bstring", "compressed": false, "encoded": string(sj)})
	pic := g.picture(320, 140)
	// Insert the tEXt chunk before IEND (the last 12 bytes).
	key := "application/vnd.excalidraw+json"
	data := append(append([]byte(key), 0), wrap...)
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(data)))
	chunk.WriteString("tEXt")
	chunk.Write(data)
	_ = binary.Write(&chunk, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("tEXt"), data...)))
	out := append([]byte{}, pic[:len(pic)-12]...)
	out = append(out, chunk.Bytes()...)
	return append(out, pic[len(pic)-12:]...)
}

// pdf is a one-page PDF with a line of text (byte offsets computed, so
// readers that check the cross-reference table accept it).
func (g *gen) pdf() []byte {
	text := strings.ReplaceAll(g.sentence(), ")", "")
	stream := fmt.Sprintf("BT /F1 14 Tf 40 760 Td (%s) Tj ET", text)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// zipFile is a small zip of two text files, with fixed times (zip stores
// them, and the bytes must not depend on the clock).
func (g *gen) zipFile() []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"notes.txt", "values.csv"} {
		w, _ := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2025, 1, 6, 8, 0, 0, 0, time.UTC)})
		_, _ = w.Write([]byte(g.sentences(3) + "\n"))
	}
	_ = z.Close()
	return b.Bytes()
}
