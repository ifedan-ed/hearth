package theming

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// rgb is a colour with channels from 0 to 1.
type rgb struct{ r, g, b float64 }

// parseHex reads "#rrggbb" (the only form settings accept, so stored
// colours compare as text).
func parseHex(s string) (rgb, bool) {
	if len(s) != 7 || s[0] != '#' {
		return rgb{}, false
	}
	n, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return rgb{}, false
	}
	return rgb{float64(n>>16&0xff) / 255, float64(n>>8&0xff) / 255, float64(n&0xff) / 255}, true
}

// ValidColor reports whether s is a colour settings accept: #rrggbb.
func ValidColor(s string) bool {
	_, ok := parseHex(strings.ToLower(s))
	return ok && s == strings.ToLower(s)
}

func (c rgb) hex() string {
	f := func(v float64) int { return int(math.Round(math.Max(0, math.Min(1, v)) * 255)) }
	return fmt.Sprintf("#%02x%02x%02x", f(c.r), f(c.g), f(c.b))
}

// mix is c moved toward d by t (0 is c, 1 is d).
func (c rgb) mix(d rgb, t float64) rgb {
	return rgb{c.r + (d.r-c.r)*t, c.g + (d.g-c.g)*t, c.b + (d.b-c.b)*t}
}

// luminance is WCAG 2's relative luminance.
func (c rgb) luminance() float64 {
	lin := func(v float64) float64 {
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

// contrast is WCAG 2's contrast ratio between two colours (1 to 21).
func contrast(a, b rgb) float64 {
	la, lb := a.luminance(), b.luminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

var (
	white = rgb{1, 1, 1}
	black = rgb{0, 0, 0}
)

// toward moves c toward d in small steps until ok(c) holds (or d is
// reached): the least change that makes a colour readable. Each step is
// judged as it will be written (#rrggbb), so rounding to eight bits a
// channel cannot take a colour that just passed back under the line.
func toward(c, d rgb, ok func(rgb) bool) rgb {
	for t := 0.0; t <= 1; t += 0.02 {
		if m, _ := parseHex(c.mix(d, t).hex()); ok(m) {
			return m
		}
	}
	return d
}
