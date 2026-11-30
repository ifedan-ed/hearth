package theming

import (
	"fmt"
	"strings"
	"testing"
)

// An Apps as sent: well-formed ids, none twice in a list, at most 64, and
// empty lists rather than none.
func TestAppsClean(t *testing.T) {
	got, err := Apps{Order: []string{"files", "home", "deck-2"}, Hidden: nil}.clean()
	if err != nil || fmt.Sprint(got.Order) != "[files home deck-2]" || got.Hidden == nil || len(got.Hidden) != 0 {
		t.Fatalf("a good list: %+v %v", got, err)
	}
	// The same app may be in both lists: ordered, and hidden.
	if _, err := (Apps{Order: []string{"mail"}, Hidden: []string{"mail"}}).clean(); err != nil {
		t.Fatalf("ordered and hidden: %v", err)
	}
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("a%d", i)
	}
	for name, bad := range map[string]Apps{
		"twice":        {Order: []string{"mail", "mail"}},
		"hidden twice": {Hidden: []string{"mail", "mail"}},
		"capital":      {Order: []string{"Mail"}},
		"empty id":     {Order: []string{""}},
		"path":         {Hidden: []string{"../x"}},
		"long id":      {Order: []string{strings.Repeat("a", 33)}},
		"too many":     {Order: many},
	} {
		if _, err := bad.clean(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := (Apps{Order: DefaultAppOrder}).clean(); err != nil {
		t.Fatalf("Hearth's own order: %v", err)
	}
}
