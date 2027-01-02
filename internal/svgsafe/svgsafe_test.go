package svgsafe

import (
	"encoding/xml"
	"errors"
	"strings"
	"testing"
	"time"
)

// hostile is the set of attacks every cleaned SVG must come out of
// inert: what must not be in the output, and what must still be there.
var hostile = []struct {
	name    string
	in      string
	absent  []string
	present []string
}{
	{"script element", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><rect width="5" height="5"/></svg>`, []string{"script", "alert"}, []string{"<rect"}},
	{"prefixed script", `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:script>alert(1)</svg:script></svg:svg>`, []string{"script", "alert"}, nil},
	{"onload", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect onclick="x()" width="1" height="1"/></svg>`, []string{"onload", "onclick", "alert"}, []string{"<rect"}},
	{"foreignObject", `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><iframe xmlns="http://www.w3.org/1999/xhtml" src="https://evil.example/"></iframe></foreignObject></svg>`, []string{"foreignObject", "iframe", "evil"}, nil},
	{"remote image", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="https://evil.example/x.png" width="1" height="1"/></svg>`, []string{"evil", "href"}, []string{"<image"}},
	{"use of another file", `<svg xmlns="http://www.w3.org/2000/svg"><use href="other.svg#a"/></svg>`, []string{"other.svg"}, nil},
	{"javascript link", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><a xlink:href="javascript:alert(1)"><text>hi</text></a></svg>`, []string{"javascript", "<a"}, []string{"<text>hi</text>"}},
	{"tab inside scheme", `<svg xmlns="http://www.w3.org/2000/svg"><rect fill="java&#9;script:x" width="1" height="1"/></svg>`, []string{"script"}, []string{"<rect"}},
	{"animate to script", `<svg xmlns="http://www.w3.org/2000/svg"><a><animate attributeName="href" to="javascript:alert(1)"/><text>x</text></a><set attributeName="onload" to="alert(1)"/></svg>`, []string{"animate", "javascript", "<set"}, nil},
	{"style url", `<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(https://evil.example/p)" width="1" height="1"/></svg>`, []string{"evil", "style="}, nil},
	{"style import", `<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.example/s.css); rect{fill:red}</style></svg>`, []string{"evil", "@import"}, []string{"<style></style>"}},
	{"style escape", `<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background:\75rl(https://evil.example/)}</style></svg>`, []string{"evil"}, nil},
	{"style comment hiding import", `<svg xmlns="http://www.w3.org/2000/svg"><style>@im/**/port "https://evil.example/";</style></svg>`, []string{"evil"}, nil},
	{"import split by a comment", `<svg xmlns="http://www.w3.org/2000/svg"><style>@imp<!-- -->ort "https://evil.example/a.css";</style></svg>`, []string{"evil"}, []string{"<style></style>"}},
	{"import split by CDATA", `<svg xmlns="http://www.w3.org/2000/svg"><style>@imp<![CDATA[ort "https://evil.example/a.css";]]></style></svg>`, []string{"evil"}, []string{"<style></style>"}},
	{"import in a link in a style", `<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:red}<a>@import "https://evil.example/a.css";</a></style></svg>`, []string{"evil"}, []string{"<style>rect{fill:red}</style>"}},
	{"escaped url in an attribute", `<svg xmlns="http://www.w3.org/2000/svg"><rect mask="u\72l(https://evil.example/a.svg#m)" width="1" height="1"/></svg>`, []string{"evil"}, []string{"<rect"}},
	{"image-set in an attribute", `<svg xmlns="http://www.w3.org/2000/svg"><rect mask="image-set('https://evil.example/a.png' 1x)" width="1" height="1"/></svg>`, []string{"evil"}, []string{"<rect"}},
	{"image-set", `<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:image-set('https://evil.example/a.png' 1x)" width="1" height="1"/></svg>`, []string{"evil"}, nil},
	{"remote paint", `<svg xmlns="http://www.w3.org/2000/svg"><rect fill="url(https://evil.example/g.svg#g)" width="1" height="1"/></svg>`, []string{"evil"}, []string{"<rect"}},
	{"nested svg data", `<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=" width="1" height="1"/></svg>`, []string{"data:"}, nil},
	{"other-prefix xlink", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:x="http://www.w3.org/1999/xlink"><use x:href="https://evil.example/#a"/></svg>`, []string{"evil"}, nil},
	{"stylesheet instruction", `<?xml-stylesheet href="https://evil.example/s.css"?><svg xmlns="http://www.w3.org/2000/svg"/>`, []string{"evil", "stylesheet"}, nil},
	{"editor namespaces", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape"><g inkscape:label="L"><circle r="2"/></g><inkscape:x>y</inkscape:x></svg>`, []string{"inkscape"}, []string{"<circle"}},
	{"xml base", `<svg xmlns="http://www.w3.org/2000/svg" xml:base="https://evil.example/"><use href="#a"/></svg>`, []string{"evil"}, []string{`href="#a"`}},
}

func TestHostileSVGsComeOutInert(t *testing.T) {
	for _, h := range hostile {
		t.Run(h.name, func(t *testing.T) {
			out, rep, err := Clean([]byte(h.in))
			if err != nil {
				t.Fatalf("clean: %v", err)
			}
			s := string(out)
			for _, a := range h.absent {
				if strings.Contains(s, a) {
					t.Errorf("%q still contains %q", s, a)
				}
			}
			for _, p := range h.present {
				if !strings.Contains(s, p) {
					t.Errorf("%q lost %q", s, p)
				}
			}
			if !rep.Changed() && len(h.absent) > 0 {
				t.Errorf("nothing reported removed")
			}
			// The result is well-formed XML with the SVG namespace.
			if err := xml.Unmarshal(out, new(struct{})); err != nil {
				t.Errorf("not well-formed: %v\n%s", err, s)
			}
			if !strings.Contains(s, `xmlns="http://www.w3.org/2000/svg"`) {
				t.Errorf("no SVG namespace: %s", s)
			}
		})
	}
}

// TestLargeStyles: a style as large as there can be, all comments or all
// references, is cleaned in one pass. Going back to the start for each one
// took over an hour, so the time limit here is the check.
func TestLargeStyles(t *testing.T) {
	head, foot := `<svg xmlns="http://www.w3.org/2000/svg"><style>`, `</style></svg>`
	room := MaxBytes - len(head) - len(foot)
	for name, css := range map[string]string{
		"comments":   strings.Repeat("/**/", room/4-4) + "rect{fill:red}",
		"references": strings.Repeat("url('#", room/12) + strings.Repeat("'", room/2),
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() {
				_, rep, err := Clean([]byte(head + css + foot))
				if err == nil && rep.Changed() {
					err = errors.New("the style was taken out")
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("still cleaning after 30 seconds")
			}
		})
	}
}

func TestEntitiesAreRefused(t *testing.T) {
	laughs := `<?xml version="1.0"?><!DOCTYPE svg [<!ENTITY a "lol"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;&b;&b;&b;&b;&b;&b;">]><svg xmlns="http://www.w3.org/2000/svg"><text>&c;</text></svg>`
	if _, _, err := Clean([]byte(laughs)); !errors.Is(err, ErrNotSVG) {
		t.Fatalf("billion laughs: %v", err)
	}
	external := `<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg xmlns="http://www.w3.org/2000/svg"><text>&x;</text></svg>`
	if _, _, err := Clean([]byte(external)); !errors.Is(err, ErrNotSVG) {
		t.Fatalf("external entity: %v", err)
	}
	// A DOCTYPE alone (as editors write) is dropped, not refused.
	plain := `<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`
	out, _, err := Clean([]byte(plain))
	if err != nil || strings.Contains(string(out), "DOCTYPE") {
		t.Fatalf("doctype: %v %s", err, out)
	}
}

func TestLimits(t *testing.T) {
	deep := `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat("<g>", MaxDepth+1) + strings.Repeat("</g>", MaxDepth+1) + `</svg>`
	if _, _, err := Clean([]byte(deep)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("deep: %v", err)
	}
	if _, _, err := Clean(make([]byte, MaxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("big: %v", err)
	}
	for _, bad := range []string{"", "not xml", `<html><svg/></html>`, `<svg xmlns="http://www.w3.org/2000/svg">`, `<svg/><svg/>`} {
		if _, _, err := Clean([]byte(bad)); !errors.Is(err, ErrNotSVG) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestOrdinaryDrawingIsKept(t *testing.T) {
	in := `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 100 100" width="100" height="100">
  <defs><linearGradient id="g"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#00f"/></linearGradient>
  <filter id="f"><feGaussianBlur stdDeviation="2"/></filter></defs>
  <style>.c { fill: url(#g); }</style>
  <rect class="c" x="10" y="10" width="80" height="80" filter="url(#f)"/>
  <use xlink:href="#g"/>
  <image href="data:image/png;base64,iVBORw0KGgo=" width="1" height="1"/>
  <text x="50" y="50" text-anchor="middle" xml:space="preserve">A &amp; B</text>
</svg>`
	out, rep, err := Clean([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Changed() {
		t.Errorf("removed from a clean drawing: %+v", rep)
	}
	for _, want := range []string{`fill: url(#g)`, `filter="url(#f)"`, `href="#g"`, `data:image/png;base64`, `A &amp; B`, `xml:space="preserve"`, `viewBox="0 0 100 100"`, `<feGaussianBlur stdDeviation="2">`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("lost %q in %s", want, out)
		}
	}
	// Cleaning is stable: the clean form cleans to itself.
	again, rep2, err := Clean(out)
	if err != nil || string(again) != string(out) || rep2.Changed() {
		t.Errorf("not stable: %v %+v\n%s\n%s", err, rep2, out, again)
	}
}

func TestIs(t *testing.T) {
	if !Is([]byte("\xef\xbb\xbf  <?xml version=\"1.0\"?><svg/>")) || Is([]byte("\x89PNG")) {
		t.Fatal("Is")
	}
}
