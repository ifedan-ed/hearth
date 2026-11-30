package dictate

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The spoken commands, as people say them, and what each puts in the text.
// The speech models write them out as words ("comma", "full stop"),
// usually with punctuation of their own around them ("stable, full stop,
// new paragraph."), so the pattern takes that punctuation and the spaces
// next to a command with it: what the model guessed there is replaced by
// what was asked for.
var (
	commandRe = regexp.MustCompile(`(?i)[\s,;:.!?]*\b(new[ -]?paragraph|new[ -]?line|full[ -]stop|question[ -]mark|comma)\b[\s,;:.!?]*`)
	marks     = map[string]string{"newparagraph": "\n\n", "newline": "\n", "fullstop": ".", "questionmark": "?", "comma": ","}
)

// ApplyCommands turns the spoken commands in a transcript into the marks
// they stand for: "new line", "new paragraph", "full stop", "comma" and
// "question mark". After a full stop, a question mark or a new line the
// next word starts with a capital. Text without commands comes back as the
// model wrote it, trimmed. How the result joins text already in the field
// (a space before it, a capital at a sentence's start) is the web app's
// part (web/src/ui/dictate/join.ts), as only it knows what is there.
func ApplyCommands(text string) string {
	var b strings.Builder
	capital := false
	// put adds plain words: a space after earlier words (not after a line
	// break), and a capital when a command ended a sentence.
	put := func(words string) {
		words = strings.TrimSpace(words)
		if words == "" {
			return
		}
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte(' ')
		}
		if capital {
			words = upperFirst(words)
		}
		capital = false
		b.WriteString(words)
	}
	last := 0
	for _, m := range commandRe.FindAllStringSubmatchIndex(text, -1) {
		put(text[last:m[0]])
		key := strings.NewReplacer(" ", "", "-", "").Replace(strings.ToLower(text[m[2]:m[3]]))
		mark := marks[key]
		// A mark sits right after the word before it.
		trimmed := strings.TrimRight(b.String(), " ")
		b.Reset()
		b.WriteString(trimmed)
		b.WriteString(mark)
		capital = mark != ","
		last = m[1]
	}
	put(text[last:])
	return strings.Trim(b.String(), " ")
}

// upperFirst capitalises the first letter of s.
func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError || !unicode.IsLower(r) {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}
