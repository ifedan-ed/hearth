package copilot

import (
	"encoding/json"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
)

// offerFor is the tool list of one step of a turn, from the branch the
// model is about to read (the rows the step reads anyway, so working it
// out costs no statement): the tools always offered, plus the groups
// offered on demand that the question names by a hint, that load_tools
// loaded earlier in the branch, or whose tools the branch has called
// (tool.Registry.Wanted). A plain question gets exactly the list every
// other plain question gets, so providers' prompt caches keep hitting
// and the first word waits for nothing more (docs/copilot-v2.md, C7).
//
// extra are groups this step offers besides (a book in play offers the
// book tools: books.go).
func offerFor(reg *tool.Registry, rows []store.CopilotPathRow, settings map[string]string, extra ...string) tool.Offer {
	question := lastQuestion(rows)
	var loads, used []string
	for _, r := range rows {
		switch r.Role {
		case "tool":
			used = append(used, r.ToolName)
		case "assistant":
			for _, c := range callsOf(r.ToolCalls) {
				if c.Name == tool.LoadTools {
					loads = append(loads, groupsOf(c.Args)...)
				}
			}
		}
	}
	return reg.Offer(reg.Wanted(question, append(loads, extra...), used), settings)
}

// lastQuestion is the person's latest question in the branch.
func lastQuestion(rows []store.CopilotPathRow) string {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Role == "user" {
			return rows[i].Content
		}
	}
	return ""
}

// groupsOf are the groups a load_tools call named (its arguments as the
// model wrote them; nothing when they are not JSON).
func groupsOf(raw string) []string {
	var a tool.Args
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil
	}
	return a.Strs("groups")
}
