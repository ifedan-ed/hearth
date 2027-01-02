package ocs

import (
	"encoding/xml"
	"strings"
	"testing"
)

// Names reach an XML client as they are written.
func TestXMLKeepsNames(t *testing.T) {
	var b strings.Builder
	writeXMLValue(&b, "data", map[string]any{"name": `R&D <Ann "Bo">`, "n": 3, "on": true})
	var out struct {
		Name string `xml:"name"`
		N    int    `xml:"n"`
		On   bool   `xml:"on"`
	}
	if err := xml.Unmarshal([]byte(b.String()), &out); err != nil || out.Name != `R&D <Ann "Bo">` || out.N != 3 || !out.On {
		t.Fatalf("%+v %v from %s", out, err, b.String())
	}
}
