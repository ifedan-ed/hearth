package imapjmap

import (
	"fmt"
	"strings"
	"testing"
)

// nestedMail is a message of multiparts inside each other.
func nestedMail(levels int) []byte {
	var b strings.Builder
	b.WriteString("Subject: x\r\n")
	for i := range levels {
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=b%dx\r\n\r\n--b%dx\r\n", i, i)
	}
	b.WriteString("Content-Type: text/plain\r\n\r\nhello\r\n")
	return []byte(b.String())
}

// Multiparts are read to a depth no real message has, not to any: each
// level costs memory, and a small message had thousands.
func TestNestedParts(t *testing.T) {
	depth := func(levels int) int {
		m, err := parseMessage(nestedMail(levels))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for p := m.root; len(p.sub) > 0; p = p.sub[0] {
			n++
		}
		return n
	}
	if n := depth(20); n != 20 {
		t.Errorf("20 levels read as %d", n)
	}
	if n := depth(1000); n > 100 {
		t.Errorf("1000 levels read as %d", n)
	}
}
