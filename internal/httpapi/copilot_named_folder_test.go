package httpapi_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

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
}
