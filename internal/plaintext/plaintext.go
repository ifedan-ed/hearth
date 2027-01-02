// Package plaintext is text as people type it: made fit to keep (Typed),
// and without Markdown's marks. It takes Markdown's marks from a text, for the places
// that show or search it as plain words: Talk's search index, and the
// histories that quote a comment (Files' activity, a card's activity).
package plaintext

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Typed is text from a form as the database and a calendar can hold it:
// lines end in LF alone (browsers send CR LF), no other control characters,
// and nothing that is not UTF-8. Whatever a stranger can send goes through
// it before it is kept; without it one such byte is a database error.
func Typed(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.ToValidUTF8(s, ""))
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

// Of is a message or a comment without Markdown's marks, on one line
// (docs/talk-markdown.md, "The plain version"), so that a word is found
// and shown as it is read, not as it was typed between marks. The same
// rule as the web's plainText (web/src/screens/talk/text.tsx); both are
// held to testdata/plaintext.json.
//
// Code keeps its characters; a link or picture leaves its words; the
// signs that start a block (a quote, a heading, a bullet, a number, a
// task's box), rules and a table's bars go.
func Of(t string) string {
	var kept []string
	keep := func(s string) string {
		kept = append(kept, s)
		return held(len(kept) - 1)
	}
	var lines []string
	fence := ""
	for _, l := range strings.Split(t, "\n") {
		f := reFence.FindStringSubmatch(l)
		switch {
		case fence != "" && f != nil && strings.HasPrefix(f[1], fence) && strings.TrimSpace(l[len(f[0]):]) == "":
			fence = ""
		case fence != "":
			lines = append(lines, keep(l))
		case f != nil:
			fence = f[1]
		default:
			lines = append(lines, plainLine(l, keep))
		}
	}
	// Each kept piece goes back where its stand-in is, by its number: one
	// in a link's address went with it. An unknown one stays as typed.
	back := reHeld.ReplaceAllStringFunc(strings.Join(lines, " "), func(h string) string {
		n, err := strconv.Atoi(reHeld.FindStringSubmatch(h)[1])
		if err != nil || n >= len(kept) {
			return h
		}
		return kept[n]
	})
	return strings.Join(strings.Fields(back), " ")
}

// Line is Of for a history that quotes a comment: a text of marks alone
// (a rule) is given as typed rather than as nothing.
func Line(t string) string {
	if p := Of(t); p != "" {
		return p
	}
	return t
}

// held stands for an escaped character or a piece of code while the
// marks around it are taken away: its number between two private-use
// characters.
func held(n int) string { return "\ue000" + strconv.Itoa(n) + "\ue001" }

var (
	reHeld  = regexp.MustCompile(`\x{e000}(\d+)\x{e001}`)
	reFence = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	// A rule, or a table's line under its head.
	reRule = regexp.MustCompile(`^[ \t]*(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,}|\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*)$`)
	// What starts a block: quotes, a heading, a bullet, a number, a task's box.
	reBlock  = regexp.MustCompile(`^[ \t]*(?:(?:>|#{1,6}[ \t]|[-+*][ \t]|\d{1,9}[.)][ \t])[ \t]*)*(?:\[[ xX]\][ \t])?`)
	reLinked = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	reAngled = regexp.MustCompile(`(?i)<((?:https?://|mailto:)[^\s<>]+)>`)
	reDouble = regexp.MustCompile(`\*\*|__|~~`)
)

// plainLine takes the marks from one line outside fenced code.
func plainLine(l string, keep func(string) string) string {
	l = setAside(l, keep)
	l = reRule.ReplaceAllString(l, "")
	l = reBlock.ReplaceAllString(l, "")
	l = reLinked.ReplaceAllString(l, "$1")
	l = reAngled.ReplaceAllString(l, "$1")
	l = reDouble.ReplaceAllString(l, "")
	l = unmark(l)
	return strings.ReplaceAll(l, "|", " ")
}

// setAside keeps escaped characters ("\*") and code spans out of the
// reading: each becomes a stand-in. A code span is a whole run of
// backticks, at least one character, and the next whole run of the same
// length; a run with no such partner stays as typed.
func setAside(l string, keep func(string) string) string {
	if !strings.ContainsAny(l, "\\`") {
		return l
	}
	var b strings.Builder
	for i := 0; i < len(l); {
		c := l[i]
		if c == '\\' && i+1 < len(l) && isPunct(l[i+1]) {
			b.WriteString(keep(l[i+1 : i+2]))
			i += 2
			continue
		}
		// A backtick straight after an escaped one opens nothing.
		if c == '`' && (i == 0 || l[i-1] != '`') {
			n := 1
			for i+n < len(l) && l[i+n] == '`' {
				n++
			}
			if end := closing(l, i+n, n); end > 0 {
				b.WriteString(keep(l[i+n : end]))
				i = end + n
				continue
			}
			b.WriteString(l[i : i+n])
			i += n
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// closing finds the run of exactly n backticks that ends a code span
// whose code starts at from (one character of it at least), or 0.
func closing(l string, from, n int) int {
	for j := from + 1; j < len(l); j++ {
		if l[j] != '`' {
			continue
		}
		m := 1
		for j+m < len(l) && l[j+m] == '`' {
			m++
		}
		if m == n {
			return j
		}
		j += m - 1
	}
	return 0
}

// isPunct: ASCII punctuation, the characters a backslash can escape.
func isPunct(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

// isMark: a single emphasis or strikethrough mark.
func isMark(c byte) bool { return c == '*' || c == '_' || c == '~' }

// beside: a mark does not open after, or close before, a word's
// character (ASCII letters, digits and the underscore, as the web's \w)
// or another star or tilde.
func beside(c byte) bool {
	return c == '_' || c == '*' || c == '~' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// unmark takes single marks from around words: "*it*", "_it_", "~it~".
// A mark opens only where no word or mark stands before it and a
// character that is not a space follows, and closes after one that is
// not a space where no word or mark follows; so "2 * 3 * 4" and
// snake_case keep their signs.
func unmark(l string) string {
	if !strings.ContainsAny(l, "*_~") {
		return l
	}
	var b strings.Builder
	for i := 0; i < len(l); {
		if isMark(l[i]) && (i == 0 || !beside(l[i-1])) {
			// The words run to the next mark, whichever it is.
			j := i + 1
			for j < len(l) && !isMark(l[j]) {
				j++
			}
			if j < len(l) && j > i+1 && !spaceAt(l, i+1, false) && !spaceAt(l, j, true) && (j+1 == len(l) || !beside(l[j+1])) {
				b.WriteString(l[i+1 : j])
				i = j + 1
				continue
			}
		}
		b.WriteByte(l[i])
		i++
	}
	return b.String()
}

// spaceAt: the character starting at i (or, with before, the one ending
// there) is white space.
func spaceAt(l string, i int, before bool) bool {
	var r rune
	if before {
		r, _ = utf8.DecodeLastRuneInString(l[:i])
	} else {
		r, _ = utf8.DecodeRuneInString(l[i:])
	}
	return unicode.IsSpace(r)
}
