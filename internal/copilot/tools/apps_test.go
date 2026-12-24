package tools_test

import (
	"slices"
	"testing"

	"hearth/internal/apps"
	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools"
)

// The tools that work on no app that can be switched off: Files, the web,
// what the Copilot makes itself, and the index's search, which leaves out
// the documents of apps that are off by itself (index.SetOff).
var always = []string{
	"search_files", "move_files", "copy_files", "draw_figure", "load_tools", "list_folder", "read_file", "create_file", "create_folder", "delete_files", "edit_file", "rename_file", "share_file",
	"summarise_folder", "tag_files", "save_answer", "write_document", "make_workbook", "search", "web_search", "web_read", "update_memory",
	"make_page", "edit_page", "chart_data", "edit_image", "edit_picture", "figure_guide", "generate_image", "save_figure", "save_image",
	"view_picture", "write_svg", "make_infographic", "make_presentation", "make_report", "revise_presentation",
	"books", "book_contents", "find_in_book", "read_pages",
	"arxiv_search", "paper_lookup", "preprint_search", "pubmed_read", "pubmed_search",
}

// TestEveryToolHasItsApp: a tool belongs to the app it works on, so it is
// gone when the app is switched off (internal/apps), or is named above.
func TestEveryToolHasItsApp(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	there := map[string]bool{}
	for _, tl := range reg.All() {
		there[tl.Name] = true
		of := ""
		for _, a := range apps.All {
			if slices.Contains(a.Tools, tl.Name) {
				of = a.ID
			}
		}
		if (of != "") == slices.Contains(always, tl.Name) {
			t.Errorf("%s: name it in one app's Tools (internal/apps) or in this test's list (app %q)", tl.Name, of)
		}
	}
	for _, a := range apps.All {
		for _, name := range a.Tools {
			if !there[name] {
				t.Errorf("%s names the tool %s, which there is not", a.ID, name)
			}
		}
	}
}

// TestToolOff: a tool whose app is off is neither offered nor run.
func TestToolOff(t *testing.T) {
	reg, err := tool.NewRegistry(tool.Module{Name: "x", Tools: []*tool.Tool{probe(t, "list_tasks")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Offered("list_tasks", map[string]string{}); !ok {
		t.Fatal("a tool of an app that is on")
	}
	if _, ok := reg.Offered("list_tasks", map[string]string{tool.OffTool("list_tasks"): "off"}); ok {
		t.Fatal("a tool of an app that is off is still there")
	}
}

// probe is one of the real tools with its services taken as there.
func probe(t *testing.T, name string) *tool.Tool {
	t.Helper()
	for _, m := range tools.All(tools.Deps{}) {
		for _, tl := range m.Tools {
			if tl.Name == name {
				c := *tl
				c.Needs = nil
				return &c
			}
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}
