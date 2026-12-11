package reader

import (
	"slices"
	"testing"

	"hearth/internal/audiometa"
	"hearth/internal/files"
)

// TestNaturalOrder: names sort as people read them.
func TestNaturalOrder(t *testing.T) {
	names := []string{"Part 10.mp3", "part 2.mp3", "Part 1.mp3", "Part 02b.mp3", "Intro.mp3", "Part 1 - extra.mp3", "10.mp3", "9.mp3", "009a.mp3"}
	slices.SortFunc(names, naturalCompare)
	want := []string{"9.mp3", "009a.mp3", "10.mp3", "Intro.mp3", "Part 1 - extra.mp3", "Part 1.mp3", "part 2.mp3", "Part 02b.mp3", "Part 10.mp3"}
	if !slices.Equal(names, want) {
		t.Errorf("order:\n got %q\nwant %q", names, want)
	}
}

// TestOrderParts: track tags decide only when every file has one and no
// two clash.
func TestOrderParts(t *testing.T) {
	part := func(name string, disc, track int) readPart {
		return readPart{node: files.Node{Name: name}, info: audiometa.Info{Disc: disc, Track: track}}
	}
	names := func(ps []readPart) []string {
		out := make([]string, len(ps))
		for i, p := range ps {
			out[i] = p.node.Name
		}
		return out
	}
	ps := []readPart{part("c", 1, 1), part("a", 2, 1), part("b", 1, 2)}
	orderParts(ps)
	if got := names(ps); !slices.Equal(got, []string{"c", "b", "a"}) {
		t.Errorf("tagged: %q", got)
	}
	ps = []readPart{part("c", 0, 1), part("a", 0, 0), part("b", 0, 2)}
	orderParts(ps)
	if got := names(ps); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("one untagged: %q", got)
	}
	ps = []readPart{part("c", 0, 1), part("a", 0, 1)}
	orderParts(ps)
	if got := names(ps); !slices.Equal(got, []string{"a", "c"}) {
		t.Errorf("clash: %q", got)
	}
}

// TestAudioPosition: an audiobook's place is seconds, with a speed in
// range.
func TestAudioPosition(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{"t":0}`: true, `{"t":12.5,"speed":2}`: true, `{"t":3,"speed":0.5}`: true,
		`{}`: false, `{"t":-1}`: false, `{"t":1,"speed":4}`: false, `{"t":"1"}`: false, `{"page":1,"at":0}`: false, `{"t":1e9}`: false,
	} {
		if err := validPosition(KindAudiobook, []byte(raw)); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}
