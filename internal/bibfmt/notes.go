package bibfmt

import (
	"bytes"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/yuin/goldmark"
)

// Zotero's notes are HTML; Hearth keeps notes as Markdown, so a Zotero
// note becomes simple Markdown on the way in (paragraphs, bold, italic,
// lists, links; no raw HTML survives, which also keeps a hostile note's
// scripts out) and Markdown becomes HTML on the way back out. The same
// converters serve Hearth's notes app (html-to-markdown) and its
// Markdown rendering (goldmark, which drops raw HTML by default).

var noteConverter = converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin()))

// noteMarkdown is an HTML note as Markdown; text that is not HTML is
// returned as it is.
func noteMarkdown(html string) string {
	html = strings.TrimSpace(html)
	if !strings.Contains(html, "<") {
		return htmlUnescape(html)
	}
	md, err := noteConverter.ConvertString(html)
	if err != nil {
		return stripTags(html)
	}
	return strings.TrimSpace(md)
}

// noteHTML is a Markdown note as HTML, for Zotero RDF.
func noteHTML(md string) string {
	var b bytes.Buffer
	if err := goldmark.Convert([]byte(md), &b); err != nil {
		return "<p>" + htmlEscape(md) + "</p>"
	}
	return strings.TrimSpace(b.String())
}

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func htmlEscape(s string) string { return htmlEscaper.Replace(s) }

var htmlUnescaper = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ")

func htmlUnescape(s string) string { return htmlUnescaper.Replace(s) }

// stripTags is a note's text when the converter fails: tags removed.
func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return htmlUnescape(strings.TrimSpace(b.String()))
}
