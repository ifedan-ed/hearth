package repeats

import "testing"

// Points repeat when they share most of their words of substance; short
// or merely related points do not; an outline line's facts lose those an
// earlier line lists.
func TestRepeatsAndFacts(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"Read-write transactions run one at a time", "Only one read-write transaction runs at a time", true},
		{"Water climbs from roots through xylem vessels", "Xylem vessels carry water up from the roots", true},
		{"Read-only transactions are unlimited", "Read-write transactions run one at a time", false},
		{"Leaves light water", "Leaves light water", false},
		{"Bees pollinate a third of crops", "Bees make honey from nectar in the hive", false},
	} {
		if got := Same(Words(c.a), Words(c.b)); got != c.same {
			t.Errorf("%q against %q: %v", c.a, c.b, got)
		}
	}
	before := []string{"Queens lay up to 2000 eggs a day; drones only mate"}
	if got := Facts("queens lay 2000 eggs each day; workers forage up to 5 km", before); got != "workers forage up to 5 km" {
		t.Errorf("facts: %q", got)
	}
	if got := Facts("Queens lay up to 2000 eggs a day", before); got != "Queens lay up to 2000 eggs a day" {
		t.Errorf("a line of only repeats keeps its words: %q", got)
	}
}
