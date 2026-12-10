package copilot

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/documents"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
)

// Answers as documents: a tool that works on the chat itself
// (save_answer, write_document without its own text) reads the last
// answer through turnChat, and the web's "Save as" on an answer saves
// that run's answer through SaveAnswer. Both read the branch the turn
// reads anyway (CopilotPath) and the chat's numbered sources, and the
// text is the answer as stored, never retold by the model.

// turnChat is the tool.Chat of one turn: the run being answered and the
// chat's sources.
type turnChat struct {
	s     *Service
	run   int64
	cites *citations
}

// Answer is the last answer before the question this run answers.
func (t turnChat) Answer(ctx context.Context) (tool.Answer, bool, error) {
	rows, err := t.s.q.CopilotPath(ctx, t.run)
	if err != nil {
		return tool.Answer{}, false, err
	}
	text := answerText(rows, func(depth int32) bool { return depth > 0 })
	if text == "" {
		return tool.Answer{}, false, nil
	}
	return tool.Answer{Text: text, Sources: t.cites.cited(text)}, true, nil
}

// answerText is the text of the last assistant message with words among
// the rows whose depth is taken (a run's answer is its last words). A
// message that also called tools is working, not an answer ("I'll read
// the file first"), and is passed over.
func answerText(rows []store.CopilotPathRow, take func(depth int32) bool) string {
	for _, r := range slices.Backward(rows) {
		if r.Role == "assistant" && r.Content != "" && take(r.Depth) && len(callsOf(r.ToolCalls)) == 0 {
			return r.Content
		}
	}
	return ""
}

// citeRef is a source number in an answer's text: [3], or each of
// [1, 4].
var citeRef = regexp.MustCompile(`\[(\d+(?:\s*,\s*\d+)*)\]`)
var citeNum = regexp.MustCompile(`\d+`)

// cited are the chat's sources a text cites, in number order.
func (r *citations) cited(text string) []tool.Cited {
	want := map[int]bool{}
	for _, m := range citeRef.FindAllStringSubmatch(text, -1) {
		for _, n := range citeNum.FindAllString(m[1], -1) {
			if i, err := strconv.Atoi(n); err == nil {
				want[i] = true
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []tool.Cited
	for _, s := range r.list {
		if want[s.N] {
			out = append(out, tool.Cited{N: s.N, Title: s.Title, Link: s.Link, Detail: s.Detail})
		}
	}
	return out
}

// ErrNoAnswer: the run has no answer to save (it failed, or was stopped
// before a word).
var ErrNoAnswer = fault.Invalid("no_answer", "This turn has no answer to save")

// SaveAs is the web's "Save as" on an answer: the format (md, pdf, docx,
// xlsx, pptx), the folder and the name (both optional).
type SaveAs struct {
	Format string `json:"format" enum:"md,pdf,docx,xlsx,pptx"`
	Folder string `json:"folder,omitempty" maxLength:"4096"`
	Name   string `json:"name,omitempty" maxLength:"200"`
}

// SaveAnswer saves a run's answer, with the sources it cites, as a file
// of the person's (internal/copilot/tools/documents does the writing).
// The chat must be theirs and the run in it.
func (s *Service) SaveAnswer(ctx context.Context, p Person, chatID, runID int64, in SaveAs) (files.Node, error) {
	if s.docs.Files == nil {
		return files.Node{}, ErrOff
	}
	if _, err := s.chatOf(ctx, p.ID, chatID); err != nil {
		return files.Node{}, err
	}
	run, err := s.q.GetCopilotRun(ctx, runID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && run.ChatID != chatID {
		return files.Node{}, fault.NotFound
	}
	if err != nil {
		return files.Node{}, err
	}
	rows, err := s.q.CopilotPath(ctx, runID)
	if err != nil {
		return files.Node{}, err
	}
	text := answerText(rows, func(depth int32) bool { return depth == 0 })
	if text == "" {
		return files.Node{}, ErrNoAnswer
	}
	cites, err := s.loadCitations(ctx, chatID, nil)
	if err != nil {
		return files.Node{}, err
	}
	md := documents.Compose(tool.Answer{Text: text, Sources: cites.cited(text)}, s.docs.Origin)
	// With no folder chosen: the Copilot folder, as everything it makes.
	folder, err := s.saveFolder(ctx, p, in.Folder)
	if err != nil {
		return files.Node{}, err
	}
	n, err := documents.Write(ctx, s.docs, p.Files, in.Format, folder, in.Name, documents.Title(text, in.Name), md)
	if f, ok := fault.As(err); ok && f.Code == "bad_arguments" {
		// The tools' refusals read to a person as they are.
		return n, fault.Invalid("cannot_save", f.Message)
	}
	return n, err
}
