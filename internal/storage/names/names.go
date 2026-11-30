// Package names stores file names on systems that forbid characters
// Hearth allows. SMB shares and OneDrive refuse : * ? " < > | in a name;
// those are kept as U+F000 plus the character (the Private Use mapping
// macOS and Samba's catia and fruit modules use), and turned back when
// read, so "notes?.txt" round-trips, and a Mac on the same SMB share shows
// it the same way.
package names

import "strings"

// Forbidden are the characters mapped.
const Forbidden = `:*?"<>|`

// Encode maps a name for storing.
func Encode(n string) string {
	if !strings.ContainsAny(n, Forbidden) {
		return n
	}
	var b strings.Builder
	for _, r := range n {
		if strings.ContainsRune(Forbidden, r) {
			r += 0xF000
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Decode turns a stored name back.
func Decode(n string) string {
	if !strings.ContainsFunc(n, isMapped) {
		return n
	}
	var b strings.Builder
	for _, r := range n {
		if isMapped(r) {
			r -= 0xF000
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isMapped(r rune) bool {
	return r > 0xF000 && r < 0xF080 && strings.ContainsRune(Forbidden, r-0xF000)
}
