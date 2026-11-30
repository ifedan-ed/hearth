package ncapi

import (
	"bytes"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// avatar draws a person's initials on a colour of their own (the apps show
// it beside the account). Only for people of this server; 404 otherwise.
func (h *Handler) avatar(w http.ResponseWriter, r *http.Request) {
	if _, err := h.authenticate(w, r); err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	size, err := strconv.Atoi(r.PathValue("size"))
	if err != nil || size < 16 {
		size = 64
	}
	size = min(size, 512)
	name := r.PathValue("user")
	row, err := h.users.SearchPeople(r.Context(), name, 1)
	if err != nil || len(row) == 0 || !strings.EqualFold(row[0].Username, name) {
		http.NotFound(w, r)
		return
	}
	label := row[0].DisplayName
	if label == "" {
		label = row[0].Username
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(initialsPNG(label, size))
}

// initialsPNG is a square of size pixels: the initials of name in white on a
// colour picked from the name.
func initialsPNG(name string, size int) []byte {
	f := fnv.New32a()
	f.Write([]byte(name))
	hue := float64(f.Sum32() % 360)
	bg := hsl(hue, 0.45, 0.42)
	// Draw small with the built-in bitmap font, then scale up.
	const small = 32
	img := image.NewRGBA(image.Rect(0, 0, small, small))
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)
	text := initials(name)
	face := basicfont.Face7x13
	d := &font.Drawer{Dst: img, Src: image.White, Face: face}
	width := d.MeasureString(text).Ceil()
	d.Dot = fixed.P((small-width)/2, (small+9)/2)
	d.DrawString(text)
	out := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(out, out.Bounds(), img, img.Bounds(), draw.Src, nil)
	var b bytes.Buffer
	_ = png.Encode(&b, out)
	return b.Bytes()
}

func initials(name string) string {
	parts := strings.Fields(name)
	out := []rune{}
	for i, p := range parts {
		if i == 0 || i == len(parts)-1 {
			r := []rune(p)[0]
			if r < 128 {
				out = append(out, unicode.ToUpper(r))
			}
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return string(out)
}

// hsl turns hue (degrees), saturation and lightness into a colour.
func hsl(h, s, l float64) color.RGBA {
	c := (1 - abs(2*l-1)) * s
	x := c * (1 - abs(mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g = c, x
	case h < 120:
		r, g = x, c
	case h < 180:
		g, b = c, x
	case h < 240:
		g, b = x, c
	case h < 300:
		r, b = x, c
	default:
		r, b = c, x
	}
	return color.RGBA{uint8((r + m) * 255), uint8((g + m) * 255), uint8((b + m) * 255), 255}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func mod(a, b float64) float64 { return a - b*float64(int(a/b)) }
