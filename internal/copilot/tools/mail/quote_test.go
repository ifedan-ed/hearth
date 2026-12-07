package mail

import (
	"strings"
	"testing"
	"time"

	"hearth/internal/jmap"
	"hearth/internal/mailapp"
)

// A reply or forward Copilot drafts quotes a message whose HTML document
// came labelled text/plain as its words, never its markup or styles.
func TestQuoteHTMLInPlainPart(t *testing.T) {
	doc := `<!DOCTYPE html><html><head><style>* { box-sizing: border-box; } body { margin: 0; }</style></head>` +
		`<body><div data-block="image"><img src="https://d1.cloudfront.example/logo.png"></div><p>Please ignore our email from Friday.</p></body></html>`
	e := jmap.Email{TextBody: []jmap.BodyPart{{PartID: "1", Type: "text/plain"}}, BodyValues: map[string]jmap.BodyValue{"1": {Value: doc}}}
	text, html := e.Text()
	o := mailapp.Original{Text: text, HTML: html, ReceivedAt: "2026-12-07T08:08:00Z", From: []jmap.Address{{Email: "news@sender.example"}}}
	for name, got := range map[string]string{"reply": quoted(o, time.UTC), "forward": forwarded(o, time.UTC)} {
		if !strings.Contains(got, "Please ignore our email from Friday.") {
			t.Errorf("%s lost the words: %q", name, got)
		}
		for _, bad := range []string{"<!DOCTYPE", "<html", "box-sizing", "<img"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s quotes markup %q: %q", name, bad, got)
			}
		}
	}
}
