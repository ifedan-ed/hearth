package site

import (
	"strings"
	"testing"
)

// TestMarkdownIsSafe: a page's writer cannot put markup or script on a
// public page, and a wiki link names only pages the link shows.
func TestMarkdownIsSafe(t *testing.T) {
	resolve := func(title string) string {
		if strings.EqualFold(title, "Setup") {
			return "/p/s/tok/setup"
		}
		return ""
	}
	for md, not := range map[string]string{
		`<script>alert(1)</script>`:          "<script",
		`<img src=x onerror=alert(1)>`:       "onerror",
		`[x](javascript:alert(1))`:           "javascript:",
		`[x](vbscript:msgbox)`:               "vbscript:",
		`<iframe src="https://example.org">`: "<iframe",
		`[[Secret]]`:                         "href",
		`[[<b>Bold</b>]]`:                    "<b>",
	} {
		h, err := toHTML(md, resolve)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(h, not) {
			t.Errorf("%q drew %q", md, h)
		}
	}
	h, _ := toHTML("See [[setup]] and **bold**\n\n| a | b |\n| - | - |\n| 1 | 2 |\n\n- [x] done", resolve)
	for _, want := range []string{`<a href="/p/s/tok/setup">setup</a>`, "<strong>bold</strong>", "<table>", `type="checkbox"`} {
		if !strings.Contains(h, want) {
			t.Errorf("missing %q in %s", want, h)
		}
	}
}

func TestSafeLink(t *testing.T) {
	for u, ok := range map[string]bool{"https://a.example": true, "mailto:a@b.example": true, "/spaces/x": true,
		"//evil.example": false, "javascript:alert(1)": false, "data:text/html,x": false, "JaVaScRiPt:x": false} {
		if safeLink(u) != ok {
			t.Errorf("%s: %v", u, !ok)
		}
	}
}
