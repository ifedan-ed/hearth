package mail

// Colours for Hearth's HTML mails (the weekly summary, signing): the
// instance's primary colour in the header only where it reads, with the
// text on it and the links chosen by WCAG contrast, so a pale or a dark
// theme colour never makes a mail unreadable.

import (
	"math"
	"strconv"
)

// DefaultColor is Hearth's blue, used for a colour that is not #rrggbb.
const DefaultColor = "#0070ad"

// rgb reads #rrggbb; anything else reads as DefaultColor.
func rgb(hex string) (r, g, b float64) {
	if len(hex) == 7 && hex[0] == '#' {
		if v, err := strconv.ParseUint(hex[1:], 16, 32); err == nil {
			return float64(v >> 16 & 0xff), float64(v >> 8 & 0xff), float64(v & 0xff)
		}
	}
	return 0, 0x70, 0xad
}

// luminance is WCAG's relative luminance.
func luminance(hex string) float64 {
	lin := func(c float64) float64 {
		c /= 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	r, g, b := rgb(hex)
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// Contrast is WCAG's contrast ratio of two colours.
func Contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// OnColor is white or near-black, whichever reads better on c.
func OnColor(c string) string {
	if Contrast(c, "#ffffff") >= Contrast(c, "#1f1b16") {
		return "#ffffff"
	}
	return "#1f1b16"
}

// LinkColor is c when it reads on white (4.5:1, WCAG AA for text), else
// a dark blue.
func LinkColor(c string) string {
	if Contrast(c, "#ffffff") >= 4.5 {
		return c
	}
	return "#0b5c8a"
}

// Solid is c as a valid #rrggbb (DefaultColor for anything else), safe to
// put in a style attribute.
func Solid(c string) string {
	if len(c) == 7 && c[0] == '#' {
		if _, err := strconv.ParseUint(c[1:], 16, 32); err == nil {
			return c
		}
	}
	return DefaultColor
}

// Readable is c as a background for text (a mail's header and button),
// with that text's colour: c itself when white or near-black reads on it
// at 4.5:1 (WCAG AA), else c darkened step by step until white does, so
// a mid-tone theme colour still gives a readable button.
func Readable(c string) (bg, fg string) {
	c = Solid(c)
	for i := 0; i < 20; i++ {
		if fg := OnColor(c); Contrast(c, fg) >= 4.5 {
			return c, fg
		}
		r, g, b := rgb(c)
		c = "#" + hex2(r*0.9) + hex2(g*0.9) + hex2(b*0.9)
	}
	return c, "#ffffff"
}

// hex2 is a channel as two hex digits.
func hex2(v float64) string {
	s := strconv.FormatInt(int64(math.Round(v)), 16)
	if len(s) < 2 {
		s = "0" + s
	}
	return s
}
