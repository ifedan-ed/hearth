package spaces

import (
	"hearth/internal/tables/cols"
	"strings"
	"testing"
	"time"
)

// The parts of Spaces that need no database: addresses, teasers, views
// applied to a folder (formulas and values: internal/tables/cols).

func TestSlugsKeysTeasers(t *testing.T) {
	for in, want := range map[string]string{"Équipe Café": "equipe-cafe", "  Hello, World!  ": "hello-world", "!!!": "space", "Ünïcödé ok": "unicode-ok"} {
		if got := slugOf(in, 50); got != want {
			t.Errorf("slugOf(%q) = %q, want %q", in, got, want)
		}
	}
	if got := slugOf(strings.Repeat("ab ", 40), 10); got != "ab-ab-ab-a" {
		t.Errorf("long slug: %q", got)
	}
	md := "## Big news\n\nWe **shipped** the [new space](https://x.org) and `code`.\n\n- one\n- two"
	if got := teaser(md, 200); got != "Big news · We shipped the new space and code. one · two" {
		t.Errorf("teaser: %q", got)
	}
	// Lines wrapped inside a paragraph join with a space; list items with
	// a mark between them, but not after a stop.
	if got := teaser("Saturday 17 April.\n- Plant sale: Chi\n- Tours: Ben\n\nTea and\ncake", 200); got != "Saturday 17 April. Plant sale: Chi · Tours: Ben · Tea and cake" {
		t.Errorf("teaser of a list: %q", got)
	}
	if got := teaser(strings.Repeat("word ", 100), 20); !strings.HasSuffix(got, "…") || len([]rune(got)) > 21 {
		t.Errorf("short teaser: %q", got)
	}
	for _, ok := range []string{"/files", "https://a.org/x", "http://a.org"} {
		if !safeURL(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"//evil.org", "javascript:alert(1)", "data:text/html,x", "https://", "ftp://a.org"} {
		if safeURL(bad) {
			t.Errorf("%s allowed", bad)
		}
	}
}

func TestEmbeddable(t *testing.T) {
	s := &Service{opt: Options{EmbedHosts: []string{"youtube.com", "player.vimeo.com"}}}
	for raw, want := range map[string]bool{
		"https://www.youtube.com/embed/x": true, "https://youtube.com/embed/x": true, "https://player.vimeo.com/video/1": true,
		"http://www.youtube.com/embed/x": false, "https://vimeo.com/1": false, "https://evilyoutube.com/x": false,
		"https://user@youtube.com/x": false, "javascript:alert(1)": false,
	} {
		if got := s.embeddable(raw); got != want {
			t.Errorf("embeddable(%s) = %v", raw, got)
		}
	}
}

func TestApplyView(t *testing.T) {
	now := time.Now()
	docs := []Doc{
		{Name: "b.txt", Size: 10, MTime: now, Data: map[string]any{"status": "Draft", "owner": 3.0}},
		{Name: "A folder", IsDir: true, Data: map[string]any{}},
		{Name: "a.txt", Size: 30, MTime: now, Data: map[string]any{"status": "Final", "owner": 5.0}},
		{Name: "c.txt", Size: 20, MTime: now, Data: map[string]any{}},
	}
	have := []cols.Column{{Key: "status", Kind: "choice"}, {Key: "owner", Kind: "person"}}
	got := applyView(append([]Doc{}, docs...), have, nil, []cols.Sort{{Column: "size", Desc: true}}, 5)
	names := []string{}
	for _, d := range got {
		names = append(names, d.Name)
	}
	if strings.Join(names, ",") != "A folder,a.txt,c.txt,b.txt" {
		t.Errorf("sorted: %v", names)
	}
	got = applyView(append([]Doc{}, docs...), have, []cols.Filter{{Column: "owner", Op: "eq", Value: "[Me]"}}, nil, 5)
	if len(got) != 2 || got[1].Name != "a.txt" {
		t.Errorf("mine: %v", got)
	}
	got = applyView(append([]Doc{}, docs...), have, []cols.Filter{{Column: "status", Op: "empty"}}, nil, 5)
	if len(got) != 2 || got[1].Name != "c.txt" {
		t.Errorf("empty: %v", got)
	}
	got = applyView(append([]Doc{}, docs...), have, []cols.Filter{{Column: "name", Op: "contains", Value: "A."}}, nil, 5)
	if len(got) != 2 {
		t.Errorf("contains: %v", got)
	}
}

func TestParseVersion(t *testing.T) {
	if a, b, err := ParseVersion("3.12"); err != nil || a != 3 || b != 12 {
		t.Errorf("3.12: %d %d %v", a, b, err)
	}
	for _, bad := range []string{"3", "a.b", "-1.0", "1.2.3"} {
		if _, _, err := ParseVersion(bad); err == nil {
			t.Errorf("%s parsed", bad)
		}
	}
}

// A filter on a day takes the whole day, and a file without a date is no
// earlier than any.
func TestMatchesDates(t *testing.T) {
	at := "2027-01-02T15:04:05Z"
	for _, c := range []struct {
		v             any
		kind, op, day string
		want          bool
	}{
		{nil, "date", "lt", "2027-01-02", false},
		{"", "date", "le", "2027-01-02", false},
		{nil, "date", "ne", "2027-01-02", true},
		{"2027-01-01", "date", "lt", "2027-01-02", true},
		{at, "datetime", "eq", "2027-01-02", true},
		{at, "datetime", "le", "2027-01-02", true},
		{at, "datetime", "gt", "2027-01-02", false},
		{at, "datetime", "lt", "2027-01-03", true},
		{at, "datetime", "gt", "2027-01-02T15:00:00Z", true},
	} {
		if got := matches(c.v, c.kind, cols.Filter{Op: c.op, Value: c.day}, 0); got != c.want {
			t.Errorf("%v %s %s: %v", c.v, c.op, c.day, got)
		}
	}
}
