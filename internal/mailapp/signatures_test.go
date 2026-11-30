package mailapp

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestComposeFontsMatchWeb: the fonts and sizes the server accepts are
// the ones the composer offers (web/src/screens/mail/core/formats.ts
// FONTS and SIZES), in the same order, so a choice made in the browser
// is never refused and the server never stores one the browser cannot
// show.
func TestComposeFontsMatchWeb(t *testing.T) {
	src, err := os.ReadFile("../../web/src/screens/mail/core/formats.ts")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	fonts := text[strings.Index(text, "export const FONTS"):strings.Index(text, "/** Text sizes in points")]
	var keys []string
	for _, m := range regexp.MustCompile(`key: '([a-z]+)'`).FindAllStringSubmatch(fonts, -1) {
		keys = append(keys, m[1])
	}
	if !slices.Equal(keys, ComposeFonts) {
		t.Errorf("fonts: web %v, server %v", keys, ComposeFonts)
	}
	m := regexp.MustCompile(`export const SIZES = \[([\d, ]+)\]`).FindStringSubmatch(text)
	if m == nil {
		t.Fatal("SIZES not found in formats.ts")
	}
	var sizes []int16
	for _, f := range strings.Split(m[1], ",") {
		n, _ := strconv.Atoi(strings.TrimSpace(f))
		sizes = append(sizes, int16(n))
	}
	if !slices.Equal(sizes, ComposeSizes) {
		t.Errorf("sizes: web %v, server %v", sizes, ComposeSizes)
	}
}
