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
		h, err := toHTML(md, resolve, keep)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(h, not) {
			t.Errorf("%q drew %q", md, h)
		}
	}
	h, _ := toHTML("See [[setup]] and **bold**\n\n| a | b |\n| - | - |\n| 1 | 2 |\n\n- [x] done", resolve, keep)
	for _, want := range []string{`<a href="/p/s/tok/setup">setup</a>`, "<strong>bold</strong>", "<table>", `type="checkbox"`} {
		if !strings.Contains(h, want) {
			t.Errorf("missing %q in %s", want, h)
		}
	}
}

// keep leaves every address as it is (links_test.go tests the rewriting).
func keep(u string) (string, bool) { return u, true }

// A block of nothing but quotes inside each other is drawn at once, with its
// words.
func TestMarkdownNestedWithoutEnd(t *testing.T) {
	h, err := toHTML(strings.Repeat(">", 99_000)+" last", func(string) string { return "" }, keep)
	if err != nil || !strings.Contains(h, "last") || strings.Count(h, "<blockquote>") > 100 {
		t.Errorf("%d quotes, %v", strings.Count(h, "<blockquote>"), err)
	}
}
