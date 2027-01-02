package tool

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Args are a call's arguments as the model wrote them. They are read
// leniently, because models write numbers as strings and the other way
// round; what a tool cannot use it refuses with Refuse, so the model can
// try again.
type Args map[string]any

// Str is a text argument, trimmed ("" when missing); a number is written
// out.
func (a Args) Str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprint(int64(v))
	}
	return ""
}

// Raw is a text argument exactly as written (a file's content, a mail's
// body: their spaces matter).
func (a Args) Raw(k string) string {
	s, _ := a[k].(string)
	return s
}

// Num is a whole-number argument (0 when missing or not a number).
func (a Args) Num(k string) int64 {
	switch v := a[k].(type) {
	case float64:
		return int64(v)
	case string:
		var n int64
		_, _ = fmt.Sscan(v, &n)
		return n
	}
	return 0
}

// Bool is a yes-or-no argument (false when missing).
func (a Args) Bool(k string) bool {
	switch v := a[k].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// Strs is a list of texts, given as a list or as one comma-separated
// text; empty entries are dropped.
func (a Args) Strs(k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// Clip shortens text for the model to n characters, saying where it was
// cut so the model never takes a part for the whole.
func Clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n[... cut here]"
}

// OneLine is s on one line, shortened to n characters with "...".
func OneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// Count is a step's note for a number of things: "1 file", "3 files";
// "found" is the same for one and many ("3 found").
func Count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	if word == "found" {
		return strconv.Itoa(n) + " found"
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// NonEmpty are the texts that are not empty, in order.
func NonEmpty(vs ...string) []string {
	var out []string
	for _, v := range vs {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Times the model writes, read in the person's zone (calendars, tasks,
// cards).

// ParseDay reads "2026-11-30" in the person's zone.
func ParseDay(s string, z *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02", s, z)
	return t, err == nil
}

// DayEnd is the last minute of a day in its own zone, by the clock: a
// day the clocks change in is not 24 hours long.
func DayEnd(day time.Time) time.Time {
	y, m, d := day.Date()
	return time.Date(y, m, d, 23, 59, 0, 0, day.Location())
}

// ParseWhen reads a model's time: a day ("2026-11-30") or a wall time
// ("2026-11-30T14:00", seconds optional) in the person's zone. allDay
// says it was a day.
func ParseWhen(s string, z *time.Location) (t time.Time, allDay bool, ok bool) {
	s = strings.TrimSpace(s)
	if d, ok := ParseDay(s, z); ok {
		return d, true, true
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, z); err == nil {
			return t.In(z), false, true
		}
	}
	return time.Time{}, false, false
}
