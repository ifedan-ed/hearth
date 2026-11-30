package orgpolicy

import (
	"encoding/json"
	"slices"

	"hearth/internal/fault"
)

// AI is the AI policy (docs/plans/organisations.md, O8): the Copilot off,
// only some of the admins' chat models, web search off, and the areas it
// may not reach, for everyone or a group, the strictest wins. internal/
// copilot enforces it in the turn's one settings statement (and the
// Office assistant's), never by hiding a button only.
type AI struct {
	// CopilotOff: no Copilot (the chat, the panel, the Office assistant).
	CopilotOff bool `json:"copilotOff,omitempty"`
	// Models: only these chat models (a subset of the admins' list);
	// empty is any of the admins'.
	Models []string `json:"aiModels,omitempty" maxItems:"50"`
	// NoWebSearch: the Copilot does not search the web.
	NoWebSearch bool `json:"noWebSearch,omitempty"`
	// OffAreas: the areas the Copilot may not reach (mail, files,
	// calendar, notes), as a person's own Access switches do.
	OffAreas []string `json:"aiOffAreas,omitempty" maxItems:"4" enum:"mail,files,calendar,notes"`
}

// AIAreas are the areas an AI policy can keep the Copilot out of.
var AIAreas = []string{"mail", "files", "calendar", "notes"}

// ErrCopilotOff refuses the Copilot to someone whose policy switches it
// off (or allows no model the admins offer).
var ErrCopilotOff = fault.New(403, "copilot_policy", "Your organisation has switched the Copilot off for you")

// stricter is the stricter of two AI policies: off if either, the models
// both allow (two lists: only what both name), web search off if either,
// every area either keeps out.
func (a AI) stricter(b AI) AI {
	out := AI{CopilotOff: a.CopilotOff || b.CopilotOff, NoWebSearch: a.NoWebSearch || b.NoWebSearch}
	out.Models = intersectModels(a.Models, b.Models)
	out.OffAreas = slices.Clone(a.OffAreas)
	for _, x := range b.OffAreas {
		if !slices.Contains(out.OffAreas, x) {
			out.OffAreas = append(out.OffAreas, x)
		}
	}
	return out
}

// intersectModels is what two lists of models allow; an empty list
// allows anything, so the other stands. Two lists with nothing in common
// allow nothing: the result is a list that names no model (not empty).
func intersectModels(a, b []string) []string {
	switch {
	case len(a) == 0:
		return slices.Clone(b)
	case len(b) == 0:
		return slices.Clone(a)
	}
	out := []string{}
	for _, m := range a {
		if slices.Contains(b, m) {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return []string{noModel}
	}
	return out
}

// noModel stands in a list that allows no model at all: no admin lists
// a model by this name.
const noModel = "\x00none"

// ModelsFromJSON intersects the lists of the AI policies covering a
// person as the Copilot's turn statement gives them (a JSON array of
// arrays, one per policy that names models): nil allows any.
func ModelsFromJSON(raw []byte) ([]string, error) {
	var lists [][]string
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &lists); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, l := range lists {
		out = intersectModels(out, l)
	}
	return out, nil
}

// Allows says whether a model may be used under the policy's list.
func (a AI) Allows(model string) bool {
	return len(a.Models) == 0 || slices.Contains(a.Models, model)
}

// cleanAI checks an AI policy's lists: models named once each, areas
// only of AIAreas, in their order. Whether a model is one the admins
// offer is the Copilot's to judge at each turn (their list changes).
func cleanAI(a AI) (models, areas []string, err error) {
	models, areas = []string{}, []string{}
	for _, m := range a.Models {
		if m == "" || len(m) > 200 {
			return nil, nil, fault.Invalid("ai_models", "Not a model")
		}
		if !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	for _, x := range AIAreas {
		if slices.Contains(a.OffAreas, x) {
			areas = append(areas, x)
		}
	}
	if len(areas) != len(slices.Compact(slices.Sorted(slices.Values(a.OffAreas)))) {
		return nil, nil, fault.Invalid("ai_off_areas", "Not an area")
	}
	return models, areas, nil
}
