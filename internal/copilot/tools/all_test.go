package tools_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hearth/internal/copilot"
	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools"
	decksvc "hearth/internal/deck"
	filesvc "hearth/internal/files"
	"hearth/internal/llm"
	"hearth/internal/mailapp"
	"hearth/internal/references"
	"hearth/internal/tables"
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
		"file_actions.tag_files", "file_actions.share_file", "file_actions.delete_files", "file_actions.create_folder",
		"web.web_search", "web.web_read",
		"literature.pubmed_search", "literature.pubmed_read", "literature.arxiv_search", "literature.preprint_search",
		"literature.paper_lookup", "literature.search_references", "literature.save_references",
		"literature.list_reference_collections", "literature.add_to_collection", "literature.remove_from_collection", "literature.create_collection",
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
		"forms_tables.read_table", "forms_tables.make_table", "forms_tables.add_rows", "forms_tables.change_rows",
		"forms_tables.read_form", "forms_tables.make_form", "forms_tables.add_questions",
		"copilot.load_tools",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("tools\n got %v\nwant %v", got, want)
	}
	if !slices.Equal(actions, []string{"create_file", "summarise_folder", "draft_mail", "create_event", "create_task", "create_card",
		"send_mail", "reply_mail", "forward_mail", "organise_mail",
		"edit_file", "rename_file", "move_files", "copy_files", "tag_files", "share_file", "delete_files", "create_folder", "save_references",
		"add_to_collection", "remove_from_collection", "create_collection",
		"change_event", "cancel_event", "invite_people", "answer_invitation", "change_task", "complete_task", "save_contact",
		"create_note_page", "append_note_page", "fill_pdf_form", "request_signatures",
		"write_space_page", "edit_space_page", "save_list_item", "change_card", "write_document", "save_answer", "edit_picture", "write_svg", "save_image", "save_figure",
		"make_table", "add_rows", "change_rows", "make_form", "add_questions"}) {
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
		"spaces_actions": true, "deck_actions": true, "documents": true, "pictures": true, "figures": true, "books": true, "pages": true, "memory": true, "forms_tables": true}, map[string]string{"web_search": "x", "image_model": "x"})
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

// TestEveryToolSaysHowItStandsToEachArea: a module is listed with the
// services it was given (All: mod), and every tool of a module whose
// services reach one of the person's areas (their mail, files, calendar
// or notes) says how it stands to it: Whole, Part or Never (tool.Areas).
// A tool that leaves one out is refused by the registry, so the server
// does not start with a tool that could reach an area and is under no
// switch. Each module's reach is pinned here: a service added to a
// module changes it, and that is a decision.
func TestEveryToolSaysHowItStandsToEachArea(t *testing.T) {
	mods := tools.All(tools.Deps{})
	reach := map[string]string{}
	for _, m := range mods {
		reach[m.Name] = strings.Join(m.Reach, ",")
		for _, a := range m.Reach {
			for _, tl := range m.Tools {
				spoilt := *tl
				spoilt.Areas = tool.Areas{}
				for k, v := range tl.Areas {
					if k != a {
						spoilt.Areas[k] = v
					}
				}
				_, err := tool.NewRegistry(tool.Module{Name: m.Name, Reach: m.Reach, Tools: []*tool.Tool{&spoilt}})
				if err == nil || !strings.Contains(err.Error(), "does not say how it stands") {
					t.Errorf("%s without its answer for %s was registered: %v", tl.Name, a, err)
				}
			}
		}
	}
	want := map[string]string{
		"files": "files", "file_actions": "files", "pdf_actions": "files", "documents": "files", "pictures": "files", "figures": "files",
		"presentations": "files", "pages": "files", "spaces": "files", "spaces_actions": "files",
		"mail": "mail,files,calendar", "mail_actions": "mail,files,calendar",
		"pim": "calendar", "pim_actions": "calendar", "notes_actions": "files,notes",
		"index": "mail,files,calendar,notes", "books": "mail,files,calendar,notes",
		"deck": "files", "deck_actions": "files", "literature": "files", "web": "", "memory": "", "forms_tables": "files",
	}
	if !reflect.DeepEqual(reach, want) {
		t.Fatalf("what the modules' services reach\n got %v\nwant %v", reach, want)
	}
}

// TestEveryServiceIsPlaced: every field of every module's own Deps (as
// All gives them, files' Sharing within files' included) is a service
// placed in tools.Reaches, with the areas it reaches or with none, or
// plain data. A new service not placed there stops All, and so the
// server at start, so its areas are decided before a tool uses it.
func TestEveryServiceIsPlaced(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("a module's Deps holds an unplaced service: %v", r)
		}
	}()
	tools.All(tools.Deps{})
}

// TestReachRefusesAServiceNotPlaced: a Deps field that is a service not
// in tools.Reaches stops the listing with its name, as a struct of
// structs does for a field deep inside; plain data passes. Before, such a
// field was passed over as reaching nothing, so a module given a new
// service reached an area no tool answered for.
func TestReachRefusesAServiceNotPlaced(t *testing.T) {
	type unplaced struct{ n int }
	type inner struct{ Svc *unplaced }
	type deps struct {
		Origin string
		Limit  int64
		Files  *filesvc.Service
	}
	if got := tools.ReachOf(reflect.TypeFor[deps]()); !slices.Equal(got, []string{tool.AreaFiles}) {
		t.Fatalf("plain data and Files: %v", got)
	}
	for name, ty := range map[string]reflect.Type{
		"a service":           reflect.TypeFor[struct{ Svc *unplaced }](),
		"one inside a struct": reflect.TypeFor[struct{ In inner }](),
		"a list of services":  reflect.TypeFor[struct{ Svcs []*filesvc.Service }](),
	} {
		func() {
			defer func() {
				if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "not in tools.Reaches") {
					t.Errorf("%s not placed: %v", name, r)
				}
			}()
			got := tools.ReachOf(ty)
			t.Errorf("%s not placed was taken as reaching %v", name, got)
		}()
	}
}

// TestServicesReachWhatTheyHold: the services that reach an area besides
// their own say so (the gaps found in review): mail reads and writes
// files (attachments), a board's cards have files attached, a References
// record links its PDFs in Files; a person's own tables count as their
// files (the owner, 2026-12-05).
func TestServicesReachWhatTheyHold(t *testing.T) {
	for ty, want := range map[reflect.Type][]string{
		reflect.TypeFor[*mailapp.Service]():    {tool.AreaMail, tool.AreaFiles, tool.AreaCalendar},
		reflect.TypeFor[*decksvc.Service]():    {tool.AreaFiles},
		reflect.TypeFor[*references.Service](): {tool.AreaFiles},
		reflect.TypeFor[*tables.Service]():     {tool.AreaFiles},
	} {
		if got := tools.Reaches[ty]; !slices.Equal(got, want) {
			t.Errorf("%v reaches %v, want %v", ty, got, want)
		}
	}
}

// TestASwitchTakesItsToolsAway: the tools each switch keeps out, by
// name. These are the tools that are nothing without the area (Whole);
// a tool only partly about it stays and refuses that part itself. The
// lists are what a person sees refuse when they switch an area off, so a
// change here is a change to the promise in the manual (Settings,
// Copilot, Uses).
func TestASwitchTakesItsToolsAway(t *testing.T) {
	reg, err := tool.NewRegistry(tools.All(tools.Deps{})...)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		tool.AreaMail: {"search_mail", "read_mail", "draft_mail", "send_mail", "reply_mail", "forward_mail", "organise_mail"},
		tool.AreaFiles: {"search_files", "list_folder", "read_file", "create_file", "summarise_folder",
			"edit_file", "rename_file", "move_files", "copy_files", "tag_files", "share_file", "delete_files", "create_folder",
			"read_pdf_form", "fill_pdf_form", "request_signatures", "write_document", "save_answer", "make_workbook",
			"view_picture", "edit_picture", "write_svg", "save_image", "save_figure", "chart_data",
			"read_table", "make_table", "add_rows", "change_rows", "read_form", "make_form", "add_questions"},
		tool.AreaCalendar: {"list_events", "search_contacts", "list_tasks", "create_event", "create_task",
			"change_event", "cancel_event", "invite_people", "answer_invitation", "change_task", "complete_task", "save_contact"},
		tool.AreaNotes: {"create_note_page", "append_note_page"},
	}
	parts := map[string][]string{
		tool.AreaMail:     {"search"},
		tool.AreaFiles:    {"search_spaces", "search", "send_mail", "reply_mail", "forward_mail", "edit_image", "draw_figure", "make_presentation", "revise_presentation", "make_report", "make_infographic", "find_in_book", "read_pages", "book_contents", "make_page", "edit_page"},
		tool.AreaCalendar: {"search", "send_mail", "reply_mail", "forward_mail"},
		tool.AreaNotes:    {"search"},
	}
	for _, area := range tool.AllAreas {
		off := map[string]string{tool.PersonOff(area): "off"}
		var gone, part []string
		for _, tl := range reg.All() {
			if strings.Contains(reg.NotOffered(tl.Name, off), "kept out of") {
				gone = append(gone, tl.Name)
			}
			// With nothing switched off no tool is kept out.
			if strings.Contains(reg.NotOffered(tl.Name, nil), "kept out of") {
				t.Errorf("%s is kept out with every area on", tl.Name)
			}
			if tl.Areas[area] == tool.Part {
				part = append(part, tl.Name)
			}
		}
		if !slices.Equal(gone, want[area]) {
			t.Errorf("%s off keeps out\n got %v\nwant %v", area, gone, want[area])
		}
		if !slices.Equal(part, parts[area]) {
			t.Errorf("partly about %s\n got %v\nwant %v", area, part, parts[area])
		}
	}
}
