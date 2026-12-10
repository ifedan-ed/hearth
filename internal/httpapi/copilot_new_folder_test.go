package httpapi_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"hearth/internal/files"
	"hearth/internal/llm/llmtest"
)

// TestCopilotNewFolders (Maintainer, 2026-12-10: asked to put flash cards in a
// new subfolder, /Intern Year/Flashcards, the Copilot said it had no tool
// to make a folder and that a file in a missing folder is refused):
//
//   - create_file into a missing folder the person named is one card that
//     says "New folder", and the one Confirm makes the folder and the
//     file; nothing before it;
//   - a missing folder the person did not name means the Copilot folder
//     (the named-folder rule), and one under a missing folder they did not
//     name is refused (a card tool) or goes to the Copilot folder
//     (make_page); no folder is made, whatever list of folders the model
//     slips into its arguments;
//   - create_folder is a card of its own, with the folders above it it
//     makes too;
//   - move_files into a new folder the person named: one card, one yes.
func TestCopilotNewFolders(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	al, alID := e.person("alice")
	fu := files.User{ID: alID, Username: "alice"}
	if _, err := e.app.Files.Mkdir(ctx, fu, "/Intern Year"); err != nil {
		t.Fatal(err)
	}
	exists := func(p string) bool {
		_, err := e.app.Files.Stat(ctx, fu, p)
		return err == nil
	}
	create := func(p string, extra map[string]any) llmtest.Call {
		args := map[string]any{"path": p, "content": "# Cards\n\nS1: closure of the AV valves."}
		for k, v := range extra {
			args[k] = v
		}
		return llmtest.Call{Name: "create_file", Args: args}
	}

	// Named: one card, one yes, the folder and the file.
	e.llm.Script = obedient(create("/Intern Year/Flashcards/Heart sounds.md", nil))
	tr := al.ask(0, "Make flash cards on heart sounds and put them in a new subfolder, /Intern Year/Flashcards")
	card := proposal(t, tr)
	if field(card, "New folder") != "/Intern Year/Flashcards" || field(card, "Folder") != "/Intern Year/Flashcards" || field(card, "Name") != "Heart sounds.md" {
		t.Fatalf("the card: %+v", card.Fields)
	}
	if exists("/Intern Year/Flashcards") {
		t.Fatal("the folder was made before the yes")
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" || got.Link != "/files/all/Intern%20Year/Flashcards/Heart%20sounds.md" {
		t.Fatalf("confirmed: %+v", got)
	}
	if !exists("/Intern Year/Flashcards/Heart sounds.md") {
		t.Fatal("the file is not in the new folder")
	}
	if res := e.toolResults(tr.chat()); !strings.Contains(res, "Made the folder /Intern Year/Flashcards. Done: created") {
		t.Fatalf("the result does not say the folder was made: %s", res)
	}

	// Two missing folders, both named: both made by the one yes.
	e.llm.Script = obedient(create("/Rotations/Cardiology/Murmurs.md", nil))
	tr = al.ask(0, "Write murmur notes into Rotations/Cardiology, a new folder")
	card = proposal(t, tr)
	if field(card, "New folders") != "/Rotations\n/Rotations/Cardiology" {
		t.Fatalf("the card: %+v", card.Fields)
	}
	al.decide(tr.chat(), card, true)
	if !exists("/Rotations/Cardiology/Murmurs.md") {
		t.Fatal("not written into the two new folders")
	}

	// Not named: the Copilot folder (the named-folder rule), with no new
	// folder on the card, even with the model's own list of folders to
	// make in its arguments; confirmed, nothing else is made.
	for _, extra := range []map[string]any{nil, {"new_folders": []any{"/Revision"}}} {
		e.llm.Script = obedient(create("/Revision/Heart.md", extra))
		tr = al.ask(0, "Make flash cards on heart sounds")
		card = proposal(t, tr)
		if field(card, "Folder") != "/Copilot" || field(card, "New folder") != "" {
			t.Fatalf("an unnamed folder: %+v", card.Fields)
		}
		al.decide(tr.chat(), card, true)
	}
	// The leaf named, a missing folder above it not: refused.
	e.llm.Script = obedient(create("/Somewhere/Flashcards/Heart.md", nil))
	if tr = al.ask(0, "Make flash cards on heart sounds; Flashcards is fine as a name"); len(tr.of("action")) != 0 {
		t.Fatalf("a folder nobody named was proposed: %s", tr.raw)
	}
	if exists("/Revision") || exists("/Somewhere") {
		t.Fatal("a folder nobody named was made")
	}

	// make_page (saved at once): a named new folder is made; one not
	// named, or under a folder not named, goes to the Copilot folder.
	page := func(title, folder string) llmtest.Call {
		return llmtest.Call{Name: "make_page", Args: map[string]any{"title": title, "html": llmtest.QuizPage, "folder": folder}}
	}
	e.llm.Script = obedient(page("Valve quiz", "/Intern Year/Quizzes"))
	tr = al.ask(0, "Make a quiz page on valves in a new folder Intern Year/Quizzes")
	if v := stepView(t, tr, "make_page"); v["path"] != "/Intern Year/Quizzes/Valve quiz.html" {
		t.Fatalf("saved at %v", v["path"])
	}
	if res := e.toolResults(tr.chat()); !strings.Contains(res, "Made the folder /Intern Year/Quizzes. Saved as /Intern Year/Quizzes/Valve quiz.html.") {
		t.Fatalf("the result: %s", res)
	}
	for _, c := range []struct{ ask, folder string }{
		{"Make a quiz page on murmurs", "/Murmur quizzes"},
		{"Make a quiz page on murmurs for my Quizzes", "/Elsewhere/Quizzes"},
	} {
		e.llm.Script = obedient(page("Murmur quiz", c.folder))
		tr = al.ask(0, c.ask)
		v := stepView(t, tr, "make_page")
		if p, _ := v["path"].(string); !strings.HasPrefix(p, "/Copilot/Murmur quiz") {
			t.Fatalf("%s: saved at %v", c.folder, v["path"])
		}
		if res := e.toolResults(tr.chat()); !strings.Contains(res, "Not in "+c.folder+":") {
			t.Fatalf("%s: the result does not say why: %s", c.folder, res)
		}
	}
	if exists("/Murmur quizzes") || exists("/Elsewhere") {
		t.Fatal("a folder nobody named was made by make_page")
	}

	// create_folder: its own card, the missing folders above it listed.
	e.llm.Script = obedient(llmtest.Call{Name: "create_folder", Args: map[string]any{"path": "/Teaching/2026/Spring"}})
	tr = al.ask(0, "Make a new folder for spring teaching")
	card = proposal(t, tr)
	if card.Tool != "create_folder" || field(card, "In") != "/Teaching/2026" || field(card, "Name") != "Spring" || field(card, "Also made") != "/Teaching\n/Teaching/2026" {
		t.Fatalf("the card: %s %+v", card.Tool, card.Fields)
	}
	if exists("/Teaching") {
		t.Fatal("made before the yes")
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" || got.Link != "/files/all/Teaching/2026/Spring" || !exists("/Teaching/2026/Spring") {
		t.Fatalf("confirmed: %+v", got)
	}
	e.llm.Script = obedient(llmtest.Call{Name: "create_folder", Args: map[string]any{"path": "/Intern Year"}})
	if tr = al.ask(0, "Make a new folder Intern Year"); len(tr.of("action")) != 0 {
		t.Fatalf("a folder that is there was proposed: %s", tr.raw)
	}

	// Moving existing files into a new folder: one card, one yes.
	for _, name := range []string{"/S1.md", "/S2.md"} {
		data := []byte("# " + name)
		if _, _, err := e.app.Files.Write(ctx, fu, name, bytes.NewReader(data), int64(len(data)), files.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	e.llm.Script = obedient(llmtest.Call{Name: "move_files", Args: map[string]any{"paths": []any{"/S1.md", "/S2.md"}, "to": "/Heart sounds"}})
	tr = al.ask(0, "Move S1 and S2 into a new folder, Heart sounds")
	card = proposal(t, tr)
	if card.Tool != "move_files" || field(card, "New folder") != "/Heart sounds" || field(card, "To the folder") != "/Heart sounds" {
		t.Fatalf("the card: %s %+v", card.Tool, card.Fields)
	}
	if got := decided(t, al.decide(tr.chat(), card, true)); got.State != "done" || !exists("/Heart sounds/S1.md") || !exists("/Heart sounds/S2.md") || exists("/S1.md") {
		t.Fatalf("moved: %+v", got)
	}
}
