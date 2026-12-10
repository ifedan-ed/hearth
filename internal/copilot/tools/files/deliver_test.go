package files

import (
	"errors"
	"testing"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
)

// TestNamedFolder: a folder the model passes to a delivering tool is used
// only when the person named it in this chat (Maintainer, 2026-12-09: flash
// cards went into "/Intern Year", which none of his messages named). Named
// is: in the person's own words (case and accents aside, whole words),
// open in Files, or the folder of a file they attached or had open. A
// folder only the model or a tool's result mentions is not.
func TestNamedFolder(t *testing.T) {
	heard := func(texts ...string) *tool.Origin {
		o := tool.NewOrigin()
		for _, s := range texts {
			o.Hear(s)
		}
		return o
	}
	none := func([]int64) ([]filesvc.Node, error) {
		t.Fatal("looked up shown files when nothing was shown")
		return nil, nil
	}
	for _, c := range []struct {
		why  string
		o    *tool.Origin
		dir  string
		want bool
	}{
		{"named in a message", heard("Make flash cards and save them in Intern Year"), "/Intern Year", true},
		{"named in an earlier message", heard("I keep my notes in Intern Year/Cardio", "now make flash cards"), "/Intern Year/Cardio", true},
		{"other case", heard("put it in INTERN YEAR please"), "/Intern Year", true},
		{"accents", heard("save it in resume"), "/Résumé", true},
		{"accents the other way", heard("save it in Résumé"), "/resume", true},
		{"punctuation between words", heard("into intern-year"), "/Intern Year", true},
		{"the whole path written", heard("save to /Work/Reports 2026/"), "/Work/Reports 2026", true},
		{"not named at all", heard("Make flash cards on heart sounds"), "/Intern Year", false},
		{"only a part of the name", heard("my intern notes"), "/Intern Year", false},
		{"inside a longer word", heard("start the quiz"), "/Art", false},
		{"no chat behind the call", nil, "/Intern Year", false},
		{"the folder open in Files", &tool.Origin{Here: "/Intern Year"}, "/Intern Year", true},
		{"another folder open in Files", &tool.Origin{Here: "/Projects"}, "/Intern Year", false},
	} {
		got, err := named(c.o, c.dir, none)
		if err != nil || got != c.want {
			t.Errorf("%s: named(%q) = %v, %v; want %v", c.why, c.dir, got, err, c.want)
		}
	}

	// Mentioned only by the model or in a tool's result: the origin hears
	// the person's messages alone (internal/copilot originOf), so a folder
	// list_folder returned is not heard, and the file goes to the Copilot
	// folder.
	if ok, _ := named(heard("make flash cards on murmurs"), "/Intern Year", none); ok {
		t.Error("a folder the person never wrote was taken as named")
	}

	// The folder of a file the person attached or had open: named; a
	// folder they attached is itself named; any other folder is not.
	o := heard("make flash cards from this")
	o.Shown = []int64{7, 9}
	shown := func(ids []int64) ([]filesvc.Node, error) {
		if len(ids) != 2 {
			t.Fatalf("looked up %v", ids)
		}
		return []filesvc.Node{{ID: 7, Path: "/Intern Year/Cardio/Murmurs.pdf"}, {ID: 9, Path: "/Teaching", IsDir: true}}, nil
	}
	for dir, want := range map[string]bool{"/Intern Year/Cardio": true, "/Teaching": true, "/Intern Year": false, "/": false} {
		if got, err := named(o, dir, shown); err != nil || got != want {
			t.Errorf("shown files: named(%q) = %v, %v; want %v", dir, got, err, want)
		}
	}
	broken := errors.New("db down")
	if _, err := named(o, "/Elsewhere", func([]int64) ([]filesvc.Node, error) { return nil, broken }); !errors.Is(err, broken) {
		t.Errorf("a failed lookup was %v", err)
	}
}
