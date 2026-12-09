package copilot

import (
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"

	"hearth/internal/copilot/tool"
	"hearth/internal/copilot/tools/pagepics"
	"hearth/internal/db/store"
	"hearth/internal/llm"
)

// historian turns the branch being answered (CopilotPath's rows) into
// the conversation the model reads, with what was attached to each
// question: documents as their text, pictures as pictures to a model that
// sees them; and the pictures the current turn's tools showed the model
// (view_picture), as a user message after the step's results. One
// historian serves one turn, so attachments and pictures are read once
// however many model calls the turn makes.
type historian struct {
	s *Service
	// p is the person, for what they attached to their questions
	// themselves (read whatever their switches say: they handed it
	// over); as is the person the switches leave (keepOut), for what the
	// Copilot's own tools looked at.
	p  Person
	as Person
	// model answers the turn; vision says whether it sees pictures, once
	// known (known: the send asked the proxy already, or seeing asked it
	// when the branch first had a picture to send; a plain question asks
	// nothing).
	model  string
	vision bool
	known  bool
	// atts are the attachments of the branch's questions, by question,
	// once read; pics the pictures' data: addresses, by attachment.
	atts map[int64][]store.CopilotAttachment
	pics map[int64]string
	// shown are the files tools showed as pictures, by file id, once
	// read: their data: address ("" when no longer readable) and name.
	shown map[int64]shownPicture
	// pages are the pictures on PDF pages tools showed, by reference
	// (tool.PagePicture.Ref), once read.
	pages map[string]pagePicture
	// results is the size of the current turn's tool results as the last
	// history sent them (characters, after shortening): the loop's
	// context budget (wrapup.go).
	results int
}

// shownPicture is a file a tool showed the model, as read for this turn
// (tried: its preview was asked for, so an empty url means unreadable).
type shownPicture struct {
	url, name string
	tried     bool
}

// pagePicture is a picture on a PDF page a tool showed the model, as read
// for this turn: its data: address ("" when no longer readable) and its
// heading.
type pagePicture struct{ url, label string }

// seeing says whether the turn's model sees pictures, asking the proxy's
// kept model list the first time it matters (never on a plain question).
func (h *historian) seeing(ctx context.Context) bool {
	if !h.known {
		h.known = true
		v, err := h.s.llm.Vision(ctx, h.model)
		if err != nil {
			h.s.log.WarnContext(ctx, "copilot: whether the model sees pictures", "err", err)
		}
		h.vision = v
	}
	return h.vision
}

// history is the stored branch as the model reads it. Earlier turns' tool
// results are shortened and their reasoning dropped (the model already
// answered from them); the current turn's are shortened too, oldest
// first, once they pass freshBudget (shorten); a call whose result is
// missing (a turn that broke off) gets one saying so, as the API requires
// an answer to every call, and one the stop cut short says to call it
// again. An answer the run is to go on from (a wrap-up, one cut off) is
// followed by the instruction to go on (goOn), when the run goes on.
// When the whole is too long, earlier turns' attached documents are
// shortened first, then the oldest turns go; the question being answered
// is always sent whole. attached: some question carries files (the
// instructions then say how to treat them).
func (h *historian) history(ctx context.Context, rows []store.CopilotPathRow, cites *citations) ([]llm.Message, bool, error) {
	if err := h.load(ctx, rows); err != nil {
		return nil, false, err
	}
	lastUser := -1
	for i, r := range rows {
		if r.Role == "user" {
			lastUser = i
		}
	}
	answered := map[string]bool{}
	for _, r := range rows {
		if r.Role == "tool" {
			answered[r.ToolCallID] = true
		}
	}
	short, calls := shorten(rows, lastUser)
	h.results = 0
	sent := h.picturesSent()
	toolPics, err := h.toolPictures(ctx, rows, lastUser)
	if err != nil {
		return nil, false, err
	}
	pagePics := h.pagePictures(ctx, rows, lastUser)
	var out []llm.Message
	// waiting are the pictures of the step whose results are being
	// written (files, and pictures on PDF pages); they follow those
	// results as one user message.
	var waiting []int64
	var waitingPages []string
	flush := func() {
		if len(waiting) > 0 || len(waitingPages) > 0 {
			out = append(out, h.picturesMessage(waiting, waitingPages, cites))
			waiting, waitingPages = nil, nil
		}
	}
	// docs are the documents' text of each earlier question, by its place
	// in out, so they can be shortened when the history is too long.
	type docAt struct {
		at          int
		text, short string
	}
	var docs []docAt
	var turns []int // where each question starts in out
	attached := false
	for i, r := range rows {
		current := i >= lastUser
		if r.Role != "tool" {
			flush()
		}
		switch r.Role {
		case "user":
			turns = append(turns, len(out))
			m := llm.Message{Role: llm.RoleUser, Content: r.Content}
			if as := h.atts[r.ID]; len(as) > 0 {
				attached = true
				doc, short := h.documents(as, cites)
				pics, named := h.pictures(as, sent, cites)
				if !current && doc != "" {
					docs = append(docs, docAt{at: len(out), text: r.Content + doc + named, short: r.Content + short + named})
				}
				if len(pics) > 0 {
					m.Content = ""
					m.Parts = append([]llm.Part{{Kind: llm.PartText, Text: r.Content + doc + named}}, pics...)
				} else {
					m.Content = r.Content + doc + named
				}
			}
			out = append(out, m)
		case "assistant":
			m := llm.Message{Role: llm.RoleAssistant, Content: r.Content}
			for _, c := range callsOf(r.ToolCalls) {
				m.ToolCalls = append(m.ToolCalls, llm.ToolCall(c))
			}
			if current {
				m.Reasoning = r.Reasoning
			}
			out = append(out, m)
			for _, c := range m.ToolCalls {
				if !answered[c.ID] {
					out = append(out, llm.Message{Role: llm.RoleTool, ToolCallID: c.ID, Content: interrupted})
				}
			}
			// The run went on from this answer (or goes on now: it is
			// the last row): the instruction it went on with.
			if g := goOn(r.Note); g != "" && (i == len(rows)-1 || sameRun(rows[i+1].RunID, r.RunID)) {
				out = append(out, llm.Message{Role: llm.RoleUser, Content: g})
			}
		case "tool":
			content := r.Content
			switch {
			case !current:
				content = tool.Clip(content, oldResult)
			case short[i]:
				c := calls[r.ToolCallID]
				content = shortened(content, c.Name, c.Args)
			}
			if current {
				h.results += len(content)
			}
			for _, id := range r.Pictures {
				if toolPics[id] {
					waiting = append(waiting, id)
				} else {
					content += "\n(" + h.shown[id].name + " is not shown to you now; call view_picture again to look at it.)"
				}
			}
			unseen := false
			for _, ref := range r.PagePictures {
				if pagePics[ref] {
					waitingPages = append(waitingPages, ref)
				} else {
					unseen = true
				}
			}
			if unseen {
				content += "\n(The pictures of these pages are not shown to you now; read the pages again to look at them.)"
			}
			out = append(out, llm.Message{Role: llm.RoleTool, ToolCallID: r.ToolCallID, Content: content})
		}
	}
	flush()
	// Results of the interrupted calls were put right after their call;
	// the stored results come later in order, which the API accepts as
	// long as each follows its call before the next assistant message.
	size := func(m llm.Message) int {
		n := len(m.Content) + len(m.Reasoning)
		for _, p := range m.Parts {
			n += len(p.Text)
		}
		return n
	}
	total := 0
	for _, m := range out {
		total += size(m)
	}
	for _, d := range docs {
		if total <= historyBudget {
			break
		}
		m := &out[d.at]
		total -= size(*m)
		if len(m.Parts) > 0 {
			m.Parts[0].Text = d.short
		} else {
			m.Content = d.short
		}
		total += size(*m)
	}
	for len(turns) > 1 && total > historyBudget {
		cut := turns[1] - turns[0]
		for _, m := range out[:cut] {
			total -= size(m)
		}
		out = out[cut:]
		for j := range turns[1:] {
			turns[j+1] -= cut
		}
		turns = turns[1:]
	}
	return out, attached, nil
}

// interrupted is the result of a call that has none stored: the stop
// (the person's, or the connection going away) or a crash cut it short.
const interrupted = "(no result: this step was cut short; call it again if you need it)"

// sameRun says whether two rows' runs are the same run.
func sameRun(a, b *int64) bool { return a != nil && b != nil && *a == *b }

// shorten picks the current turn's tool results (by row index) to send
// shortened: none while their total is within freshBudget; past it the
// oldest, one by one, until it fits, never the newest round's (the
// results the model has not read yet). As results only accumulate, a
// result once shortened stays shortened, so the requests' common
// beginning (the providers' prompt cache) changes only where one was. It
// also returns the turn's calls by id, for the shortened results' line
// on calling again.
func shorten(rows []store.CopilotPathRow, lastUser int) (map[int]bool, map[string]storedCall) {
	if lastUser < 0 {
		return nil, nil
	}
	newest := lastUser // the newest round's results come after this row
	total := 0
	var calls map[string]storedCall
	for i := lastUser + 1; i < len(rows); i++ {
		switch r := rows[i]; r.Role {
		case "assistant":
			if cs := callsOf(r.ToolCalls); len(cs) > 0 {
				newest = i
				if calls == nil {
					calls = map[string]storedCall{}
				}
				for _, c := range cs {
					calls[c.ID] = c
				}
			}
		case "tool":
			total += len(r.Content)
		}
	}
	if total <= freshBudget {
		return nil, calls
	}
	short := map[int]bool{}
	for i := lastUser + 1; i < newest && total > freshBudget; i++ {
		r := rows[i]
		if r.Role != "tool" || len(r.Content) <= shortResult+200 {
			continue
		}
		short[i] = true
		c := calls[r.ToolCallID]
		total -= len(r.Content) - len(shortened(r.Content, c.Name, c.Args))
	}
	return short, calls
}

// shortened is a tool result the model read earlier in this turn, sent
// again in brief: its beginning, and the call that gives the whole.
func shortened(content, name, args string) string {
	if name == "" {
		name = "the same tool"
	}
	return tool.Clip(content, shortResult) + "\n(Shortened: you read this earlier in this answer. For all of it, call " + name +
		" again with " + tool.OneLine(args, 300) + ".)"
}

// load reads the attachments of the branch's questions that have any,
// once per turn, and the pictures that will be sent.
func (h *historian) load(ctx context.Context, rows []store.CopilotPathRow) error {
	var need []int64
	for _, r := range rows {
		if r.Role == "user" && r.Attached > 0 {
			if _, ok := h.atts[r.ID]; !ok {
				need = append(need, r.ID)
			}
		}
	}
	if len(need) == 0 {
		return nil
	}
	if h.atts == nil {
		h.atts, h.pics = map[int64][]store.CopilotAttachment{}, map[int64]string{}
	}
	got, err := h.s.q.ListCopilotAttachments(ctx, need)
	if err != nil {
		return err
	}
	for _, id := range need {
		h.atts[id] = nil
	}
	for _, a := range got {
		h.atts[*a.MessageID] = append(h.atts[*a.MessageID], a)
	}
	hasPicture := false
	for _, a := range got {
		hasPicture = hasPicture || a.Kind == "picture"
	}
	if !hasPicture || !h.seeing(ctx) {
		return nil
	}
	for id := range h.picturesSent() {
		if _, ok := h.pics[id]; ok {
			continue
		}
		var a store.CopilotAttachment
		for _, as := range h.atts {
			for _, x := range as {
				if x.ID == id {
					a = x
				}
			}
		}
		u, err := h.s.pictureURL(ctx, h.p, a.FileID)
		if err != nil {
			// Gone, or held since (a later scan's finding): named in words
			// instead, never sent.
			h.s.log.DebugContext(ctx, "copilot: attached picture not sent", "attachment", id, "err", err)
			u = ""
		}
		h.pics[id] = u
	}
	return nil
}

// picturesSent are the pictures of the branch sent as pictures: the
// newest maxPicturesSent, and none to a model that does not see them.
func (h *historian) picturesSent() map[int64]bool {
	out := map[int64]bool{}
	if !h.known || !h.vision {
		return out
	}
	var all []int64
	for _, as := range h.atts {
		for _, a := range as {
			if a.Kind == "picture" {
				all = append(all, a.ID)
			}
		}
	}
	// Attachment ids grow with time: the largest are the newest.
	for len(out) < maxPicturesSent && len(all) > 0 {
		best := 0
		for i, id := range all {
			if id > all[best] {
				best = i
			}
		}
		out[all[best]] = true
		all = append(all[:best], all[best+1:]...)
	}
	return out
}

// documents are a question's attached documents as text to append to it,
// whole and shortened (for an earlier question in a long history). Each
// is headed with its source number, so the model cites it.
func (h *historian) documents(as []store.CopilotAttachment, cites *citations) (whole, short string) {
	var w, sh strings.Builder
	for _, a := range as {
		n := strconv.Itoa(cites.numberOf("file", idStr(a.FileID)))
		if a.Kind == "book" {
			// A book's description is short: sent whole every time.
			head := "\n\n[" + n + "] Attached book " + a.Name + ":\n" + a.Body
			w.WriteString(head)
			sh.WriteString(head)
			continue
		}
		if a.Kind != "document" {
			continue
		}
		head := "\n\n[" + n + "] Attached document " + a.Name + ":\n"
		w.WriteString(head + a.Body)
		sh.WriteString(head + tool.Clip(a.Body, oldResult) + "\n(shortened: attached earlier in this chat)")
	}
	return w.String(), sh.String()
}

// pictures are a question's attached pictures as picture parts, and in
// words those not sent (to a model that does not see pictures, older
// than the newest few, or no longer readable).
func (h *historian) pictures(as []store.CopilotAttachment, sent map[int64]bool, cites *citations) ([]llm.Part, string) {
	var parts []llm.Part
	var named strings.Builder
	for _, a := range as {
		if a.Kind != "picture" {
			continue
		}
		n := strconv.Itoa(cites.numberOf("file", idStr(a.FileID)))
		if u := h.pics[a.ID]; sent[a.ID] && u != "" {
			parts = append(parts, llm.Part{Kind: llm.PartText, Text: "[" + n + "] Attached picture " + a.Name + ":"}, llm.Part{Kind: llm.PartImage, URL: u})
			continue
		}
		named.WriteString("\n\n[" + n + "] A picture was attached here (" + a.Name + "); it is not shown to you now.")
	}
	return parts, named.String()
}

// toolPictures are the files the current turn's tool results showed the
// model that are sent to it now as pictures: the newest maxPicturesSent,
// to a model that sees pictures, while each can still be read as the
// person (one ByIDs for all, then each file's preview, which Files
// keeps). Earlier turns' are named in words: the model already answered
// from them, and sending every one again would grow each request.
func (h *historian) toolPictures(ctx context.Context, rows []store.CopilotPathRow, lastUser int) (map[int64]bool, error) {
	var all, need []int64
	for i, r := range rows {
		if r.Role != "tool" || len(r.Pictures) == 0 {
			continue
		}
		for _, id := range r.Pictures {
			sp, ok := h.shown[id]
			if (!ok || i > lastUser && !sp.tried) && !slices.Contains(need, id) {
				need = append(need, id)
			}
			if i > lastUser {
				all = append(all, id)
			}
		}
	}
	if len(need) > 0 {
		if h.shown == nil {
			h.shown = map[int64]shownPicture{}
		}
		// As the person the switches leave (as): a picture a tool looked
		// at before Files went off is named in words, not read again.
		nodes, err := h.s.files.ByIDs(ctx, h.as.Files, need)
		if err != nil {
			return nil, err
		}
		for _, id := range need {
			if _, ok := h.shown[id]; !ok {
				h.shown[id] = shownPicture{name: "a picture"}
			}
		}
		see := len(all) > 0 && h.seeing(ctx)
		for _, n := range nodes {
			sp := shownPicture{name: n.Name}
			if see && slices.Contains(all, n.ID) {
				sp.tried = true
				u, err := h.s.pictureURL(ctx, h.as, n.ID)
				if err != nil {
					h.s.log.DebugContext(ctx, "copilot: shown picture not sent", "file", n.ID, "err", err)
				}
				sp.url = u
			}
			h.shown[n.ID] = sp
		}
	}
	if len(all) == 0 {
		// Nothing to send (every plain turn): no map made.
		return nil, nil
	}
	send := map[int64]bool{}
	for i := len(all) - 1; i >= 0 && len(send) < maxPicturesSent; i-- {
		if h.shown[all[i]].url != "" {
			send[all[i]] = true
		}
	}
	return send, nil
}

// picturesMessage is the user message after a step's results that shows
// the model the pictures they named, each headed with its source number
// (the one the tool cited it by); then the pictures on PDF pages, each
// headed with its page, its file and its caption.
func (h *historian) picturesMessage(ids []int64, pages []string, cites *citations) llm.Message {
	parts := []llm.Part{{Kind: llm.PartText, Text: llm.ToolPictures}}
	for _, id := range ids {
		sp := h.shown[id]
		n := strconv.Itoa(cites.numberOf("file", idStr(id)))
		parts = append(parts, llm.Part{Kind: llm.PartText, Text: "[" + n + "] " + sp.name + ":"}, llm.Part{Kind: llm.PartImage, URL: sp.url})
	}
	for _, ref := range pages {
		pp := h.pages[ref]
		parts = append(parts, llm.Part{Kind: llm.PartText, Text: pp.label + ":"}, llm.Part{Kind: llm.PartImage, URL: pp.url})
	}
	return llm.Message{Role: llm.RoleUser, Parts: parts}
}

// pagePictures are the pictures on PDF pages the current turn's tool
// results showed that are sent to the model now (by reference): the
// newest maxPicturesSent, as with view_picture's files, to a model that
// sees pictures, each read again as the person the switches leave
// (pagefigures keeps them, so this is a few small reads, once a turn).
// The rest, and earlier turns', are named in words.
func (h *historian) pagePictures(ctx context.Context, rows []store.CopilotPathRow, lastUser int) map[string]bool {
	var all []string
	for i := lastUser + 1; i < len(rows); i++ {
		if rows[i].Role == "tool" {
			all = append(all, rows[i].PagePictures...)
		}
	}
	if len(all) == 0 || h.s.pageFigures == nil || !h.seeing(ctx) {
		return nil
	}
	if h.pages == nil {
		h.pages = map[string]pagePicture{}
	}
	send := map[string]bool{}
	for i := len(all) - 1; i >= 0 && len(send) < maxPicturesSent; i-- {
		ref := all[i]
		pp, ok := h.pages[ref]
		if !ok {
			pp = h.pagePicture(ctx, ref)
			h.pages[ref] = pp
		}
		if pp.url != "" {
			send[ref] = true
		}
	}
	return send
}

// pagePicture reads one picture on a PDF page as the person the switches
// leave; one that can no longer be read (the file gone, changed, or out
// of their reach) comes back without an address and is named in words.
func (h *historian) pagePicture(ctx context.Context, ref string) pagePicture {
	p, ok := tool.ParsePagePicture(ref)
	if !ok {
		return pagePicture{}
	}
	f, n, err := h.s.pageFigures.Figure(ctx, h.as.Files, p.File, p.Page, p.N)
	if err != nil {
		h.s.log.DebugContext(ctx, "copilot: page picture not sent", "ref", ref, "err", err)
		return pagePicture{}
	}
	return pagePicture{url: "data:" + f.Mime + ";base64," + base64.StdEncoding.EncodeToString(f.Data), label: pagepics.Label(p.Page, p.N, f, n.Name)}
}
