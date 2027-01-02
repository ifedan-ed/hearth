// Package order makes the keys that place a page among its siblings (the
// front matter's order:, docs/notes-syntax/README.md, "Order"), and a
// notebook's sections among themselves (_notebook.json).
//
// A key is a string of the 62 characters 0-9, A-Z, a-z, compared byte by
// byte, so any tool sorts pages the way Hearth does. Between any two keys
// there is always another (Between), so moving a page rewrites that one
// page's file and nothing else: the reason it is a string and not a
// number, which runs out of places after some fifty halvings.
package order

import "strings"

// alphabet is the keys' characters, in byte order.
const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func digit(c byte) int { return strings.IndexByte(alphabet, c) }

// maxKey is how long a key may be: a diary's newest day goes before all the
// others, which takes another character every five days or so.
const maxKey = 4096

// Valid reports whether s is a key Hearth wrote or could have: alphabet
// characters, not empty, not ending in '0' (no key sorts between "a" and
// "a0", so Between never makes one).
func Valid(s string) bool {
	if s == "" || s[len(s)-1] == '0' || len(s) > maxKey {
		return false
	}
	for i := 0; i < len(s); i++ {
		if digit(s[i]) < 0 {
			return false
		}
	}
	return true
}

// Between is a key after a and before b; "" for a means the start, ""
// for b the end. a must sort before b (when both are given).
func Between(a, b string) string {
	var out []byte
	bounded := b != ""
	for i := 0; ; i++ {
		da := 0
		if i < len(a) {
			da = digit(a[i])
		}
		db := len(alphabet)
		if bounded && i < len(b) {
			db = digit(b[i])
		}
		switch {
		case db-da > 1:
			return string(append(out, alphabet[(da+db)/2]))
		case da == db:
			out = append(out, alphabet[da])
		default: // db == da+1: below b from here on, so b no longer binds
			out = append(out, alphabet[da])
			bounded = false
		}
	}
}

// Rank is the key of the n-th place (from 1) of a list given its order
// at once (a migration, an import, a section's pages getting keys):
// evenly apart, 64 places between neighbours, so a page can go between
// any two without a longer key. Ranks up to 3,700 fit in three
// characters and up to 230,000 in four.
func Rank(n int) string {
	v := n * 64
	var k []byte
	for v > 0 {
		k = append([]byte{alphabet[v%62]}, k...)
		v /= 62
	}
	for len(k) < 4 {
		k = append([]byte{'0'}, k...)
	}
	return strings.TrimRight(string(k), "0")
}

// Spread is n keys in order, evenly apart (Rank 1 to n).
func Spread(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = Rank(i + 1)
	}
	return out
}
