package copilot

import (
	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
)

// originOf is where the text the model has read came from, as of one
// step of a turn (tool.Origin has the reason): what web_read and
// update_memory decide by whether to run at once or wait for the
// person. It is read from what the step has in hand anyway (the
// branch's rows and the chat's sources), so it costs no statement, and
// worked out again at every step, so a turn that goes on after a
// decision (Decide, Continue) is judged by what is stored, never by
// anything kept in memory.
//
// Addresses a page may be read from at once: those in the person's own
// messages of the branch, and the chat's web sources. A web source is
// an address a web search listed, or a page already read (which was
// itself named, or confirmed). No other tool numbers a web source (the
// runner refuses a kind a tool does not declare), and nothing a tool
// returned is searched for addresses: a result's text is a stranger's.
//
// Outside text: any result in this turn of a tool that is not Fixed
// (also a tool that is gone, and an action's outcome), a file attached
// to the question, or the document open beside it (document), which
// rides in the instructions. Earlier turns do not count: the person has
// read their answers and asked again.
func originOf(reg *tool.Registry, rows []store.CopilotPathRow, cites *citations, document bool) *tool.Origin {
	o := tool.NewOrigin()
	o.Outside = document
	last := -1
	for i, r := range rows {
		if r.Role == "user" {
			o.NameIn(r.Content)
			last = i
		}
	}
	if last >= 0 {
		o.Outside = o.Outside || rows[last].Attached > 0
		for _, r := range rows[last+1:] {
			if r.Role != "tool" {
				continue
			}
			if t, ok := reg.Get(r.ToolName); !ok || !t.Fixed {
				o.Outside = true
			}
		}
	}
	for _, ref := range cites.refsOf("web") {
		o.Name(ref)
	}
	return o
}
