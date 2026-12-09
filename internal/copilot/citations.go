package copilot

import (
	"context"
	"strings"
	"sync"

	"hearth/internal/db/store"
)

// ChatSource is something an answer can cite: a file, a message, an event.
type ChatSource struct {
	N    int    `json:"n"`
	Kind string `json:"kind" enum:"file,folder,mail,event,contact,task,page,item,board,card,web,paper"`
	// Title is its name as shown.
	Title string `json:"title"`
	// Link is where it opens in Hearth's web app.
	Link string `json:"link"`
	// Detail is a short line under the title (where, when).
	Detail string `json:"detail,omitempty"`
	// Show is where the item lies in its app, when that differs from
	// where Link opens it: a cited file or folder (a book's page, an
	// attachment) in its folder in Files, selected (/files/id/<id>).
	// Empty for the rest, whose Link already opens the item in its app.
	Show string `json:"show,omitempty"`
	ref  string
}

// newSource is a source as the web app is given it, Show worked out from
// its kind and ref; nothing is stored for Show, so sources numbered
// before it existed have it too.
func newSource(n int, kind, ref, title, link, detail string) ChatSource {
	return ChatSource{N: n, Kind: kind, Title: title, Link: link, Detail: detail, Show: showOf(kind, ref), ref: ref}
}

// showOf is Files' address of a cited file or folder: the refs of kind
// file and folder start with the entry's id ("123", a book's page
// "123#p4", a chapter "123#c2"). Files resolves the id in the viewer's
// own tree (their files, a team folder, a share placed among them), so
// the link holds wherever the file is reached from.
func showOf(kind, ref string) string {
	if kind != "file" && kind != "folder" {
		return ""
	}
	id, _, _ := strings.Cut(ref, "#")
	if id == "" || strings.Trim(id, "0123456789") != "" {
		return ""
	}
	return "/files/id/" + id
}

// citations numbers a chat's sources from one sequence, as another app's
// citation registry does (agent/citation): the number the model
// writes ("[3]") must keep meaning the same source for as long as text
// citing it exists, so a source keeps its first number for the whole
// chat, and tools running side by side draw from the same sequence.
// Only one turn of a chat runs at a time (copilot_chats.busy_until), so
// the citations of a turn are the only writer. It is the tool.Sources
// every tool call is handed.
type citations struct {
	mu     sync.Mutex
	chatID int64
	q      *store.Queries
	byKey  map[[2]string]*ChatSource
	list   []*ChatSource
	// emit tells the stream of a newly numbered source.
	emit func(ChatSource)
}

// loadCitations reads a chat's sources.
func (s *Service) loadCitations(ctx context.Context, chatID int64, emit func(ChatSource)) (*citations, error) {
	rows, err := s.q.ListCopilotSources(ctx, chatID)
	if err != nil {
		return nil, err
	}
	r := &citations{chatID: chatID, q: s.q, byKey: map[[2]string]*ChatSource{}, emit: emit}
	for _, row := range rows {
		v := newSource(int(row.N), row.Kind, row.Ref, row.Title, row.Link, row.Detail)
		src := &v
		r.byKey[[2]string{row.Kind, row.Ref}] = src
		r.list = append(r.list, src)
	}
	return r, nil
}

// Number gives a source its number (the one it already has, or the next)
// and stores it. ref identifies it within its kind.
func (r *citations) Number(ctx context.Context, kind, ref, title, link, detail string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := [2]string{kind, ref}
	if s, ok := r.byKey[key]; ok {
		return s.N, nil
	}
	v := newSource(len(r.list)+1, kind, ref, title, link, detail)
	s := &v
	if err := r.q.AddCopilotSource(ctx, store.AddCopilotSourceParams{ChatID: r.chatID, N: int32(s.N), Kind: kind, Ref: ref,
		Title: title, Link: link, Detail: detail}); err != nil {
		return 0, err
	}
	r.byKey[key] = s
	r.list = append(r.list, s)
	if r.emit != nil {
		r.emit(*s)
	}
	return s.N, nil
}

// numberOf is a source's number (0: not numbered in this chat).
func (r *citations) numberOf(kind, ref string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.byKey[[2]string{kind, ref}]; ok {
		return s.N
	}
	return 0
}

// refsWith are the refs of the chat's sources of one kind numbered with
// one detail (the books that were open beside the panel: "open").
func (r *citations) refsWith(kind, detail string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.list {
		if s.Kind == kind && s.Detail == detail {
			out = append(out, s.ref)
		}
	}
	return out
}

// refsOf are the refs of the chat's sources of one kind (the addresses
// of its web sources).
func (r *citations) refsOf(kind string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.list {
		if s.Kind == kind {
			out = append(out, s.ref)
		}
	}
	return out
}
