package stopping

import (
	"encoding/json"

	"hearth/internal/config"
)

// Table is the steps and each role's totals in whole seconds, as
// budget.json and `hearth stop-budget --json` give them to tools that
// are not Go (the chart's check).
type Table struct {
	Steps []TableStep `json:"steps"`
	// AfterGraceSeconds: per role ("web", "jobs", "all"), the longest the
	// stop takes after SHUTDOWN_SECONDS.
	AfterGraceSeconds map[config.Role]int `json:"afterGraceSeconds"`
	// ShortestAfterGraceSeconds bounds anything that runs beside the
	// steps after Shutdown (a connection's linger).
	ShortestAfterGraceSeconds int `json:"shortestAfterGraceSeconds"`
}

// TableStep is one step of Table.
type TableStep struct {
	Name    string        `json:"name"`
	Seconds int           `json:"seconds"`
	Roles   []config.Role `json:"roles"`
}

// MakeTable builds the table from Steps.
func MakeTable() Table {
	t := Table{AfterGraceSeconds: map[config.Role]int{}, ShortestAfterGraceSeconds: int(ShortestAfterGrace().Seconds())}
	for _, s := range Steps {
		ts := TableStep{Name: s.Name, Seconds: int(s.Bound.Seconds())}
		if s.Web {
			ts.Roles = append(ts.Roles, config.RoleWeb)
		}
		if s.Jobs {
			ts.Roles = append(ts.Roles, config.RoleJobs)
		}
		t.Steps = append(t.Steps, ts)
	}
	for _, r := range Roles {
		t.AfterGraceSeconds[r] = int(AfterGrace(r).Seconds())
	}
	return t
}

// JSON is MakeTable indented, with a final newline: budget.json's bytes.
func JSON() []byte {
	b, err := json.MarshalIndent(MakeTable(), "", "  ")
	if err != nil {
		panic(err) // a fixed struct of strings and numbers always encodes
	}
	return append(b, '\n')
}
