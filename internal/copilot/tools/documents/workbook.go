package documents

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hearth/internal/copilot/tool"
	filetools "hearth/internal/copilot/tools/files"
	"hearth/internal/copilot/tools/pictures"
	"hearth/internal/officegen"
)

// make_workbook: an Excel workbook the Copilot builds (a budget, a
// planner, a table worked out from what it read), with several sheets
// and formulas the spreadsheet works out when opened. It is a deliverable
// (Maintainer, 2026-12-02): written as a new file in the person's Copilot
// folder, or the folder they named, never over a file (files.Deliver),
// and shown as one card; write_document stays the proposal that turns
// Markdown tables into a workbook.

// Bounds of a workbook made here: a planner or a budget is far smaller;
// a model writing more is copying data that belongs in a file it reads.
const (
	maxSheets     = 10
	maxSheetCells = 5000
)

// FileView is a delivered file's card in the chat
// (web/src/screens/copilot/views/File.tsx).
type FileView struct {
	File int64  `json:"file,omitempty"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
	// Detail is one line under the name ("3 sheets, 42 cells").
	Detail string `json:"detail"`
}

// workbookArgs are make_workbook's sheets as the model gives them.
type workbookArgs struct {
	Sheets []struct {
		Name string  `json:"name"`
		Rows [][]any `json:"rows"`
	} `json:"sheets"`
}

func (m module) workbook() *tool.Tool {
	return &tool.Tool{
		Name:  "make_workbook",
		Areas: tool.Areas{tool.AreaFiles: tool.Whole},
		Title: "Make a workbook",
		Description: "Make an Excel workbook (.xlsx) and save it in the person's Copilot folder, or folder if they named one: sheets of rows, " +
			"the first row each sheet's header. A cell is a number, text, or a formula starting with = (=SUM(B2:B9), =B2*C2), worked out when opened. " +
			"At most 10 sheets and 5,000 cells.",
		Params: `{"type":"object","properties":{"title":{"type":"string"},"folder":{"type":"string"},"sheets":{"type":"array","maxItems":` + strconv.Itoa(maxSheets) + `,"items":{"type":"object",` +
			`"properties":{"name":{"type":"string"},"rows":{"type":"array","items":{"type":"array","items":{}}}},"required":["rows"]}}},"required":["title","sheets"]}`,
		Access:  access,
		Cites:   []string{"file"},
		Needs:   m.on,
		Timeout: time.Minute, MaxResult: 2000,
		Label: func(a tool.Args) string { return "Making " + tool.OneLine(a.Str("title"), 60) },
		Run: func(ctx context.Context, c *tool.Call) (tool.Result, error) {
			title := strings.TrimSpace(c.Args.Str("title"))
			if title == "" {
				return tool.Result{}, tool.Refuse("the workbook needs a title")
			}
			sheets, cells, err := sheetsOf(c.Args)
			if err != nil {
				return tool.Result{}, err
			}
			data, err := officegen.Workbook(title, sheets)
			if err != nil {
				return tool.Result{}, err
			}
			view := FileView{Name: pictures.TitleName(title, "Workbook") + ".xlsx", Detail: fmt.Sprintf("%s, %s", tool.Count(len(sheets), "sheet"), tool.Count(cells, "cell"))}
			n, err := filetools.Deliver(ctx, m.Files, c, c.Args.Str("folder"), view.Name, data)
			if err != nil {
				return tool.Result{}, err
			}
			view.File, view.Name, view.Path = n.ID, n.Name, n.Path
			return tool.Result{Text: fmt.Sprintf("%s The workbook (%s) is shown to the person as a card; do not repeat its cells.", n.Where, view.Detail),
				Note: "saved", Link: filetools.Link(n.Path), View: view}, nil
		},
	}
}

// sheetsOf reads make_workbook's sheets: each cell a number, text or a
// formula, within the bounds; a sheet with no rows refused.
func sheetsOf(a tool.Args) ([]officegen.Sheet, int, error) {
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, 0, err
	}
	var w workbookArgs
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, 0, tool.Refuse("sheets is a list of {name, rows: [[cell, ...], ...]}")
	}
	if len(w.Sheets) == 0 || len(w.Sheets) > maxSheets {
		return nil, 0, tool.Refuse(fmt.Sprintf("give 1 to %d sheets", maxSheets))
	}
	cells := 0
	out := make([]officegen.Sheet, 0, len(w.Sheets))
	for i, s := range w.Sheets {
		if len(s.Rows) == 0 {
			return nil, 0, tool.Refuse(fmt.Sprintf("sheet %d has no rows", i+1))
		}
		sh := officegen.Sheet{Name: tool.OneLine(s.Name, 31)}
		for _, r := range s.Rows {
			row := make([]string, len(r))
			for j, v := range r {
				switch x := v.(type) {
				case nil:
				case string:
					row[j] = x
				case float64:
					row[j] = strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%f", x), "0"), ".")
				case bool:
					row[j] = strings.ToUpper(fmt.Sprint(x))
				default:
					return nil, 0, tool.Refuse(fmt.Sprintf("sheet %d: a cell is a number, text or a formula, not %T", i+1, v))
				}
			}
			cells += len(row)
			sh.Rows = append(sh.Rows, row)
		}
		if cells > maxSheetCells {
			return nil, 0, tool.Refuse(fmt.Sprintf("at most %d cells in a workbook made here; keep the data in a file and chart or read it from there", maxSheetCells))
		}
		out = append(out, sh)
	}
	return out, cells, nil
}
