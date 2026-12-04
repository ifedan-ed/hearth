package tools_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hearth/internal/copilot"
	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools"
	"hearth/internal/llm"
)

// The registry-level rules for every tool in all.go. They run without a
// database: a declaration is data, checked as data.

// TestEveryToolDeclaresItsChecks: every registered tool passes the
// registry's checks (a permission check run as the person, a time limit,
// a result cap, a confirmation for every action), and one that leaves
// its permission check out is refused: such a build fails here, and the
// server would not start with it.
func TestEveryToolDeclaresItsChecks(t *testing.T) {
	mods := tools.All(tools.Deps{})
	if _, err := tool.NewRegistry(mods...); err != nil {
		t.Fatal(err)
	}
	for _, m := range mods {
		for _, tl := range m.Tools {
			spoilt := *tl
			spoilt.Access = tool.Access{}
			if _, err := tool.NewRegistry(tool.Module{Name: m.Name, Tools: []*tool.Tool{&spoilt}}); err == nil ||
				!strings.Contains(err.Error(), "permission check") {
				t.Errorf("%s without its permission check was registered: %v", tl.Name, err)
			}
		}
	}
}

// TestEveryToolSaysWhatItDid: every tool but a quiet one has a phrase
// for the line that stands for an answer's activity in the chat
// (tool/did.go): a title whose first word is a verb did.go knows, or its
// own DidOne. A tool without one would be missing from that line.
func TestEveryToolSaysWhatItDid(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range reg.All() {
		one, many := tl.Did()
		if tl.Quiet {
			continue
		}
		if one == "" {
			t.Errorf("%s (%q): no past tense for its title; add its verb to tool/did.go or set DidOne", tl.Name, tl.Title)
		}
		if many != "" && !strings.Contains(many, "#") {
			t.Errorf("%s: %q has no # for the count", tl.Name, many)
		}
	}
}

// TestTheTools: the tools there are, in the order the model is told of
// them. The order is part of every turn's request (providers cache it by
// its bytes), so a change here is a decision: add a tool at the end of
// its module, or a module at the end of All.
func TestTheTools(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	var got, actions []string
	for _, tl := range reg.All() {
		got = append(got, reg.Group(tl.Name)+"."+tl.Name)
		if tl.Kind == tool.Action {
			actions = append(actions, tl.Name)
		}
	}
	want := []string{
		"files.search_files", "files.list_folder", "files.read_file", "files.create_file", "files.summarise_folder",
		"mail.search_mail", "mail.read_mail", "mail.draft_mail",
		"pim.list_events", "pim.search_contacts", "pim.list_tasks", "pim.create_event", "pim.create_task",
		"spaces.search_spaces", "spaces.read_space_page",
		"deck.search_deck", "deck.read_board", "deck.read_card", "deck.create_card",
		"index.search",
		"mail_actions.send_mail", "mail_actions.reply_mail", "mail_actions.forward_mail", "mail_actions.organise_mail",
		"file_actions.edit_file", "file_actions.rename_file", "file_actions.move_files", "file_actions.copy_files",
		"file_actions.tag_files", "file_actions.share_file", "file_actions.delete_files",
		"web.web_search", "web.web_read",
		"literature.pubmed_search", "literature.pubmed_read", "literature.arxiv_search", "literature.preprint_search",
		"literature.paper_lookup", "literature.search_references", "literature.save_references",
		"pim_actions.change_event", "pim_actions.cancel_event", "pim_actions.invite_people", "pim_actions.answer_invitation",
		"pim_actions.change_task", "pim_actions.complete_task", "pim_actions.save_contact",
		"notes_actions.create_note_page", "notes_actions.append_note_page",
		"pdf_actions.read_pdf_form", "pdf_actions.fill_pdf_form", "pdf_actions.request_signatures",
		"spaces_actions.write_space_page", "spaces_actions.edit_space_page", "spaces_actions.save_list_item",
		"deck_actions.change_card",
		"documents.write_document", "documents.save_answer", "documents.make_workbook",
		"pictures.view_picture", "pictures.edit_picture", "pictures.write_svg", "pictures.generate_image", "pictures.edit_image",
		"pictures.save_image", "figures.draw_figure", "figures.save_figure", "figures.figure_guide", "figures.chart_data",
		"presentations.make_presentation", "presentations.revise_presentation", "presentations.make_report", "presentations.make_infographic",
		"books.find_in_book", "books.read_pages", "books.book_contents",
		"pages.make_page", "pages.edit_page",
		"memory.update_memory",
		"copilot.load_tools",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("tools\n got %v\nwant %v", got, want)
	}
	if !slices.Equal(actions, []string{"create_file", "summarise_folder", "draft_mail", "create_event", "create_task", "create_card",
		"send_mail", "reply_mail", "forward_mail", "organise_mail",
		"edit_file", "rename_file", "move_files", "copy_files", "tag_files", "share_file", "delete_files", "save_references",
		"change_event", "cancel_event", "invite_people", "answer_invitation", "change_task", "complete_task", "save_contact",
		"create_note_page", "append_note_page", "fill_pdf_form", "request_signatures",
		"write_space_page", "edit_space_page", "save_list_item", "change_card", "write_document", "save_answer", "edit_picture", "write_svg", "save_image", "save_figure"}) {
		t.Fatalf("actions %v", actions)
	}
}

// TestCitedKindsAreKnown: every source kind a tool may cite is one the
// API's ChatSource names (its enum, which the web app's icons follow).
// A new kind is added there and in the web app's kindIcon first.
func TestCitedKindsAreKnown(t *testing.T) {
	f, _ := reflect.TypeFor[copilot.ChatSource]().FieldByName("Kind")
	known := strings.Split(f.Tag.Get("enum"), ",")
	for _, m := range tools.All(tools.Deps{}) {
		for _, tl := range m.Tools {
			for _, k := range tl.Cites {
				if !slices.Contains(known, k) {
					t.Errorf("%s cites %q, which ChatSource does not name", tl.Name, k)
				}
			}
		}
	}
}

// TestOfferedWithoutTheirService: Mail, Spaces and Deck tools are registered but
// not offered on a server without those services, nor sharing without
// the sharing service, nor the calendar actions without scheduling, nor
// Notes' and the PDF tools without theirs, nor the picture tools without
// Files, the picture engine or the model proxy; Files' and the calendars'
// reads are always offered, and so are draw_figure, figure_guide and the
// pages tools, which need nothing.
func TestOfferedWithoutTheirService(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range reg.All() {
		_, offered := reg.Offered(tl.Name, nil)
		group := reg.Group(tl.Name)
		want := group == "files" || group == "pim" || group == "copilot" || group == "file_actions" && tl.Name != "share_file" || tl.Name == "draw_figure" || tl.Name == "figure_guide" || group == "pages"
		if offered != want {
			t.Errorf("%s offered %v without its service", tl.Name, offered)
		}
	}
}

// TestPlainTurnsKeepTheirTools: a turn that loads nothing declares the
// tools it declared before the actions offered on demand were added
// (the always-offered list, byte for byte, then load_tools), so a
// question that needs none of them is read as fast as before; and the
// declaration of everything on demand stays out of it. The figure is
// the size of what the model reads, in characters (about four to a
// token): load_tools may add at most 220 and 110 a group.
func TestPlainTurnsKeepTheirTools(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	size := func(ts []llm.Tool) int {
		raw, _ := json.Marshal(ts)
		return len(raw)
	}
	plain := reg.Offer(nil, nil)
	last := plain.Tools[len(plain.Tools)-1]
	if last.Name != tool.LoadTools {
		t.Fatalf("the last tool is %s", last.Name)
	}
	for _, tl := range plain.Tools {
		if reg.OnDemandGroup(tl.Name) != "" {
			t.Fatalf("%s is declared on a plain turn", tl.Name)
		}
	}
	loader := size([]llm.Tool{last})
	all := reg.Offer(map[string]bool{"mail_actions": true, "file_actions": true, "web": true, "literature": true, "pim_actions": true,
		"notes_actions": true, "pdf_actions": true,
		"spaces_actions": true, "deck_actions": true, "documents": true, "pictures": true, "figures": true, "books": true, "pages": true, "memory": true}, map[string]string{"web_search": "x", "image_model": "x"})
	t.Logf("plain turn: %d characters of tools (load_tools %d); with every group: %d", size(plain.Tools), loader, size(all.Tools))
	groups := strings.Count(last.Description, ": ")
	if loader > 220+110*groups {
		t.Fatalf("load_tools is %d characters; keep its lines short", loader)
	}
}

// maxDeclaration is the most one tool offered on demand may add to a
// request, in characters of its declaration (name, description and
// parameters as sent). A loaded group rides on every later turn of the
// chat, so a tool's long rules belong in a result it returns when asked
// (figure_guide), never in its declaration.
const maxDeclaration = 2000

// TestOnDemandDeclarationsAreSmall: every tool offered on demand keeps
// its declaration under maxDeclaration; the sizes are logged.
func TestOnDemandDeclarationsAreSmall(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range reg.All() {
		if reg.OnDemandGroup(tl.Name) == "" {
			continue
		}
		decl, _ := reg.Declaration(tl.Name)
		raw, _ := json.Marshal([]llm.Tool{decl})
		t.Logf("%s: %d characters", tl.Name, len(raw))
		if len(raw) > maxDeclaration {
			t.Errorf("%s's declaration is %d characters; at most %d", tl.Name, len(raw), maxDeclaration)
		}
	}
}

// TestDataSearchesSayWhen: the searches a model reaches for first when it
// is unsure (the content search, file names, a folder, mail) say in their
// declarations that they are for questions about the person's own data,
// so a general question is answered without them (2026-11-28: "it must
// not try to answer from my files"; the instructions say the same,
// internal/copilot prompt.go).
func TestDataSearchesSayWhen(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"search", "search_files", "list_folder", "search_mail"} {
		decl, ok := reg.Declaration(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		if !strings.Contains(decl.Description, "Only for a question about") {
			t.Errorf("%s does not say when it is for: %q", name, decl.Description)
		}
	}
}

// TestReadsThatWait: the read tools that can carry the model's writing
// to a server a stranger chose, or keep it for later chats, hold their
// call for the person when its text may not be theirs (tool.Hold;
// docs/decisions.md, "Injected text: the Copilot's reads that wait"),
// and only tools whose every result is Hearth's own words are Fixed. A
// new tool of either kind is added here on purpose, after a look at
// what it sends or returns.
func TestReadsThatWait(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	var holds, fixed []string
	for _, tl := range reg.All() {
		if tl.Hold != nil {
			holds = append(holds, tl.Name)
		}
		if tl.Fixed {
			fixed = append(fixed, tl.Name)
		}
	}
	slices.Sort(holds)
	slices.Sort(fixed)
	if want := []string{"update_memory", "web_read"}; !slices.Equal(holds, want) {
		t.Errorf("tools with a Hold: %v, want %v", holds, want)
	}
	if want := []string{"load_tools", "update_memory"}; !slices.Equal(fixed, want) {
		t.Errorf("Fixed tools: %v, want %v", fixed, want)
	}
	// The model is told, so it searches rather than guesses an address.
	d, _ := reg.Declaration("web_read")
	if !strings.Contains(d.Description, "exactly as the person wrote them or as web_search listed them") {
		t.Errorf("web_read does not say which addresses are read at once: %s", d.Description)
	}
}
