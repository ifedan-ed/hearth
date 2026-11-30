package typstlive

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// The text side of co-editing: applying an editor's change to the
// document, and finding the change between two texts.
//
// A change is CodeMirror's ChangeSet as its toJSON writes it, so the
// browser sends exactly what its editor made: a list of sections in the
// order of the document, each a number n (keep n), [n] (delete n), or
// [n, line, line, ...] (replace n with the lines joined by newlines).
// Lengths are in UTF-16 code units, as JavaScript counts; the server
// works in the same units so a position means the same on both sides.

// Change is one change set, as JSON.
type Change = json.RawMessage

// ErrChange is a change that does not fit the text it was made for.
var ErrChange = errors.New("typstlive: the change does not fit the document")

// units is text as UTF-16 code units.
func units(s string) []uint16 { return utf16.Encode([]rune(s)) }

// text is UTF-16 code units as a string.
func text(u []uint16) string { return string(utf16.Decode(u)) }

// Apply applies a change to doc and returns the new text.
func Apply(doc string, change Change) (string, error) {
	var parts []json.RawMessage
	if err := json.Unmarshal(change, &parts); err != nil {
		return "", fmt.Errorf("%w: %v", ErrChange, err)
	}
	src := units(doc)
	out := make([]uint16, 0, len(src))
	pos := 0
	for _, p := range parts {
		var n int
		if json.Unmarshal(p, &n) == nil {
			if n < 0 || pos+n > len(src) {
				return "", ErrChange
			}
			out = append(out, src[pos:pos+n]...)
			pos += n
			continue
		}
		var arr []json.RawMessage
		if err := json.Unmarshal(p, &arr); err != nil || len(arr) == 0 {
			return "", ErrChange
		}
		if err := json.Unmarshal(arr[0], &n); err != nil || n < 0 || pos+n > len(src) {
			return "", ErrChange
		}
		pos += n
		lines := make([]string, len(arr)-1)
		for i, l := range arr[1:] {
			if err := json.Unmarshal(l, &lines[i]); err != nil {
				return "", ErrChange
			}
		}
		if len(lines) > 0 {
			out = append(out, units(strings.Join(lines, "\n"))...)
		}
	}
	// A change covers the whole document it was made for.
	if pos != len(src) {
		return "", ErrChange
	}
	return text(out), nil
}

// Diff is the change that turns a into b: one replacement between their
// common start and end (enough for the editors, which map carets and
// their own edits through any change).
func Diff(a, b string) Change {
	ua, ub := units(a), units(b)
	pre := 0
	for pre < len(ua) && pre < len(ub) && ua[pre] == ub[pre] {
		pre++
	}
	// Never split a surrogate pair.
	if pre > 0 && pre < len(ua) && utf16.IsSurrogate(rune(ua[pre-1])) && ua[pre-1] >= 0xD800 && ua[pre-1] < 0xDC00 {
		pre--
	}
	suf := 0
	for suf < len(ua)-pre && suf < len(ub)-pre && ua[len(ua)-1-suf] == ub[len(ub)-1-suf] {
		suf++
	}
	if suf > 0 && len(ua)-suf > pre && ua[len(ua)-suf] >= 0xDC00 && ua[len(ua)-suf] < 0xE000 {
		suf--
	}
	var parts []any
	if pre > 0 {
		parts = append(parts, pre)
	}
	del := len(ua) - pre - suf
	ins := text(ub[pre : len(ub)-suf])
	if del > 0 || ins != "" {
		sec := []any{del}
		if ins != "" {
			for _, l := range strings.Split(ins, "\n") {
				sec = append(sec, l)
			}
		}
		parts = append(parts, sec)
	}
	if suf > 0 {
		parts = append(parts, suf)
	}
	if parts == nil {
		parts = []any{}
	}
	raw, _ := json.Marshal(parts)
	return raw
}
