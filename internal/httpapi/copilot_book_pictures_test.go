package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"hearth/internal/llm/llmtest"
	"hearth/internal/testpdf"
)

// TestCopilotBookPictures: the pictures embedded in the pages read_pages
// returns go to a model that sees pictures beside the pages' text, with
// no tool or model call of their own: each named under its page with
// the caption next to it, and passed after the step's results as a
// picture part headed with its page, file and caption (the margin logo,
// too small, and a chart drawn with vector shapes give none). They are
// drawn once per version of the file and page: read again, the pages
// are faster, and the pictures are stored with the result as references
// only. A later turn names them in words. A model that does not see
// pictures gets the text alone and nothing is drawn; someone else gets
// nothing, and neither does the Copilot once the person keeps it out of
// their files, though the pages' pictures are kept by then.
func TestCopilotBookPictures(t *testing.T) {
	e := newCopilotEnv(t)
	ctx := context.Background()
	dan, _ := e.person("dan")
	eve, _ := e.person("eve")
	must(t, dan.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Books"}), 201)
	pdfID := upload(t, dan, "/Books/Rivers.pdf", string(testpdf.Illustrated()))
	warmPDF(t, dan, "/Books/Rivers.pdf")
	read := map[string]any{"path": "/Books/Rivers.pdf", "from": 1, "to": 6}

	// A model that does not see pictures: the text alone.
	_, got := e.toolTurn(dan, 0, "read_pages", read)
	if strings.Contains(got, "Picture 1") {
		t.Fatalf("pictures for a model that does not see them:\n%s", got)
	}
	var stored int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM copilot_messages WHERE page_pictures <> '{}'`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("stored pictures without sight: %d %v", stored, err)
	}

	// A model that sees them.
	must(t, dan.do("PUT", "/api/v1/me/copilot", map[string]string{"model": "standin-large"}), 200)
	t0 := time.Now()
	tr, got := e.toolTurn(dan, 0, "read_pages", read)
	first := time.Since(t0)
	chat := tr.chat()
	for _, want := range []string{
		"(Picture 1 on page 1, captioned Figure 1-1 The river delta at dawn, seen from the north bank.: shown after these results)",
		"(Picture 1 on page 6, captioned Fig. 6 A heron in the reeds.: shown after these results)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("read_pages with pictures, no %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "(Picture ") != 2 {
		t.Fatalf("pictures where there are none:\n%s", got)
	}
	reqs := e.llm.Requests()
	last := reqs[len(reqs)-1].Messages
	pics := last[len(last)-1]
	if pics.Role != "user" || !strings.HasPrefix(pics.Text(), llmtest.ToolPictures) || len(pics.Pictures()) != 2 || last[len(last)-2].Role != "tool" {
		t.Fatalf("the pictures message: %s %q, %d pictures", pics.Role, pics.Text(), len(pics.Pictures()))
	}
	for _, want := range []string{"Picture 1 on page 1 of Rivers.pdf, captioned Figure 1-1 The river delta at dawn", "Picture 1 on page 6 of Rivers.pdf, captioned Fig. 6 A heron"} {
		if !strings.Contains(pics.Text(), want) {
			t.Fatalf("the pictures' headings lack %q: %q", want, pics.Text())
		}
	}
	for _, p := range pics.Pictures() {
		if !strings.HasPrefix(p, "data:image/jpeg;base64,") {
			t.Fatalf("a picture went as %.40s", p)
		}
	}
	if !strings.Contains(tr.text(), "I see 2 picture(s)") {
		t.Fatalf("the answer: %s", tr.text())
	}
	noAddresses(t, e)
	var refs []string
	if err := e.app.Pool.QueryRow(ctx, `SELECT page_pictures FROM copilot_messages WHERE chat_id = $1 AND role = 'tool' ORDER BY id DESC LIMIT 1`, chat).Scan(&refs); err != nil ||
		strings.Join(refs, " ") != fmt.Sprintf("%d:1:1 %d:6:1", pdfID, pdfID) {
		t.Fatalf("stored references %v %v", refs, err)
	}

	// Read again: from what was kept.
	t0 = time.Now()
	_, again := e.toolTurn(dan, chat, "read_pages", read)
	second := time.Since(t0)
	t.Logf("read_pages of 6 pages with 2 pictures, as a whole turn: %v the first time, %v again (kept)", first.Round(time.Millisecond), second.Round(time.Millisecond))
	if strings.Count(again, "(Picture 1 on page 1, captioned Figure 1-1") != 2 {
		t.Fatalf("read again:\n%s", again)
	}

	// A later turn: not sent again, named in words.
	dan.ask(chat, "Thanks")
	reqs = e.llm.Requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		if len(m.Pictures()) > 0 {
			t.Fatal("an earlier turn's page pictures were sent again")
		}
	}
	if !strings.Contains(fmt.Sprint(reqs[len(reqs)-1].Messages), "The pictures of these pages are not shown to you now") {
		t.Fatal("the earlier pictures are not named")
	}

	// Eve's read of Dan's book: not found, nothing shown.
	must(t, eve.do("PUT", "/api/v1/me/copilot", map[string]string{"model": "standin-large"}), 200)
	if _, got := e.toolTurn(eve, 0, "read_pages", read); strings.Contains(got, "Picture 1") {
		t.Fatalf("eve: %s", got)
	}

	// Files off: the pages and their kept pictures are not read, in a new
	// chat or in the one that read them before, and no picture is sent.
	uses(t, dan, map[string]any{"files": false, "model": "standin-large"})
	e.refusedFor(dan, "read_pages", read, filesKept, "Picture 1", "river delta")
	// (That chat's results so far name each picture twice: two reads.)
	if _, got := e.toolTurn(dan, chat, "read_pages", read); !strings.Contains(got, filesKept) || strings.Count(got, "(Picture 1 on page 6") != 2 {
		t.Fatalf("files off, the chat that read the book before:\n%s", got)
	}
	reqs = e.llm.Requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		if len(m.Pictures()) > 0 {
			t.Fatal("a page's picture was sent with Files off")
		}
	}
}
