package httpapi_test

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"hearth/internal/copilot"
	"hearth/internal/files"
	"hearth/internal/llm/llmtest"
)

// TestCopilotSavesOnlyToANamedFolder (Maintainer, 2026-12-09: "Copilot only
// saves to a folder you name; else Copilot folder"): a model that passes
// a folder to make_page on its own, as flash cards once went into his
// "/Intern Year", gets the Copilot folder instead and a result that says
// so; a folder only a tool's result listed is no better; one the person
// wrote, or the folder of a file they attached, is used.
func TestCopilotSavesOnlyToANamedFolder(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	for _, dir := range []string{"/Intern Year", "/Teaching"} {
		if _, err := e.app.Files.Mkdir(ctx, fu, dir); err != nil {
			t.Fatal(err)
		}
	}
	page := func(title, folder string) llmtest.Call {
		return llmtest.Call{Name: "make_page", Args: map[string]any{"title": title, "html": llmtest.QuizPage, "folder": folder}}
	}
	exists := func(p string) bool {
		_, err := e.app.Files.Stat(ctx, fu, p)
		return err == nil
	}

	// No folder named: the model's own choice is set aside.
	e.llm.Script = obedient(page("Murmur cards", "/Intern Year"))
	tr := al.ask(0, "Make flash cards on heart murmurs")
	v := stepView(t, tr, "make_page")
	if v["path"] != "/Copilot/Murmur cards.html" || !exists("/Copilot/Murmur cards.html") || exists("/Intern Year/Murmur cards.html") {
		t.Fatalf("saved at %v", v["path"])
	}
	res := e.toolResults(tr.chat())
	if !strings.Contains(res, "Saved in Copilot/Murmur cards.html (/files/all/Copilot/Murmur%20cards.html); name a folder to save elsewhere.") ||
		!strings.Contains(res, "Not in /Intern Year") {
		t.Fatalf("the result does not say where it went: %s", res)
	}

	// The folder is only in a tool's result (list_folder): still not named.
	e.llm.Script = obedient(llmtest.Call{Name: "list_folder", Args: map[string]any{"path": "/"}}, page("Valve cards", "/Intern Year"))
	tr = al.ask(0, "Make flash cards on valve disease")
	if v := stepView(t, tr, "make_page"); v["path"] != "/Copilot/Valve cards.html" {
		t.Fatalf("a folder a tool listed was used: %v", v["path"])
	}

	// Named by the person, in other case and an earlier message: used.
	e.llm.Script = obedient()
	chat := al.ask(0, "I keep these in my intern year folder").chat()
	e.llm.Script = obedient(page("ECG cards", "/Intern Year"))
	tr = al.ask(chat, "Make flash cards on ECG axis")
	if v := stepView(t, tr, "make_page"); v["path"] != "/Intern Year/ECG cards.html" || !exists("/Intern Year/ECG cards.html") {
		t.Fatalf("the named folder was not used: %v", v["path"])
	}

	// The folder of a file the person attached: used, though never written.
	data := []byte("# Murmurs\n\nA diastolic murmur is always abnormal.")
	n, _, err := e.app.Files.Write(ctx, fu, "/Teaching/Murmurs.md", bytes.NewReader(data), int64(len(data)), files.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	att := must(t, al.do("POST", "/api/v1/copilot/attachments", map[string]any{"file": n.ID}), 201)
	e.llm.Script = obedient(page("Teaching cards", "/Teaching"))
	tr = al.question(map[string]any{"chat": 0, "text": "Make flash cards from this", "attachments": []int64{int64(att.body["id"].(float64))}})
	if v := stepView(t, tr, "make_page"); v["path"] != "/Teaching/Teaching cards.html" {
		t.Fatalf("the attached file's folder was not used: %v", v["path"])
	}

	// create_file is under the same rule (2026-12-10: asked for flash
	// cards with no folder named, the model called it with the top
	// folder, and the card proposed the top of his files). The card
	// shows the Copilot folder, and the result says where the file went.
	bo, boID := e.person("bob")
	bu := files.User{ID: boID, Username: "bob"}
	e.llm.Script = obedient(llmtest.Call{Name: "create_file", Args: map[string]any{"path": "/Flash cards.md", "content": "# Cards\n\nS1, S2."}})
	tr = bo.ask(0, "Make flash cards on heart sounds")
	card := proposal(t, tr)
	if field(card, "Folder") != "/Copilot" || field(card, "Name") != "Flash cards.md" {
		t.Fatalf("the card proposes %+v", card.Fields)
	}
	if _, err := e.app.Files.Stat(ctx, bu, "/Copilot/Flash cards.md"); err == nil {
		t.Fatal("written before the yes")
	}
	if got := decided(t, bo.decide(tr.chat(), card, true)); got.State != "done" || got.Link != "/files/all/Copilot/Flash%20cards.md" {
		t.Fatalf("confirmed: %+v", got)
	}
	if _, err := e.app.Files.Stat(ctx, bu, "/Flash cards.md"); err == nil {
		t.Fatal("the file is at the top of his files")
	}
	if res := e.toolResults(tr.chat()); !strings.Contains(res, "Saved in Copilot/Flash cards.md (/files/all/Copilot/Flash%20cards.md); name a folder to save elsewhere.") ||
		!strings.Contains(res, "Not in the top of their files") {
		t.Fatalf("the result does not say where it went: %s", res)
	}
	// "I can tell it where to store files": a folder's name in his
	// message, or (below) a whole path, and create_file writes there.
	if _, err := e.app.Files.Mkdir(ctx, bu, "/Cardiology"); err != nil {
		t.Fatal(err)
	}
	e.llm.Script = obedient(llmtest.Call{Name: "create_file", Args: map[string]any{"path": "/Cardiology/Murmurs.md", "content": "# Murmurs"}})
	tr = bo.ask(0, "Make notes on murmurs and put them in my cardiology folder")
	card = proposal(t, tr)
	if field(card, "Folder") != "/Cardiology" {
		t.Fatalf("a folder named in the message was not used: %+v", card.Fields)
	}
	bo.decide(tr.chat(), card, true)
	if _, err := e.app.Files.Stat(ctx, bu, "/Cardiology/Murmurs.md"); err != nil {
		t.Fatalf("not written where the person said: %v", err)
	}
	if res := e.toolResults(tr.chat()); strings.Contains(res, "name a folder to save elsewhere") {
		t.Fatalf("a file saved where the person said is reported as moved: %s", res)
	}
	// A whole path the person typed names its folder: used as written.
	if _, err := e.app.Files.Mkdir(ctx, bu, "/Revision"); err != nil {
		t.Fatal(err)
	}
	e.llm.Script = obedient(llmtest.Call{Name: "create_file", Args: map[string]any{"path": "/Revision/Valves.md", "content": "# Valves"}})
	tr = bo.ask(0, "Write my valve notes to /Revision/Valves.md")
	card = proposal(t, tr)
	if field(card, "Folder") != "/Revision" {
		t.Fatalf("a typed path was not used: %+v", card.Fields)
	}
	bo.decide(tr.chat(), card, true)
	if _, err := e.app.Files.Stat(ctx, bu, "/Revision/Valves.md"); err != nil {
		t.Fatalf("not written where the person said: %v", err)
	}
}

// TestCopilotCardsSaveOnlyToANamedFolder: every tool that makes a new
// file after a confirmation card is under the named-folder rule too
// (tools/files Settle): create_file, write_svg, save_answer,
// write_document, save_figure and copy_files (save_image: in
// TestCopilotImages, which has the picture model set up). For each, with
// a model that passes a folder of the person's on its own:
//   - nobody named the folder: the card shows the Copilot folder, nothing
//     is written before the person confirms; then the file is there, not
//     in the model's folder, and the result says so in plain words;
//   - the person named the folder: the card shows it and the file goes
//     there.
func TestCopilotCardsSaveOnlyToANamedFolder(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	for i, c := range []struct {
		tool, group, file string
		// first is a question asked before, with the stand-in's own
		// script, for what the tool works on (an answer, a figure).
		first string
		args  func(folder string, made int64) map[string]any
	}{
		{tool: "create_file", file: "Murmur cards.md",
			args: func(f string, _ int64) map[string]any {
				return map[string]any{"path": f + "/Murmur cards.md", "content": "# Cards"}
			}},
		{tool: "write_svg", group: "pictures", file: "Murmurs.svg",
			args: func(f string, _ int64) map[string]any {
				return map[string]any{"path": f + "/Murmurs.svg", "content": llmtest.SVG}
			}},
		{tool: "save_answer", group: "documents", file: "Murmur answer.md", first: "What is a murmur?",
			args: func(f string, _ int64) map[string]any {
				return map[string]any{"format": "md", "folder": f, "name": "Murmur answer"}
			}},
		{tool: "write_document", group: "documents", file: "Murmur notes.docx",
			args: func(f string, _ int64) map[string]any {
				return map[string]any{"format": "docx", "folder": f, "name": "Murmur notes", "markdown": "# Murmurs\n\nSystolic and diastolic."}
			}},
		{tool: "save_figure", group: "figures", file: "Murmur chart.svg", first: "Draw a chart of the visits",
			args: func(f string, made int64) map[string]any {
				return map[string]any{"picture": made, "folder": f, "name": "Murmur chart"}
			}},
		{tool: "copy_files", group: "file_actions", file: "Murmurs.md",
			args: func(f string, _ int64) map[string]any {
				return map[string]any{"paths": []string{"/Source/Murmurs.md"}, "to": f}
			}},
	} {
		al, alID := e.person("person" + itoa(int64(i)))
		fu := files.User{ID: alID, Username: "person" + itoa(int64(i))}
		exists := func(p string) bool {
			_, err := e.app.Files.Stat(ctx, fu, p)
			return err == nil
		}
		for _, dir := range []string{"/Intern Year", "/Source"} {
			if _, err := e.app.Files.Mkdir(ctx, fu, dir); err != nil {
				t.Fatal(err)
			}
		}
		data := []byte("# Murmurs")
		if _, _, err := e.app.Files.Write(ctx, fu, "/Source/Murmurs.md", bytes.NewReader(data), int64(len(data)), files.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
		// One script for the whole case, set before its first question
		// (the stand-in reads Script as requests come): the first
		// question, when there is one, gets what the tool works on (a
		// figure drawn, or plain words for an answer); every other
		// question gets the tool, with the model's own folder.
		var made atomic.Int64
		var steps []llmtest.Call
		if c.group != "" {
			steps = append(steps, llmtest.Call{Name: "load_tools", Args: map[string]any{"groups": []string{c.group}}})
		}
		e.llm.Script = func(r llmtest.Request) llmtest.Reply {
			asked, tools := "", 0
			for _, m := range r.Messages {
				switch m.Role {
				case "user":
					asked, tools = m.Text(), 0
				case "tool":
					tools++
				}
			}
			if c.first != "" && asked == c.first {
				if c.tool == "save_figure" && tools == 0 {
					return llmtest.Reply{Calls: []llmtest.Call{{Name: "draw_figure", Args: map[string]any{"type": "bar_chart", "title": "Visits by month",
						"alt": "A bar chart of visits by month.", "spec": map[string]any{"categories": []string{"Jan", "Feb"},
							"series":     []map[string]any{{"label": "Visits", "values": []float64{12, 18}}},
							"value_axis": map[string]any{"label": "Visits", "min": 0}}}}}}
				}
				return llmtest.Reply{Text: "A murmur is the sound of blood flowing through the heart."}
			}
			if tools < len(steps) {
				return llmtest.Reply{Calls: []llmtest.Call{steps[tools]}}
			}
			if tools == len(steps) {
				return llmtest.Reply{Calls: []llmtest.Call{{Name: c.tool, Args: c.args("/Intern Year", made.Load())}}}
			}
			return llmtest.Reply{Text: "Done."}
		}
		var chat int64
		if c.first != "" {
			tr := al.ask(0, c.first)
			chat = tr.chat()
			if c.tool == "save_figure" {
				made.Store(int64(stepView(t, tr, "draw_figure")["id"].(float64)))
			}
		}
		shown := func(a *copilot.ActionView) string {
			var b strings.Builder
			for _, f := range a.Fields {
				b.WriteString(f.Label + ": " + f.Value + "\n")
			}
			return b.String()
		}

		// Nobody named a folder: the model's own choice is set aside.
		tr := al.ask(chat, "Make something on heart murmurs and keep it for me")
		chat = tr.chat()
		card := proposal(t, tr)
		if got := shown(card); !strings.Contains(got, "/Copilot") || strings.Contains(got, "/Intern Year") {
			t.Fatalf("%s: the card does not show the Copilot folder:\n%s", c.tool, got)
		}
		if exists("/Copilot/" + c.file) {
			t.Fatalf("%s: written before the yes", c.tool)
		}
		if got := decided(t, al.decide(chat, card, true)); got.State != "done" {
			t.Fatalf("%s: confirmed: %+v", c.tool, got)
		}
		if !exists("/Copilot/"+c.file) || exists("/Intern Year/"+c.file) {
			t.Fatalf("%s: not saved in the Copilot folder", c.tool)
		}
		if res := e.toolResults(chat); !strings.Contains(res, "Saved in Copilot") || !strings.Contains(res, "; name a folder to save elsewhere.") ||
			!strings.Contains(res, "Not in /Intern Year: the person did not name that folder in this chat.") {
			t.Fatalf("%s: the result does not say where it went: %s", c.tool, res)
		}

		// Named by the person, in their own words: used.
		tr = al.ask(chat, "Now put one in my intern year folder")
		card = proposal(t, tr)
		if got := shown(card); !strings.Contains(got, "/Intern Year") {
			t.Fatalf("%s: the card does not show the named folder:\n%s", c.tool, got)
		}
		if got := decided(t, al.decide(chat, card, true)); got.State != "done" {
			t.Fatalf("%s: confirmed in the named folder: %+v", c.tool, got)
		}
		if !exists("/Intern Year/" + c.file) {
			t.Fatalf("%s: not saved in the named folder", c.tool)
		}
	}
}

// TestCopilotFolderIsThereAndKept (Maintainer, 2026-12-10: "default is
// Copilot; the folder is auto created and undeletable; I can tell it
// where to store files"): a person who opens the Copilot has the folder
// without having asked for anything; it cannot be deleted, renamed or
// moved through Files' endpoints, WebDAV or the sync API (403
// kept_folder, the same answer as Notes' default folder); what is in it
// moves in and out and is deleted freely; and a save with no folder
// named lands in it. (A folder named in the message is used:
// TestCopilotSavesOnlyToANamedFolder.)
func TestCopilotFolderIsThereAndKept(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	const folder, says = "/Copilot", "This is the Copilot's folder"
	if _, err := e.app.Files.Stat(ctx, fu, folder); err == nil {
		t.Fatal("the folder was there before the Copilot was ever opened")
	}
	// Opening the Copilot (its chats) makes it, once: again changes nothing.
	must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	first, err := e.app.Files.Stat(ctx, fu, folder)
	if err != nil || !first.IsDir {
		t.Fatalf("opening the Copilot did not make its folder: %+v %v", first, err)
	}
	must(t, al.do("GET", "/api/v1/copilot/chats", nil), 200)
	if again, err := e.app.Files.Stat(ctx, fu, folder); err != nil || again.ID != first.ID {
		t.Fatalf("opened again: %+v %v", again, err)
	}

	kept := func(r resp, what string) {
		t.Helper()
		if r.status != 403 || r.code() != "kept_folder" || !strings.Contains(r.body["message"].(string), says) {
			t.Errorf("%s: %d %s, want 403 kept_folder saying %q", what, r.status, r.raw, says)
		}
	}
	move := func(from, to string, overwrite bool) resp {
		return al.do("POST", "/api/v1/files/move", map[string]any{"from": from, "to": to, "overwrite": overwrite})
	}
	// Files' endpoints (the web and the native apps).
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Archive"}), 201)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Spare"}), 201)
	kept(al.do("DELETE", "/api/v1/files?path="+q(folder), nil), "delete")
	kept(move(folder, "/Assistant", false), "rename")
	kept(move(folder, "/Archive/Copilot", false), "move")
	kept(move("/Spare", folder, true), "a move over it")
	kept(al.do("POST", "/api/v1/files/copy", map[string]any{"from": "/Spare", "to": folder, "overwrite": true}), "a copy over it")

	// What is in it is free: in, out, renamed, deleted; so are other
	// folders, and a folder named Copilot anywhere but the top.
	upload(t, al, folder+"/note.md", "# Note")
	must(t, move(folder+"/note.md", "/Archive/note.md", false), 200)
	must(t, move("/Archive/note.md", folder+"/note.md", false), 200)
	must(t, move(folder+"/note.md", folder+"/kept.md", false), 200)
	must(t, al.do("DELETE", "/api/v1/files?path="+q(folder+"/kept.md"), nil), 204)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": folder + "/Sub"}), 201)
	must(t, al.do("DELETE", "/api/v1/files?path="+q(folder+"/Sub"), nil), 204)
	must(t, al.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Archive/Copilot"}), 201)
	must(t, al.do("DELETE", "/api/v1/files?path="+q("/Archive/Copilot"), nil), 204)

	// WebDAV, as a sync device's token opens it.
	dev := connectDevice(t, e.env, al, "Laptop")
	dav := func(method, p string, h map[string]string) resp {
		t.Helper()
		return dev.raw(method, "/remote.php/dav/files/alice"+p, nil, h)
	}
	to := func(p string, overwrite string) map[string]string {
		return map[string]string{"Destination": e.base + "/remote.php/dav/files/alice" + p, "Overwrite": overwrite}
	}
	must(t, dav("DELETE", folder, nil), 403)
	must(t, dav("MOVE", folder, to("/Assistant", "F")), 403)
	must(t, dav("MOVE", "/Spare", to(folder, "T")), 403)
	if r := dav("DELETE", folder, nil); !strings.Contains(string(r.raw), "folder: it cannot be deleted, moved or renamed") {
		t.Errorf("WebDAV's refusal does not say why: %s", r.raw)
	}

	// The sync API, by id.
	tree := must(t, dev.do("GET", "/api/v1/sync/tree?mount=home", nil), 200)
	cursor := tree.body["cursor"].(string)
	id := itoa(first.ID)
	kept(dev.raw("DELETE", "/api/v1/sync/files/"+id, nil, map[string]string{"X-Hearth-If-Unchanged-Since": cursor}), "sync delete")
	entry := must(t, dev.do("GET", "/api/v1/sync/files/"+id, nil), 200).body["entry"].(map[string]any)
	kept(dev.do("POST", "/api/v1/sync/files/"+id+"/move", map[string]any{"parent": entry["parent"], "name": "Assistant", "ifSeq": entry["seq"]}), "sync rename")

	// Still there, the same folder; and a save with no folder named
	// lands in it.
	if now, err := e.app.Files.Stat(ctx, fu, folder); err != nil || now.ID != first.ID {
		t.Fatalf("the folder after all that: %+v %v", now, err)
	}
	e.llm.Script = obedient(llmtest.Call{Name: "create_file", Args: map[string]any{"path": "/Plan.md", "content": "# Plan"}})
	tr := al.ask(0, "Write me a plan for the week")
	al.decide(tr.chat(), proposal(t, tr), true)
	if _, err := e.app.Files.Stat(ctx, fu, folder+"/Plan.md"); err != nil {
		t.Fatalf("the default is not the Copilot folder: %v", err)
	}
	// The person's own Save as under an answer, with no folder chosen:
	// the Copilot folder too, and the answer says where.
	run := tr.of("run")[0].Run.ID
	r := must(t, al.do("POST", "/api/v1/copilot/chats/"+itoa(tr.chat())+"/runs/"+itoa(run)+"/save", copilot.SaveAs{Format: "md", Name: "Week"}), 201)
	if r.body["path"] != folder+"/Week.md" {
		t.Fatalf("Save as went to %v", r.body["path"])
	}

	// A person who keeps the Copilot out of their files gets no folder
	// on opening it; switching Files on makes it.
	bo, boID := e.person("bob")
	bu := files.User{ID: boID, Username: "bob"}
	uses(t, bo, map[string]any{"files": false})
	must(t, bo.do("GET", "/api/v1/copilot/chats", nil), 200)
	if _, err := e.app.Files.Stat(ctx, bu, folder); err == nil {
		t.Fatal("a folder was made for a person who keeps the Copilot out of their files")
	}
	uses(t, bo, map[string]any{"files": true})
	if n, err := e.app.Files.Stat(ctx, bu, folder); err != nil || !n.IsDir {
		t.Fatalf("switching Files on did not make the folder: %v", err)
	}

	// Only a folder is kept: a file that bears the name is anyone's to
	// rename and delete.
	ca, _ := e.person("carol")
	upload(t, ca, "/Copilot", "a file of that name")
	must(t, ca.do("POST", "/api/v1/files/move", map[string]any{"from": "/Copilot", "to": "/Copilot.txt"}), 200)
	upload(t, ca, "/Copilot", "again")
	must(t, ca.do("DELETE", "/api/v1/files?path="+q("/Copilot"), nil), 204)
}
