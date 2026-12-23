package sched

import (
	"bytes"
	"strings"
	"testing"
)

// TestPageTitle: an answer page's tab says what it is about, then the
// site's name; the brand word on the page stays the short one.
func TestPageTitle(t *testing.T) {
	var b bytes.Buffer
	if err := pageTmpl.Execute(&b, pageData{Site: "Cloud", Title: "Team <lunch>"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<title>Team &lt;lunch&gt; · Hearth Suite</title>", `<p class="brand">Cloud</p>`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %s in:\n%s", want, b.String())
		}
	}
}
