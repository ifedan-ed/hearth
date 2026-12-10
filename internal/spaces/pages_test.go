package spaces

import (
	"context"
	"strings"
	"testing"
)

// A people block carries a name for each person (readers cannot look
// people up by id), checked without the database.
func TestPeopleBlockNames(t *testing.T) {
	s := &Service{}
	check := func(b Block) error {
		c := Content{Blocks: []Block{b}}
		return s.checkContent(context.Background(), nil, 1, &c)
	}
	if err := check(Block{ID: "p", Kind: "people", UserIDs: []int64{1, 2}, Names: []string{"Ada", "Bo"}}); err != nil {
		t.Fatalf("good block refused: %v", err)
	}
	for _, b := range []Block{
		{ID: "p", Kind: "people"},
		{ID: "p", Kind: "people", UserIDs: []int64{1}},
		{ID: "p", Kind: "people", UserIDs: []int64{1}, Names: []string{strings.Repeat("x", 101)}},
	} {
		if err := check(b); err == nil {
			t.Errorf("bad block allowed: %+v", b)
		}
	}
}

// A page's emoji is one emoji, never words or markup.
func TestCleanIcon(t *testing.T) {
	for icon, ok := range map[string]bool{"": true, "🚀": true, "📘": true, "👍🏽": true, "🇳🇬": true, "❤️": true, "👩‍💻": true,
		"a": false, "abc": false, "<b>": false, "🚀🚀🚀🚀🚀": false, "1": false, "一": false} {
		if _, err := cleanIcon(icon); (err == nil) != ok {
			t.Errorf("%q: %v", icon, err)
		}
	}
}
