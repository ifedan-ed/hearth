package site

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// A published page's Markdown as HTML, on the server: the same syntax the
// web app draws (web/src/ui/markdown: GFM tables, task lists, strike,
// autolinks, and [[Title]] wiki links). goldmark's safe mode is kept:
// raw HTML in the text is left out and links to javascript: and the like
// lose their address, so a page's writer can never put script or markup
// on a public page. A wiki link opens the published page of that title
// when the link shows it, and is plain text otherwise: a public page
// never names, or links to, a page it does not show.

// wikiNode is a [[Title]] link.
type wikiNode struct {
	ast.BaseInline
	Title string
}

var kindWiki = ast.NewNodeKind("SpaceWikiLink")

func (n *wikiNode) Kind() ast.NodeKind         { return kindWiki }
func (n *wikiNode) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

// wikiLink is the web app's rule (lex.ts): two brackets, 1 to 200
// characters without a bracket or line break, two brackets.
var wikiLink = regexp.MustCompile(`^\[\[([^\]\n]{1,200})\]\]`)

type wikiParser struct{}

func (wikiParser) Trigger() []byte { return []byte{'['} }

func (wikiParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	m := wikiLink.FindSubmatch(line)
	if m == nil {
		return nil
	}
	block.Advance(len(m[0]))
	return &wikiNode{Title: strings.TrimSpace(string(m[1]))}
}

// wikiRenderer draws a wiki link through the page's resolver.
type wikiRenderer struct{ resolve func(title string) string }

func (r wikiRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(kindWiki, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		t := n.(*wikiNode).Title
		if href := r.resolve(t); href != "" {
			_, _ = w.WriteString(`<a href="` + string(util.EscapeHTML([]byte(href))) + `">`)
			_, _ = w.Write(util.EscapeHTML([]byte(t)))
			_, _ = w.WriteString(`</a>`)
		} else {
			_, _ = w.Write(util.EscapeHTML([]byte(t)))
		}
		return ast.WalkSkipChildren, nil
	})
}

// toHTML draws Markdown, wiki links through resolve ("" for a title the
// link does not show). Links leave with no Referer by the page's policy.
func toHTML(md string, resolve func(title string) string) (string, error) {
	g := goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.TaskList, extension.Linkify),
		goldmark.WithParserOptions(parser.WithInlineParsers(util.Prioritized(wikiParser{}, 50))),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(wikiRenderer{resolve}, 50))),
	)
	var b bytes.Buffer
	if err := g.Convert([]byte(md), &b); err != nil {
		return "", err
	}
	return b.String(), nil
}
