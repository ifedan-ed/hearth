package main

import (
	"testing"

	"hearth/internal/copilot"
)

// A switch left out of `copilot set` stays as it is.
func TestCopilotSetKeepsTheRest(t *testing.T) {
	for _, c := range []struct {
		args              []string
		enabled, office   bool
		enabled2, office2 bool
	}{
		{nil, true, true, true, true},
		{nil, false, false, false, false},
		{[]string{"--off"}, true, true, false, true},
		{[]string{"--office"}, false, false, false, true},
		{[]string{"--off=false", "--office=false"}, false, true, true, false},
	} {
		change, err := copilotChange(append([]string{"--model", "new"}, c.args...))
		if err != nil {
			t.Fatal(err)
		}
		s := copilot.CopilotAdmin{Enabled: c.enabled, Office: c.office, Model: "old"}
		change(&s)
		if s != (copilot.CopilotAdmin{Enabled: c.enabled2, Office: c.office2, Model: "new"}) {
			t.Errorf("%v: %+v", c.args, s)
		}
	}
	if _, err := copilotChange([]string{"--office"}); err == nil {
		t.Error("no model was asked for")
	}
}
