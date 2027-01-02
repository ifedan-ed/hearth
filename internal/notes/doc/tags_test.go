package doc

import (
	"strings"
	"testing"
)

// TestTagsInFrontMatter: changing a page's tags touches the tags' own
// lines, in the form the file has them, and nothing else.
func TestTagsInFrontMatter(t *testing.T) {
	for _, c := range []struct {
		name, src, want string
		tags            []string
	}{
		{"added to a file without front matter", "Hello #there\n", "---\ntags: [home]\n---\n\nHello #there\n", []string{"home"}},
		{"after Hearth's keys", "---\ncreated: 2026-01-02T03:04:05Z\naliases: [x]\n---\nA\n", "---\ncreated: 2026-01-02T03:04:05Z\ntags: [home, area/topic]\naliases: [x]\n---\nA\n", []string{"home", "area/topic"}},
		{"a list on its line", "---\ntags: [a, \"b c\"] # mine\nother: 1\n---\nA\n", "---\ntags: [a]\nother: 1\n---\nA\n", []string{"a"}},
		{"a list below", "---\ntags:\n  - a\n  - b\nother: 1\n---\nA\n", "---\ntags:\n  - a\n  - c\nother: 1\n---\nA\n", []string{"a", "c"}},
		{"a list over lines", "---\ntags: [asthma,\n  wheeze]\nother: 1\n---\nA\n", "---\ntags: [asthma, wheeze, fever]\nother: 1\n---\nA\n", []string{"asthma", "wheeze", "fever"}},
		{"a list on the next line", "---\ntags:\n  [a, b]\n---\nA\n", "---\ntags:\n  [a, b]\n---\nA\n", []string{"a", "b"}},
		{"line ends kept", "---\r\ntags: a\r\n---\r\nA\r\n", "---\r\ntags: [a, b]\r\n---\r\nA\r\n", []string{"a", "b"}},
		{"none left", "---\ntags: [a]\nother: 1\n---\nA\n", "---\nother: 1\n---\nA\n", []string{}},
		{"the same list", "---\ntags:   [a,b]\n---\nA\n", "---\ntags:   [a,b]\n---\nA\n", []string{"a", "b"}},
		{"words YAML would read", "A\n", "---\ntags: [\"no\", \"2026-12\", _x]\n---\n\nA\n", []string{"no", "2026-12", "_x"}},
	} {
		f := Read([]byte(c.src))
		s := f.Save(f.Doc, SaveOptions{Meta: MetaChange{Tags: &c.tags}})
		if s.Refused != nil || string(s.Bytes) != c.want {
			t.Errorf("%s:\n%q\nwant\n%q (%v)", c.name, s.Bytes, c.want, s.Refused)
			continue
		}
		if got := Read(s.Bytes).Meta.Tags; strings.Join(got, "|") != strings.Join(c.tags, "|") {
			t.Errorf("%s: read back as %q", c.name, got)
		}
	}
}

// TestRenameTags: only tags change, not code, not words that hold a '#'.
func TestRenameTags(t *testing.T) {
	src := "# Plan #work\n\nA #Work/now, #workshop, x#work, `#work` and (#work/) [[Page#work]].\n\n- [ ] do #work\n\n```\n#work\n```\n"
	want := "# Plan #job\n\nA #job/now, #workshop, x#work, `#work` and (#job/) [[Page#work]].\n\n- [ ] do #job\n\n```\n#work\n```\n"
	f := Read([]byte(src))
	d, changed := RenameTags(f.Doc, func(s string) string {
		if strings.EqualFold(s, "work") {
			return "job"
		}
		if strings.HasPrefix(strings.ToLower(s), "work/") {
			return "job" + s[4:]
		}
		return s
	})
	if !changed {
		t.Fatal("nothing changed")
	}
	if s := f.Save(d, SaveOptions{}); s.Refused != nil || string(s.Bytes) != want {
		t.Fatalf("%v\n%s", s.Refused, s.Bytes)
	}
	if _, changed := RenameTags(f.Doc, func(s string) string { return s }); changed {
		t.Error("a rename of nothing changed something")
	}
}

func TestCleanTag(t *testing.T) {
	for in, want := range map[string]string{"#home": "home", " two words ": "two-words", "area/topic/": "area/topic", "Übung": "Übung", "2026": "", "": "", "#": "", "a,b": "", "a#b": ""} {
		if got, ok := CleanTag(in); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
}
