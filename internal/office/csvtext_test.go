package office

import (
	"io"
	"strings"
	"testing"
)

// TestCSVText: a list reaches the engine as UTF-8, however Excel saved it,
// and its length is the one sent.
func TestCSVText(t *testing.T) {
	for name, c := range map[string][2]string{
		"utf-8":        {"Name\nJürgen 😀\n", "Name\nJürgen 😀\n"},
		"utf-8 marked": {"\xef\xbb\xbfName\nJürgen\n", "\xef\xbb\xbfName\nJürgen\n"},
		"windows-1252": {"Name;Fee\r\nJ\xfcrgen;5 \x80\r\n", "Name;Fee\r\nJürgen;5 €\r\n"},
		"utf-16":       {"\xff\xfeJ\x00\xfc\x00\t\x00=\xd8\x00\xde", "Jü\t😀"},
		"utf-16 big":   {"\xfe\xff\x00J\x00\xfc", "Jü"},
		"empty":        {"", ""},
	} {
		r, n, err := csvText(io.NopCloser(strings.NewReader(c[0])))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b, _ := io.ReadAll(r); string(b) != c[1] || n != int64(len(c[1])) {
			t.Errorf("%s: %q (%d), want %q", name, b, n, c[1])
		}
	}
}
