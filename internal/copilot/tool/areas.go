package tool

import (
	"fmt"
	"slices"
)

// The person's areas: the four parts of their account each person, and
// their organisation's policy, may keep the Copilot out of (Settings,
// Copilot, Uses; the manual: "Switch one off and the Copilot neither
// searches nor reads it"). The names are the switches' own, as the
// settings and the policy store them.
//
// One rule keeps the promise, in three places that each stand alone:
//
//   - Every tool says how it stands to each area its module's services
//     can reach (Tool.Areas). The registry refuses to start with a tool
//     that leaves one out (NewRegistry), so a new tool cannot reach an
//     area without its author deciding which of the three it is.
//   - A tool that is nothing without an area (Whole) is not offered,
//     loaded or run while the area is off (Registry.usable): two map
//     lookups, no query.
//   - A tool only partly about an area (Part: mail sent with a file
//     attached, slides made from files) refuses that part itself, with
//     SwitchedOff, and still does the rest.
//
// Under all of it, a turn's reads of Files run as a person who cannot
// reach what is switched off (internal/copilot, turnConfig.seeing;
// files.User.Hiding): a part a tool forgot to refuse is not found.
const (
	AreaMail     = "mail"
	AreaFiles    = "files"
	AreaCalendar = "calendar"
	AreaNotes    = "notes"
)

// AllAreas are the four, in the order the settings show them.
var AllAreas = []string{AreaMail, AreaFiles, AreaCalendar, AreaNotes}

// Reach is how a tool stands to one area.
type Reach int

const (
	// Never: the tool's module holds a service that reaches the area,
	// but this tool does not use it (draw_figure beside the tools that
	// read pictures from Files). Zero is no answer: a tool must say so.
	Never Reach = iota + 1
	// Part: some of its arguments reach the area and the rest do not;
	// the tool refuses those arguments itself while the area is off
	// (Call.Off, SwitchedOff).
	Part
	// Whole: the tool reads or writes the area whatever its arguments;
	// while the area is off it is not offered, loaded or run.
	Whole
)

// Areas is a tool's answer for each area it could reach.
type Areas map[string]Reach

// areaWords is each area as a refusal names it to the model.
var areaWords = map[string]string{
	AreaMail:     "their mail",
	AreaFiles:    "their files",
	AreaCalendar: "their calendar, contacts and tasks",
	AreaNotes:    "their notes",
}

// SwitchedOff is the refusal of something that would reach an area the
// Copilot is kept out of: it names the area and nothing of what is
// there. "Kept out", not "the person keeps": their organisation's
// policy may be why (the search's refusal says it the same way).
func SwitchedOff(area string) error {
	return Refuse(switchedOff(area))
}

func switchedOff(area string) string {
	return "the Copilot is kept out of " + areaWords[area]
}

// Off says whether the person (or their organisation's policy) keeps
// the Copilot out of an area in this call's turn: one map lookup.
func (c *Call) Off(area string) bool { return c.Settings[PersonOff(area)] != "" }

// checkAreas is the registry's check of one tool's Areas against the
// areas its module's services reach.
func checkAreas(t *Tool, reach []string) error {
	for a, r := range t.Areas {
		if !slices.Contains(AllAreas, a) {
			return fmt.Errorf("tool %q: Areas names %q, which is not one of the person's areas (%v)", t.Name, a, AllAreas)
		}
		if r < Never || r > Whole {
			return fmt.Errorf("tool %q: Areas[%q] is not Never, Part or Whole", t.Name, a)
		}
	}
	for _, a := range reach {
		if _, ok := t.Areas[a]; !ok {
			return fmt.Errorf("tool %q: its module's services reach the person's %s and the tool does not say how it stands to it: "+
				"set Areas[%q] to tool.Whole, tool.Part or tool.Never (tool/areas.go)", t.Name, a, a)
		}
	}
	return nil
}
