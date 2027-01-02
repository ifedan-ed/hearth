package copilot

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"hearth/internal/copilot/citeorder"
	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Chats: one chat as the screens draw it (a branch of its tree, the
// newest part first when asked for a window), switching branches,
// renaming, folders, pins, archive, deleting and sharing. A chat is its
// owner's alone; sharing gives a link any signed-in person can read
// (never continue or change), as Open WebUI shares chats. The shared page
// shows the branch the owner has shown: the sources' names and the
// answers (the items themselves still open only for people allowed to
// open them).

// ChatInfo is a chat in the history list.
type ChatInfo struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	// Share is the shared link's token, when the chat is shared (owner
	// only).
	Share string `json:"share,omitempty"`
	// Folder is the folder it is in (0: none).
	Folder   int64 `json:"folder,omitempty"`
	Pinned   bool  `json:"pinned"`
	Archived bool  `json:"archived"`
	// Leaf is the run whose branch is shown (0: the chat has no answer
	// yet).
	Leaf      int64     `json:"leaf,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// Match is where a history search found it (search results only).
	Match *ChatMatch `json:"match,omitempty"`
}

// ChatMatch is a history search's hit in a chat: the newest message that
// matched and the words around the match (the matched words between <<
// and >>). Message 0: the title matched.
type ChatMatch struct {
	Message int64  `json:"message,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

// ChatItem is one piece of a conversation as drawn: the person's words, an
// answer, a step (a tool at work) or a proposed action.
type ChatItem struct {
	Kind string `json:"kind" enum:"user,answer,step,action"`
	// ID: the message (user, answer), the tool call (step) or the action.
	ID   string `json:"id"`
	Text string `json:"text,omitempty"`
	// Reasoning is a thinking model's reasoning before an answer.
	Reasoning string `json:"reasoning,omitempty"`
	// Model and FirstMs: who answered and how soon its first word came.
	Model   string `json:"model,omitempty"`
	FirstMs int    `json:"firstMs,omitempty"`
	// Run is the run an answer, step or action belongs to.
	Run    int64       `json:"run,omitempty"`
	Step   *ToolStep   `json:"step,omitempty"`
	Action *ActionView `json:"action,omitempty"`
}

// ToolStep is a tool at work.
type ToolStep struct {
	ID    string `json:"id"`
	Tool  string `json:"tool"`
	Label string `json:"label"`
	State string `json:"state" enum:"running,done,failed,waiting"`
	Note  string `json:"note,omitempty"`
	// View is the data for the tool's own view in the chat
	// (web/src/screens/copilot/views), when it has one.
	View json.RawMessage `json:"view,omitempty"`
	// Did and Dids are what it did, for the line that stands for an
	// answer's activity: one call ("read a paper") and several, # for
	// the count ("read # papers"; empty when the count says nothing).
	// Both empty for a step the line leaves out (tool.Tool.Did).
	Did  string `json:"did,omitempty"`
	Dids string `json:"dids,omitempty"`
	// At is when it ended, in ms after its run began (a chat read back;
	// absent while it runs and on a stream's events).
	At int `json:"at,omitempty"`
}

// stepOf is a tool call's step as first drawn: its label and what it
// does, from its tool's declaration.
func stepOf(t *tool.Tool, id string, args tool.Args, state string) ToolStep {
	did, dids := t.Did()
	return ToolStep{ID: id, Tool: t.Name, Label: t.Label(args), State: state, Did: did, Dids: dids}
}

// ActionView is a proposed action and what became of it.
type ActionView struct {
	ID      int64              `json:"id"`
	Tool    string             `json:"tool"`
	Summary string             `json:"summary"`
	Fields  []tool.ActionField `json:"fields"`
	State   string             `json:"state" enum:"pending,done,declined,failed"`
	Result  string             `json:"result,omitempty"`
	Link    string             `json:"link,omitempty"`
}

// RunInfo is one model's answer to one question, with what it took.
type RunInfo struct {
	ID int64 `json:"id"`
	// Prompt is the question it answers.
	Prompt int64  `json:"prompt"`
	Model  string `json:"model"`
	// State: running; waiting (an action waits for the person); done;
	// stopped (stopped or broken off: what it wrote is kept); failed
	// (Error says why).
	State string `json:"state" enum:"running,waiting,done,stopped,failed"`
	Error string `json:"error,omitempty"`
	// Unfinished (done only): it answered from what it had found when it
	// reached the turn's step limit, its time or the context budget, and
	// can be continued (POST .../runs/{run}/continue), as a stopped or
	// failed run can; absent when it finished.
	Unfinished string `json:"unfinished,omitempty" enum:"steps,time,context"`
	// FirstMs and TookMs: ms from the send to its first word and to its
	// end.
	FirstMs int `json:"firstMs,omitempty"`
	TookMs  int `json:"tookMs,omitempty"`
	// Steps are its model calls; TokensIn and TokensOut what they read and
	// wrote, as the model proxy counted.
	Steps     int `json:"steps"`
	TokensIn  int `json:"tokensIn"`
	TokensOut int `json:"tokensOut"`
	// Cost in US dollars at the proxy's prices; absent when it names
	// none for the model.
	Cost *float64 `json:"cost,omitempty"`
	// CreatedAt: when it started (absent on a stream's done event, which
	// reports only how it ended).
	CreatedAt time.Time `json:"createdAt,omitzero"`
}

// ChatTurn is one question on the branch shown, with the choices around it.
type ChatTurn struct {
	// Message is the question.
	Message int64 `json:"message"`
	// Versions are this question and its other versions (edited and sent
	// again after the same answer), oldest first: "2 of 3".
	Versions []int64 `json:"versions"`
	// Run is the answer shown; Runs every answer to this question (a
	// regenerated one, another model's), oldest first.
	Run  int64     `json:"run"`
	Runs []RunInfo `json:"runs"`
	// Attachments are the files sent with the question.
	Attachments []ChatAttachment `json:"attachments"`
}

// Chat is one chat as drawn: one branch of it, or the newest part of one.
type Chat struct {
	ChatInfo
	Items   []ChatItem   `json:"items"`
	Turns   []ChatTurn   `json:"turns"`
	Sources []ChatSource `json:"sources"`
	// More: older turns of this branch were left out (a window was asked
	// for); ask again with before set to the first turn's message.
	More bool `json:"more"`
	// Busy: a turn is still running (another tab, or one that broke off).
	Busy bool `json:"busy"`
	// Owner names who it belongs to (on a shared chat's page).
	Owner string `json:"owner,omitempty"`
}

// View says which part of a chat to draw.
type View struct {
	// At shows the branch through this message (a question or an answer)
	// instead of the one the chat shows; 0: the chat's own.
	At int64
	// Turns is how many turns to draw, the newest first: 0 draws the whole
	// branch. Before, with it, takes the turns before that question (the
	// part above the screen, as the person scrolls up).
	Turns  int
	Before int64
}

func infoOf(r store.CopilotChat, owner bool) ChatInfo {
	c := ChatInfo{ID: r.ID, Title: r.Title, Pinned: r.Pinned, Archived: r.Archived, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if owner && r.ShareToken != nil {
		c.Share = *r.ShareToken
	}
	if owner && r.FolderID != nil {
		c.Folder = *r.FolderID
	}
	if r.LeafRun != nil {
		c.Leaf = *r.LeafRun
	}
	return c
}

// chatOf is a person's own chat.
func (s *Service) chatOf(ctx context.Context, userID, id int64) (store.CopilotChat, error) {
	r, err := s.q.GetCopilotChat(ctx, store.GetCopilotChatParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNoChat
	}
	return r, err
}

// Chat is one of a person's chats.
func (s *Service) Chat(ctx context.Context, userID, id int64, v View) (Chat, error) {
	r, err := s.chatOf(ctx, userID, id)
	if err != nil {
		return Chat{}, err
	}
	return s.view(ctx, r, true, v)
}

// Shared is a shared chat, for any signed-in person with its link: the
// branch its owner shows.
func (s *Service) Shared(ctx context.Context, token string, v View) (Chat, error) {
	if token == "" {
		return Chat{}, ErrNoChat
	}
	r, err := s.q.GetSharedCopilotChat(ctx, &token)
	if errors.Is(err, pgx.ErrNoRows) {
		return Chat{}, ErrNoChat
	}
	if err != nil {
		return Chat{}, err
	}
	v.At = 0 // a reader sees what the owner shows
	c, err := s.view(ctx, r, false, v)
	if err != nil {
		return Chat{}, err
	}
	var name string
	if err := s.pool.QueryRow(ctx, `SELECT coalesce(nullif(display_name, ''), username) FROM users WHERE id = $1`, r.UserID).Scan(&name); err != nil {
		return Chat{}, err
	}
	c.Owner = name
	c.Sources = drawnSources(c)
	return c, nil
}

// drawnSources are the sources a reader of a shared chat is given: those
// what is drawn cites or attaches. A chat numbers its sources once for
// all its branches, so the rest may come from a question the owner edited
// away, which the page does not show.
func drawnSources(c Chat) []ChatSource {
	known := map[int]bool{}
	for _, src := range c.Sources {
		known[src.N] = true
	}
	drawn := map[int]bool{}
	for _, it := range c.Items {
		for _, text := range []string{it.Text, it.Reasoning} {
			_, cited := citeorder.Renumber(text, func(n int) bool { return known[n] })
			for _, n := range cited {
				drawn[n] = true
			}
		}
	}
	for _, t := range c.Turns {
		for _, a := range t.Attachments {
			drawn[a.Source] = true
		}
	}
	return slices.DeleteFunc(c.Sources, func(src ChatSource) bool { return !drawn[src.N] })
}

// Branch shows the branch through a message (a question: its newest
// answer below; an answer: the newest below its run) or through a run
// (one of a question's answers, as the answer's arrows name it: the
// screen knows the runs of a question, not their messages) and keeps it
// as the chat's own, as the person moves between versions with the
// arrows. Exactly one of message and run is given.
func (s *Service) Branch(ctx context.Context, userID, id, message, run int64, v View) (Chat, error) {
	if (message == 0) == (run == 0) {
		return Chat{}, errBranchPoint
	}
	r, err := s.chatOf(ctx, userID, id)
	if err != nil {
		return Chat{}, err
	}
	rows, err := s.q.CopilotTree(ctx, r.ID)
	if err != nil {
		return Chat{}, err
	}
	t := newTree(rows)
	var leaf int64
	if run != 0 {
		// belowRun is 0 for a run that is not this chat's.
		if leaf = t.belowRun(run); leaf == 0 {
			return Chat{}, errNoMessage
		}
	} else if leaf, err = s.leafAt(ctx, r.ID, t, message); err != nil {
		return Chat{}, err
	}
	n, err := s.q.SetCopilotLeaf(ctx, store.SetCopilotLeafParams{Run: leaf, Chat: r.ID, Owner: userID})
	if err != nil {
		return Chat{}, err
	}
	if n == 0 {
		return Chat{}, errNoMessage
	}
	r.LeafRun = &leaf
	v.At = 0
	return s.view(ctx, r, true, v)
}

var (
	errNoMessage   = fault.New(404, "not_found", "No such message in this chat")
	errBranchPoint = fault.Invalid("bad_branch", "Name a message or an answer to show, not both")
)

// leafAt is the run to show for the branch through a message of a chat.
func (s *Service) leafAt(ctx context.Context, chatID int64, t *tree, message int64) (int64, error) {
	var run *int64
	err := s.pool.QueryRow(ctx, `SELECT run_id FROM copilot_messages WHERE id = $1 AND chat_id = $2`, message, chatID).Scan(&run)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNoMessage
	}
	if err != nil {
		return 0, err
	}
	var runOf int64
	if run != nil {
		runOf = *run
	}
	leaf := t.leafAt(message, runOf)
	if leaf == 0 {
		return 0, errNoMessage
	}
	return leaf, nil
}

// view builds a chat's items for one branch from its rows: the tree's
// shape first (no text), then the text of only the turns drawn.
func (s *Service) view(ctx context.Context, r store.CopilotChat, owner bool, v View) (Chat, error) {
	rows, err := s.q.CopilotTree(ctx, r.ID)
	if err != nil {
		return Chat{}, err
	}
	t := newTree(rows)
	leaf := int64(0)
	if r.LeafRun != nil {
		leaf = *r.LeafRun
	}
	if v.At != 0 {
		if leaf, err = s.leafAt(ctx, r.ID, t, v.At); err != nil {
			return Chat{}, err
		}
	}
	turns := t.branch(leaf)
	busy := r.BusyUntil != nil && r.BusyUntil.After(s.now())
	c := Chat{ChatInfo: infoOf(r, owner), Items: []ChatItem{}, Turns: []ChatTurn{}, Sources: []ChatSource{}, Busy: busy}
	if len(turns) > 0 {
		c.Leaf = turns[len(turns)-1].run
	}
	// The window: the turns before Before, the newest Turns of them.
	if v.Before != 0 {
		for i, tn := range turns {
			if tn.prompt == v.Before {
				turns = turns[:i]
				break
			}
		}
	}
	if v.Turns > 0 && len(turns) > v.Turns {
		turns, c.More = turns[len(turns)-v.Turns:], true
	}
	srcs, err := s.q.ListCopilotSources(ctx, r.ID)
	if err != nil {
		return Chat{}, err
	}
	fileSource := map[string]int{}
	for _, src := range srcs {
		c.Sources = append(c.Sources, newSource(int(src.N), src.Kind, src.Ref, src.Title, src.Link, src.Detail))
		if src.Kind == "file" {
			fileSource[src.Ref] = int(src.N)
		}
	}
	if len(turns) == 0 {
		return c, nil
	}
	prompts, runs := make([]int64, len(turns)), make([]int64, len(turns))
	for i, tn := range turns {
		prompts[i], runs[i] = tn.prompt, tn.run
	}
	msgs, err := s.q.CopilotTurnMessages(ctx, store.CopilotTurnMessagesParams{ChatID: r.ID, Prompts: prompts, Runs: runs})
	if err != nil {
		return Chat{}, err
	}
	acts, err := s.q.ListCopilotRunActions(ctx, runs)
	if err != nil {
		return Chat{}, err
	}
	atts, err := s.q.ListCopilotAttachments(ctx, prompts)
	if err != nil {
		return Chat{}, err
	}
	byPrompt := map[int64][]ChatAttachment{}
	for _, a := range atts {
		av := attachmentView(a)
		av.Source = fileSource[strconv.FormatInt(a.FileID, 10)]
		byPrompt[*a.MessageID] = append(byPrompt[*a.MessageID], av)
	}
	question := map[int64]store.CopilotMessage{}
	byRun := map[int64][]store.CopilotMessage{}
	for _, m := range msgs {
		if m.RunID == nil {
			question[m.ID] = m
		} else {
			byRun[*m.RunID] = append(byRun[*m.RunID], m)
		}
	}
	byCall := map[string]store.CopilotAction{}
	for _, a := range acts {
		byCall[a.ToolCallID] = a
	}
	for _, tn := range turns {
		q := question[tn.prompt]
		c.Items = append(c.Items, ChatItem{Kind: "user", ID: idStr(q.ID), Text: q.Content})
		c.Items = append(c.Items, s.runItems(tn.run, t.runs[tn.run].CreatedAt, byRun[tn.run], byCall)...)
		turn := ChatTurn{Message: tn.prompt, Versions: t.versions(tn.prompt), Run: tn.run, Runs: []RunInfo{}, Attachments: byPrompt[tn.prompt]}
		if turn.Attachments == nil {
			turn.Attachments = []ChatAttachment{}
		}
		for _, id := range t.prompts[tn.prompt].runs {
			turn.Runs = append(turn.Runs, runInfo(t.runs[id], busy))
		}
		c.Turns = append(c.Turns, turn)
	}
	return c, nil
}

// joinCut is an answer cut off and the words that carried it on: joined
// with a space unless either side brings one.
func joinCut(cut, rest string) string {
	if cut == "" || strings.TrimRight(cut, " \n\t") != cut || strings.TrimLeft(rest, " \n\t") != rest {
		return cut + rest
	}
	return cut + " " + rest
}

// runItems are one run's answers, steps and actions as drawn; started
// is when the run began, for each step's At.
func (s *Service) runItems(run int64, started time.Time, msgs []store.CopilotMessage, byCall map[string]store.CopilotAction) []ChatItem {
	var out []ChatItem
	results := map[string]store.CopilotMessage{}
	for _, m := range msgs {
		if m.Role == "tool" {
			results[m.ToolCallID] = m
		}
	}
	// cut: the last item is an answer the stop cut off, which the next
	// answer of the run carries on (Continue): drawn as one answer.
	cut := false
	for _, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		merge := cut && m.Content != ""
		cut = false
		if merge {
			prev := &out[len(out)-1]
			prev.Text = joinCut(prev.Text, m.Content)
			prev.Reasoning += m.Reasoning
			cut = m.Note == noteCut
			m.Content, m.Reasoning = "", ""
		}
		// Words written before or between tool calls are the Copilot's
		// working ("I'll read the file first"), never its answer (Maintainer,
		// 2026-12-02: no workings in the chat): they go with the reasoning,
		// which the chat shows only in its Summary. The answer is what a
		// round without tool calls writes.
		calls := callsOf(m.ToolCalls)
		if len(calls) > 0 && m.Content != "" {
			m.Reasoning = working(m.Reasoning, m.Content)
			m.Content = ""
		}
		// The reasoning before a tool call is kept too: a chat read back
		// shows it in the Summary.
		if m.Content != "" || m.Reasoning != "" {
			cut = m.Note == noteCut && m.Content != ""
			it := ChatItem{Kind: "answer", ID: idStr(m.ID), Text: m.Content, Reasoning: m.Reasoning, Model: m.Model, Run: run}
			if m.FirstMs != nil {
				it.FirstMs = int(*m.FirstMs)
			}
			out = append(out, it)
		}
		for _, tc := range calls {
			if a, ok := byCall[tc.ID]; ok {
				av := s.actionView(a)
				out = append(out, ChatItem{Kind: "action", ID: idStr(a.ID), Action: &av, Run: run})
				continue
			}
			st := s.storedStep(tc.ID, tc.Name, tc.Args)
			if res, ok := results[tc.ID]; ok {
				st.State, st.Note, st.View = "done", res.Note, res.View
				if strings.HasPrefix(res.Content, "Could not:") {
					st.State = "failed"
				}
				if ms := res.CreatedAt.Sub(started).Milliseconds(); ms > 0 {
					st.At = int(ms)
				}
			}
			out = append(out, ChatItem{Kind: "step", ID: tc.ID, Step: &st, Run: run})
		}
	}
	return out
}

// runInfo is a run as listed. A run still marked running in a chat no
// turn holds broke off (its server stopped): it shows as stopped.
func runInfo(r store.CopilotTreeRow, busy bool) RunInfo {
	ri := RunInfo{ID: r.ID, Prompt: r.PromptID, Model: r.Model, State: r.State, Error: r.Error, Unfinished: r.Unfinished, Steps: int(r.Steps),
		TokensIn: int(r.TokensIn), TokensOut: int(r.TokensOut), Cost: r.Cost, CreatedAt: r.CreatedAt}
	if r.FirstMs != nil {
		ri.FirstMs = int(*r.FirstMs)
	}
	if r.TookMs != nil {
		ri.TookMs = int(*r.TookMs)
	}
	if ri.State == "running" && !busy {
		ri.State = "stopped"
	}
	return ri
}

func idStr(id int64) string { return strconv.FormatInt(id, 10) }

// storedStep is a stored call's step, failed until its result says
// otherwise (the tool's name as its label for one no longer registered).
func (s *Service) storedStep(id, name, args string) ToolStep {
	t, ok := s.tools.Get(name)
	if !ok {
		return ToolStep{ID: id, Tool: name, Label: name, State: "failed"}
	}
	var a tool.Args
	_ = json.Unmarshal([]byte(args), &a)
	if a == nil {
		a = tool.Args{}
	}
	return stepOf(t, id, a, "failed")
}

// actionView is a kept action as the chat shows it: its fields drawn
// again where its tool now draws them otherwise (Tool.Redraw), then its
// document text and drawings marked by the tool's declaration (a tool
// no longer offered: as kept).
func (s *Service) actionView(a store.CopilotAction) ActionView {
	v := ActionView{ID: a.ID, Tool: a.Tool, Summary: a.Summary, State: a.State, Result: a.Result, Link: a.Link, Fields: []tool.ActionField{}}
	_ = json.Unmarshal(a.Fields, &v.Fields)
	t, _ := s.tools.Get(a.Tool)
	if t != nil && t.Redraw != nil {
		var args tool.Args
		_ = json.Unmarshal(a.Args, &args)
		if args == nil {
			args = tool.Args{}
		}
		v.Fields = t.Redraw(args, v.Fields)
	}
	tool.MarkFields(t, v.Fields)
	return v
}

// storedCall is a tool call as kept in copilot_messages.tool_calls.
type storedCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"`
}

// working joins a round's reasoning and the words it wrote before its
// tool calls, in that order, as the Summary shows them.
func working(reasoning, words string) string {
	if strings.TrimSpace(reasoning) == "" {
		return words
	}
	return strings.TrimRight(reasoning, "\n") + "\n\n" + words
}

func callsOf(raw []byte) []storedCall {
	var out []storedCall
	_ = json.Unmarshal(raw, &out)
	return out
}

// ChatPatch changes some of a chat's settings; a nil field stays as it
// is.
type ChatPatch struct {
	Title *string
	// Folder: the folder to put it in (0: out of any folder).
	Folder   *int64
	Pinned   *bool
	Archived *bool
}

// Patch renames a chat, moves it to a folder, pins or archives it.
func (s *Service) Patch(ctx context.Context, userID, id int64, p ChatPatch) (ChatInfo, error) {
	arg := store.PatchCopilotChatParams{ID: id, UserID: userID, Pinned: p.Pinned, Archived: p.Archived}
	if p.Title != nil {
		title := tool.OneLine(*p.Title, 200)
		if title == "" {
			return ChatInfo{}, fault.Invalid("bad_title", "A chat needs a title")
		}
		arg.Title = &title
	}
	if p.Folder != nil {
		arg.SetFolder = true
		if *p.Folder != 0 {
			if _, err := s.folderOf(ctx, userID, *p.Folder); err != nil {
				return ChatInfo{}, err
			}
			arg.FolderID = p.Folder
		}
	}
	n, err := s.q.PatchCopilotChat(ctx, arg)
	if err != nil {
		return ChatInfo{}, err
	}
	if n == 0 {
		return ChatInfo{}, ErrNoChat
	}
	r, err := s.chatOf(ctx, userID, id)
	return infoOf(r, true), err
}

// Share turns a chat's link on (a new token each time) or off.
func (s *Service) Share(ctx context.Context, userID, id int64, on bool) (ChatInfo, error) {
	var tok *string
	if on {
		b := make([]byte, 18)
		_, _ = rand.Read(b)
		t := base64.RawURLEncoding.EncodeToString(b)
		tok = &t
	}
	n, err := s.q.ShareCopilotChat(ctx, store.ShareCopilotChatParams{ID: id, UserID: userID, ShareToken: tok})
	if err != nil {
		return ChatInfo{}, err
	}
	if n == 0 {
		return ChatInfo{}, ErrNoChat
	}
	r, err := s.chatOf(ctx, userID, id)
	return infoOf(r, true), err
}

// Delete removes a chat with every branch in it. Its attachments' files
// stay in Files (they are the person's files).
func (s *Service) Delete(ctx context.Context, userID, id int64) error {
	n, err := s.q.DeleteCopilotChat(ctx, store.DeleteCopilotChatParams{ID: id, UserID: userID})
	if err == nil && n == 0 {
		return ErrNoChat
	}
	return err
}
