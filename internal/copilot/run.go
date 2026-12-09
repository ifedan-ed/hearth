package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"hearth/internal/copilot/tool"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/llm"
)

// A turn: the person's question goes in as a new node of the chat's tree
// (tree.go), with a run for the model's answer; the model answers,
// calling read tools as it needs them (run at once, side by side) until
// it writes its answer; a proposed action stops the run until the person
// decides, and their decision goes on with the same run. Everything is
// stored as it happens and streamed to Emit.
//
// What runs before the model call is what the first token waits for
// (docs/copilot-v2.md, C7: 8 statements at most, internal/copilot
// bench_test.go): the settings with the person's model and the send's key
// (one statement), the chat, question and run with the hold and the
// actions passed over (one), the chat's sources (one) and the branch's
// messages (one). Attachments add their own reads, only when there are
// some.

const (
	// maxSteps bounds the model calls of one turn: the last one is the
	// wrap-up (wrapup.go), which answers from what was found without
	// calling tools. 16, not 10 (Maintainer, 2026-11-28): with reasoning on,
	// 14 of 108 evaluation questions hit 10 steps while still finding what
	// they needed; simple turns take one or two steps, so the higher bound
	// costs them nothing.
	maxSteps = 16
	// holdFor is how long a turn holds its chat; a turn that crashed
	// frees it after this.
	holdFor = 10 * time.Minute
	// historyBudget bounds the history sent (characters): earlier turns'
	// attached documents are shortened first, then the oldest turns go.
	// The question being answered is always sent whole.
	historyBudget = 150_000
	// oldResult is how much of an earlier turn's tool result (or attached
	// document, when the history is long) is sent again; the model has
	// already answered from it.
	oldResult = 1500
	// titleWait is how long a new chat's stream waits after the answer
	// for the title model's title.
	titleWait = 15 * time.Second
)

// TurnEvent is one thing that happened in a turn, as streamed.
type TurnEvent struct {
	Type string `json:"type" enum:"chat,run,reasoning,text,step,source,action,done,error"`
	// Chat: the chat (made for a first message) and its title; sent again
	// when a title model names a new chat. A chat named again later
	// (retitle.go) is told on the live event stream (EventTitle).
	Chat *ChatInfo `json:"chat,omitempty"`
	// Run (run, done): the run answering, as it starts and as it ends.
	Run *RunInfo `json:"run,omitempty"`
	// Text: a piece of the answer or the reasoning.
	Text   string      `json:"text,omitempty"`
	Step   *ToolStep   `json:"step,omitempty"`
	Source *ChatSource `json:"source,omitempty"`
	Action *ActionView `json:"action,omitempty"`
	// FirstMs (done): ms from the person's send to the model's first
	// word.
	FirstMs int `json:"firstMs,omitempty"`
	// Waiting (done): the turn waits for the person to decide actions.
	Waiting bool `json:"waiting,omitempty"`
	// Repeat (done): this send was made before (the same key) and is not
	// answered again; the chat has its answer.
	Repeat bool `json:"repeat,omitempty"`
	// Follows (run, for a question): the answer the question went after.
	// When the send named the answer it had seen and this differs, other
	// answers came first (another device asked meanwhile): the device
	// reads the chat again.
	Follows int64 `json:"follows,omitempty"`
	// Error: what went wrong, for the person.
	Error string `json:"error,omitempty"`
}

// Emit receives a turn's events, one at a time.
type Emit func(TurnEvent)

// SendRequest is a person's question.
type SendRequest struct {
	// Chat to continue; 0 starts a new one (in Folder, if given).
	Chat   int64
	Folder int64
	Text   string
	// Page says what the person has open ("Files: /Projects"), for
	// "this folder" questions.
	Page string
	// After is the run this question follows, a branch made on purpose
	// (0: the end of the branch shown). Edit instead makes it a new
	// version of that question (sent after the same answer as it). Seen
	// is the last answer the device showed when the question is simply
	// the next one: it goes after the newest answer at or below that one
	// (another device may have asked meanwhile), never beside it. At most
	// one of the three.
	After, Edit, Seen int64
	// Model answers this question ("": the person's model).
	Model string
	// Pictures turns the image model's pictures on or off for this
	// question (the chat's composer); nil: the person's default.
	Pictures *bool
	// Key makes a retried send safe: a second send with the same key is
	// not answered again ("": no such check).
	Key string
	// Attachments are draft attachments (Attach, Upload) to send with it.
	Attachments []int64
	// Document is the document open in the Office editor the question is
	// asked from (nil: none). It is material for this turn only and is
	// not stored: each question sends the document as it is then.
	Document *Document
	// Open is the file open beside the Copilot's panel (the reader or the
	// PDF workspace; nil: none). A PDF or EPUB there is a book in play
	// (books.go): the book tools work on it from the first step.
	Open *OpenFile
}

var (
	errEmpty    = fault.Invalid("empty", "Write something first")
	errAfter    = fault.Invalid("bad_branch", "Give one of the answer to follow, the question to edit or the answer seen")
	errNoAnswer = fault.New(404, "not_found", "No such answer in this chat")
)

// Send adds the person's question to a chat (0: a new chat) and runs the
// turn.
func (s *Service) Send(ctx context.Context, p Person, req SendRequest, emit Emit) error {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return errEmpty
	}
	if (req.After != 0 && req.Edit != 0) || (req.Seen != 0 && (req.After != 0 || req.Edit != 0)) {
		return errAfter
	}
	if req.Document != nil && len(req.Document.Text) > MaxDocument {
		return errTaskLarge
	}
	start := s.now()
	cfg, err := s.turnSettings(ctx, p, req.Key, req.Chat, req.Folder)
	if err != nil {
		return err
	}
	if cfg.sentIn != 0 {
		return s.repeat(ctx, p, cfg.sentIn, emit)
	}
	cfg.Pictures(req.Pictures)
	model, info, err := s.chosen(ctx, cfg, req.Model, len(req.Attachments) > 0)
	if err != nil {
		return err
	}
	if err := s.allowMessage(ctx, p, cfg.lim); err != nil {
		return err
	}
	drafts, err := s.drafts(ctx, p, req.Attachments, info)
	if err != nil {
		return err
	}
	ids, fileIDs := make([]int64, len(drafts)), make([]int64, len(drafts))
	for i, d := range drafts {
		ids[i], fileIDs[i] = d.ID, d.FileID
	}
	// What is attached now joins the chat's attachments: read in spite
	// of Files off, in this chat (keepOut).
	if err := cfg.keep.let(ctx, s.files, p, fileIDs); err != nil {
		return err
	}
	if req.Document, err = s.documentSeen(ctx, cfg.keep, p, req.Document); err != nil {
		return err
	}
	var key *string
	if req.Key != "" {
		key = &req.Key
	}
	busy := new(s.now().Add(holdFor))
	var chat store.CopilotChat
	var prompt, follows int64
	if req.Chat == 0 {
		var folder *int64
		if req.Folder != 0 {
			if _, err := s.folderOf(ctx, p.ID, req.Folder); err != nil {
				return err
			}
			folder = &req.Folder
		}
		r, err := s.q.StartCopilotChat(ctx, store.StartCopilotChatParams{UserID: p.ID, Title: tool.OneLine(text, 60), BusyUntil: busy,
			FolderID: folder, Content: text, SendKey: key, Model: model, Attachments: ids})
		if err != nil {
			return s.sendFailed(ctx, p, req, err, emit)
		}
		chat, prompt = store.CopilotChat{ID: r.ID, UserID: r.UserID, Title: r.Title, ShareToken: r.ShareToken, BusyUntil: r.BusyUntil,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, FolderID: r.FolderID, Pinned: r.Pinned, Archived: r.Archived,
			LeafRun: r.LeafRun, TitleAuto: r.TitleAuto}, r.MessageID
	} else {
		r, err := s.q.ContinueCopilotChat(ctx, store.ContinueCopilotChatParams{BusyUntil: busy, ID: req.Chat, UserID: p.ID,
			After: nonZero(req.After), Edit: nonZero(req.Edit), Seen: nonZero(req.Seen), Content: text, SendKey: key, Model: model, Attachments: ids})
		if err != nil {
			return s.sendFailed(ctx, p, req, err, emit)
		}
		chat, prompt = store.CopilotChat{ID: r.ID, UserID: r.UserID, Title: r.Title, ShareToken: r.ShareToken, BusyUntil: r.BusyUntil,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, FolderID: r.FolderID, Pinned: r.Pinned, Archived: r.Archived,
			LeafRun: r.LeafRun, TitleAuto: r.TitleAuto}, r.MessageID
		if r.Follows != nil {
			follows = *r.Follows
		}
	}
	release := s.releaser(ctx, chat)
	defer release()
	info.Name = model
	tn := cfg.turn(p, chat.ID)
	tn.run, tn.prompt, tn.model, tn.page, tn.attached, tn.document = *chat.LeafRun, prompt, info, req.Page, drafts, req.Document
	// The book open beside the panel is looked up as the person the
	// switches leave (keepOut): a book in an area that is off is not
	// "this book".
	tn.open, tn.openNode = s.openBook(ctx, cfg.keep.person(p), req.Open)
	cinfo := infoOf(chat, true)
	emit(TurnEvent{Type: "chat", Chat: &cinfo})
	emit(TurnEvent{Type: "run", Run: &RunInfo{ID: tn.run, Prompt: prompt, Model: model, State: "running", CreatedAt: start}, Follows: follows})
	var title chan string
	if req.Chat == 0 && cfg.titleModel != "" {
		// Named while the answer is written, never before its first word.
		title = make(chan string, 1)
		tn.first = func() { go s.makeTitle(context.WithoutCancel(ctx), cfg.titleModel, chat.ID, text, title) }
	}
	err = s.loop(ctx, tn, start, emit)
	release()
	// A chat already named may be named again as it moves on, in the
	// background once the answer is sent and the chat is free.
	if req.Chat != 0 && cfg.titleModel != "" && chat.TitleAuto && err == nil && ctx.Err() == nil {
		s.retitleLater(ctx, cfg.titleModel, chat, tn.run)
	}
	if title != nil && err == nil && ctx.Err() == nil {
		select {
		case t := <-title:
			if t != "" {
				cinfo.Title = t
				emit(TurnEvent{Type: "chat", Chat: &cinfo})
			}
		case <-time.After(titleWait):
		case <-ctx.Done():
		}
	}
	return err
}

// sendFailed says why a question could not be added: a repeat of a send
// already made (the same key arriving twice at once), a chat that is not
// the person's or is answering, or a branch point not in it.
func (s *Service) sendFailed(ctx context.Context, p Person, req SendRequest, err error, emit Emit) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" && pe.ConstraintName == "copilot_messages_send_key" {
		cfg, err := s.turnSettings(ctx, p, req.Key, req.Chat, req.Folder)
		if err != nil {
			return err
		}
		return s.repeat(ctx, p, cfg.sentIn, emit)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	chat, err := s.chatOf(ctx, p.ID, req.Chat)
	if err != nil {
		return err
	}
	if chat.BusyUntil != nil && chat.BusyUntil.After(s.now()) {
		return ErrBusy
	}
	if req.Edit != 0 {
		return errNoMessage
	}
	return errNoAnswer
}

// repeat answers a send made before: the chat it went to, and done.
func (s *Service) repeat(ctx context.Context, p Person, chatID int64, emit Emit) error {
	chat, err := s.chatOf(ctx, p.ID, chatID)
	if err != nil {
		return err
	}
	info := infoOf(chat, true)
	emit(TurnEvent{Type: "chat", Chat: &info})
	emit(TurnEvent{Type: "done", Repeat: true})
	return nil
}

// chosen is the model a question goes to: the one asked for (it must be
// offered), or the person's. Its details from the proxy's list are read
// only when needed before the model call (a model asked for, pictures or
// documents to check against it), so a plain question waits for nothing
// more; a run's price is read after the answer.
func (s *Service) chosen(ctx context.Context, cfg turnConfig, asked string, needInfo bool) (string, llm.ModelInfo, error) {
	model := cfg.model
	if asked = strings.TrimSpace(asked); asked != "" {
		if !slices.Contains(cfg.models, asked) {
			return "", llm.ModelInfo{}, errModel // not one the admins allow
		}
		model, needInfo = asked, true
	}
	if !needInfo {
		return model, llm.ModelInfo{Name: model}, nil
	}
	info, ok, err := s.llm.Info(ctx, model)
	if err != nil {
		s.log.WarnContext(ctx, "copilot: chat models", "err", err)
		return "", llm.ModelInfo{}, errModels
	}
	if !ok {
		if asked != "" {
			return "", llm.ModelInfo{}, errModel
		}
		info = llm.ModelInfo{Name: model}
	}
	return model, info, nil
}

// Regenerate asks for another answer to one of a chat's questions,
// beside the answers it has (with another model, if one is named); the
// new answer is shown.
func (s *Service) Regenerate(ctx context.Context, p Person, chatID, prompt int64, model string, emit Emit) error {
	start := s.now()
	cfg, err := s.turnSettings(ctx, p, "", chatID, 0)
	if err != nil {
		return err
	}
	model, info, err := s.chosen(ctx, cfg, model, false)
	if err != nil {
		return err
	}
	if err := s.allowMessage(ctx, p, cfg.lim); err != nil {
		return err
	}
	r, err := s.q.RegenerateCopilotRun(ctx, store.RegenerateCopilotRunParams{BusyUntil: new(s.now().Add(holdFor)), ID: chatID, UserID: p.ID,
		Prompt: prompt, Model: model})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.sendFailed(ctx, p, SendRequest{Chat: chatID, Edit: prompt}, err, emit)
	}
	if err != nil {
		return err
	}
	chat := store.CopilotChat(r)
	release := s.releaser(ctx, chat)
	defer release()
	tn := cfg.turn(p, chat.ID)
	tn.run, tn.prompt, tn.model = *chat.LeafRun, prompt, info
	cinfo := infoOf(chat, true)
	emit(TurnEvent{Type: "chat", Chat: &cinfo})
	emit(TurnEvent{Type: "run", Run: &RunInfo{ID: tn.run, Prompt: prompt, Model: model, State: "running", CreatedAt: start}})
	return s.loop(ctx, tn, start, emit)
}

// turn is what one turn runs with. Made only by turnConfig.turn, which
// fills in everything the person's settings decide (the limits, the
// settings tools read, what is kept out of their files, what the model
// is told of them), so no way into the loop can leave the switches out
// (TestTurnsAreMadeInOnePlace).
type turn struct {
	// made: by turnConfig.turn, with the person's settings and switches
	// (the loop refuses a turn without it).
	made   bool
	p      Person
	chatID int64
	// run answers prompt.
	run, prompt int64
	model       llm.ModelInfo
	// lim applies the deployment's limits (nil: none).
	lim tool.Limiter
	// settings are the deployment's settings tools read (tool.Setting).
	settings map[string]string
	// keep is what the turn keeps the Copilot out of in the person's
	// files (keepOut): every read of Files in the turn is made as
	// keep.person.
	keep keepOut
	// person is what the model is told of the person and the project
	// (context.go).
	person personContext
	page   string
	// attached are the files sent with the question now (cited first).
	attached []store.CopilotAttachment
	// document is the open Office document the question came with.
	document *Document
	// open is the book open beside the Copilot (nil: none), openNode its
	// file.
	open     *OpenFile
	openNode files.Node
	// first, when set, is called once as the model's first word arrives.
	first func()
	// question is the person's question this step answers, as the branch
	// holds it (a tool may hold the model to what the person said).
	question string
	// origin is where the text the model has read came from, as of this
	// step (origin.go): what a tool with a Hold decides by.
	origin *tool.Origin
}

// Decide runs (yes) or declines a proposed action and goes on with its
// run once nothing of it is waiting.
func (s *Service) Decide(ctx context.Context, p Person, chatID, actionID int64, yes bool, emit Emit) error {
	start := s.now()
	cfg, err := s.turnSettings(ctx, p, "", chatID, 0)
	if err != nil {
		return err
	}
	a, err := s.q.GetCopilotAction(ctx, store.GetCopilotActionParams{ID: actionID, ChatID: chatID})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.chatOf(ctx, p.ID, chatID); err != nil {
			return err
		}
		return ErrNoAction
	}
	if err != nil {
		return err
	}
	if a.State != "pending" || a.RunID == nil {
		return ErrNoAction
	}
	r, err := s.q.ResumeCopilotRun(ctx, store.ResumeCopilotRunParams{BusyUntil: new(s.now().Add(holdFor)), Run: *a.RunID, ID: chatID, UserID: p.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.chatOf(ctx, p.ID, chatID); err != nil {
			return err
		}
		return ErrBusy
	}
	if err != nil {
		return err
	}
	chat := store.CopilotChat(r)
	release := s.releaser(ctx, chat)
	defer release()
	run, err := s.q.GetCopilotRun(ctx, *a.RunID)
	if err != nil {
		return err
	}
	tn := cfg.turn(p, chat.ID)
	tn.run, tn.prompt, tn.model = run.ID, run.PromptID, llm.ModelInfo{Name: run.Model}
	info := infoOf(chat, true)
	emit(TurnEvent{Type: "chat", Chat: &info})
	cites, err := s.loadCitations(ctx, chat.ID, func(src ChatSource) { emit(TurnEvent{Type: "source", Source: &src}) })
	if err != nil {
		return err
	}
	state, text, note, link := "declined", "The person declined; nothing was done.", "declined", ""
	if yes {
		state, text, note, link, err = s.runAction(ctx, p, run.Model, cfg.lim, cfg.tools, cfg.keep, cites, chatPictures{s: s, chat: chat.ID, user: p.ID}, chatPages{s: s, chat: chat.ID, user: p.ID}, a)
		if err != nil {
			return err
		}
	}
	// Stored even if the person went away meanwhile.
	bg := context.WithoutCancel(ctx)
	if n, err := s.q.DecideCopilotAction(bg, store.DecideCopilotActionParams{ID: a.ID, ChatID: chat.ID, State: state, Result: note, Link: link}); err != nil {
		return err
	} else if n == 0 {
		return ErrNoAction
	}
	if _, err := s.q.AddCopilotMessage(bg, store.AddCopilotMessageParams{ChatID: chat.ID, RunID: &run.ID, Role: "tool", Content: text, ToolCalls: []byte("[]"),
		ToolCallID: a.ToolCallID, ToolName: a.Tool, Note: note}); err != nil {
		return err
	}
	a.State, a.Result, a.Link = state, note, link
	av := s.actionView(a)
	emit(TurnEvent{Type: "action", Action: &av})
	waiting, err := s.q.PendingCopilotActions(ctx, a.RunID)
	if err != nil {
		return err
	}
	if waiting > 0 {
		s.finish(bg, tn.run, "waiting", "", "", runTotals{}, start)
		emit(TurnEvent{Type: "done", Waiting: true})
		return nil
	}
	return s.loop(ctx, tn, start, emit)
}

// runAction runs a confirmed action as the person, through the runner
// (which makes its proposal again first, then counts the deployment's
// limit): its state, the text for the model, the note and link for the
// person.
func (s *Service) runAction(ctx context.Context, p Person, model string, lim tool.Limiter, settings map[string]string, keep keepOut, cites *citations, pics tool.Pictures, pages tool.Pages, a store.CopilotAction) (state, text, note, link string, err error) {
	// A read that was held for the person's Confirm (tool.Hold) is run
	// from its card like an action.
	t, ok := s.tools.Offered(a.Tool, settings)
	if !ok && s.tools.AreaOff(a.Tool, settings) != "" {
		// One of the person's switches went off since it was proposed:
		// said in the switch's words, as a call is (NotOffered), so the
		// model tells them why rather than that the tool is gone.
		return "failed", s.tools.NotOffered(a.Tool, settings), "switched off", "", nil
	}
	if !ok || (t.Kind != tool.Action && t.Hold == nil) {
		return "failed", "Could not: that action is not offered any more.", "not offered", "", nil
	}
	// As the person the switches leave now (keepOut): an action proposed
	// before a switch went off does not reach past it when confirmed.
	p = keep.person(p)
	var args tool.Args
	if err := json.Unmarshal(a.Args, &args); err != nil {
		return "", "", "", "", err
	}
	o, err := s.run.Act(ctx, tool.Pending{Tool: t, Call: &tool.Call{Person: p, Args: args, Model: model, Settings: settings, Sources: cites,
		Chat: turnChat{s: s, run: *a.RunID, cites: cites}, Pictures: pics, Pages: pages}}, lim)
	if err != nil {
		return "", "", "", "", err
	}
	return o.State, o.Text, o.Note, o.Link, nil
}

// releaser gives a chat's hold back once (even when the request was
// cancelled); calling it again does nothing.
//
// The person's other devices hear of the turn on the live event stream
// (EventChat): once as it starts (sent beside the turn, so the first word
// waits for nothing) and once the chat is free again, so they read the
// chat and show the new question and answer.
func (s *Service) releaser(ctx context.Context, chat store.CopilotChat) func() {
	bg := context.WithoutCancel(ctx)
	started := make(chan struct{})
	go func() {
		defer close(started)
		s.announce(bg, chat, true)
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			if err := s.q.ReleaseCopilotChat(bg, chat.ID); err != nil {
				s.log.ErrorContext(ctx, "copilot: release chat", "chat", chat.ID, "err", err)
			}
			<-started // the end is never heard before the start
			s.announce(bg, chat, false)
		})
	}
}

// EventChat is the live event a chat's turn sends to the person's open
// tabs and apps as it starts (busy) and once it has ended: a device
// showing that chat, and not writing the turn itself, reads it again.
const EventChat = "copilot_chat"

// ChatEvent is EventChat's data: the chat, the run answering (the
// device writing it knows it from its stream and ignores the event) and
// whether it is still being written.
type ChatEvent struct {
	Chat int64 `json:"chat"`
	Run  int64 `json:"run,omitempty"`
	Busy bool  `json:"busy"`
}

func (s *Service) announce(ctx context.Context, chat store.CopilotChat, busy bool) {
	if s.hub == nil {
		return
	}
	var run int64
	if chat.LeafRun != nil {
		run = *chat.LeafRun // the run the hold was taken for
	}
	if err := s.hub.Publish(ctx, []int64{chat.UserID}, nil, EventChat, ChatEvent{Chat: chat.ID, Run: run, Busy: busy}); err != nil && s.log != nil {
		s.log.WarnContext(ctx, "copilot: chat event", "chat", chat.ID, "err", err)
	}
}

// runTotals add up a run's model calls.
type runTotals struct {
	steps, in, out int
	cost           float64
	priced         bool
	first          int
}

// add counts one model call.
func (t *runTotals) add(m llm.ModelInfo, u llm.Usage) {
	t.steps++
	t.in += u.PromptTokens
	t.out += u.CompletionTokens
	if c, ok := m.Cost(u); ok {
		t.cost, t.priced = t.cost+c, true
	}
}

// finish records how a run (or this part of it, after a decision) ended;
// unfinished says why it answered before it had finished looking ("":
// it finished).
func (s *Service) finish(ctx context.Context, run int64, state, reason, unfinished string, t runTotals, start time.Time) RunInfo {
	arg := store.FinishCopilotRunParams{ID: run, State: state, Error: reason, Unfinished: unfinished, TookMs: int32(s.now().Sub(start).Milliseconds()),
		Steps: int32(t.steps), TokensIn: int32(t.in), TokensOut: int32(t.out)}
	if t.first > 0 {
		arg.FirstMs = new(int32(t.first))
	}
	if t.priced {
		arg.Cost = &t.cost
	}
	if err := s.q.FinishCopilotRun(ctx, arg); err != nil {
		s.log.ErrorContext(ctx, "copilot: finish run", "run", run, "err", err)
	}
	ri := RunInfo{ID: run, State: state, Error: reason, Unfinished: unfinished, FirstMs: t.first, TookMs: int(arg.TookMs), Steps: t.steps, TokensIn: t.in, TokensOut: t.out}
	if t.priced {
		ri.Cost = &t.cost
	}
	s.observeRun(ctx, ri)
	return ri
}

// loop asks the model, runs the tools it calls and asks again, until it
// answers or proposes an action. The run can be stopped (Stop, or the
// request going away): what was written so far is kept, marked as cut
// off, and the run is marked stopped. The turn's last allowed call, a
// call after its time or one over the context budget is the wrap-up
// (wrapup.go): an answer from what was found, never nothing.
func (s *Service) loop(ctx context.Context, tn turn, start time.Time, out Emit) error {
	// A turn not made by turnConfig.turn has no switches in it: refused
	// before anything is read, rather than run as the whole person.
	if !tn.made {
		return errTurnUnmade
	}
	ctx, untrack := s.stops.track(ctx, tn.run)
	defer untrack()
	// Tools of one step emit from several goroutines.
	var mu sync.Mutex
	emit := func(e TurnEvent) {
		mu.Lock()
		defer mu.Unlock()
		out(e)
	}
	bg := context.WithoutCancel(ctx)
	var totals runTotals
	end := func(state, reason string, waiting bool) {
		ri := s.finish(bg, tn.run, state, reason, "", totals, start)
		ri.Prompt, ri.Model = tn.prompt, tn.model.Name
		emit(TurnEvent{Type: "done", FirstMs: totals.first, Waiting: waiting, Run: &ri})
	}
	cites, err := s.loadCitations(ctx, tn.chatID, func(src ChatSource) { emit(TurnEvent{Type: "source", Source: &src}) })
	if err != nil {
		return err
	}
	if err := s.citeAttached(ctx, tn.p, cites, tn.attached); err != nil {
		return err
	}
	h := &historian{s: s, p: tn.p, as: tn.keep.person(tn.p), model: tn.model.Name, vision: tn.model.Vision, known: tn.model.Vision}
	pics := chatPictures{s: s, chat: tn.chatID, user: tn.p.ID}
	// silent: the model ended after its tools without a word (some models
	// do); it is asked once to answer from the results (wrapEmpty).
	silent := false
	for call := 0; ; call++ {
		rows, err := s.q.CopilotPath(ctx, tn.run)
		if err != nil {
			return s.broke(bg, ctx, tn, totals, start, err, end)
		}
		var extra []string
		if booksWanted(tn.open, tn.attached) {
			extra = append(extra, BooksGroup)
		}
		offer := offerFor(s.tools, rows, tn.settings, extra...)
		tn.question = lastQuestion(rows)
		tn.origin = originOf(s.tools, rows, cites, tn.document != nil)
		msgs, attached, err := h.history(ctx, rows, cites)
		if err != nil {
			return s.broke(bg, ctx, tn, totals, start, err, end)
		}
		shownTo(tn.origin, h.atts, cites, tn.open, tn.document, pageFor(tn.settings, tn.page))
		books, err := bookRule(ctx, cites, tn.open, tn.openNode, tn.attached)
		if err != nil {
			return s.broke(bg, ctx, tn, totals, start, err, end)
		}
		system := s.system(ctx, tn.p, tn.person, pageFor(tn.settings, tn.page), offer.Actions, attached) + documentRule(tn.document) + books
		msgs = append([]llm.Message{{Role: llm.RoleSystem, Content: system}}, msgs...)
		req := llm.Request{Model: tn.model.Name, Messages: msgs, Tools: offer.Tools}
		// The wrap-up keeps the tools declared (the same request
		// beginning, so the prompt cache holds) and may not call them.
		wrap := wrapReason(call, s.now().Sub(start), h.results)
		if wrap == "" && silent {
			wrap = wrapEmpty
		}
		if wrap != "" {
			req.Messages = append(req.Messages, llm.Message{Role: llm.RoleUser, Content: wrapUpText(wrap)})
			req.ToolChoice = llm.ToolsNone
		}
		var firstAt time.Time
		var partial, thought strings.Builder
		mark := func() {
			if firstAt.IsZero() {
				firstAt = s.now()
				if tn.first != nil {
					tn.first()
					tn.first = nil
				}
			}
		}
		stream := llm.Stream{
			Reasoning: func(t string) { mark(); thought.WriteString(t); emit(TurnEvent{Type: "reasoning", Text: t}) },
			Text:      func(t string) { mark(); partial.WriteString(t); emit(TurnEvent{Type: "text", Text: t}) },
		}
		resp, err := s.llm.Chat(ctx, req, stream)
		// A busy or briefly failing model is asked again, the same model
		// with the same request (never another model: no hidden
		// fallbacks), while nothing of its answer has come yet (Maintainer,
		// 2026-12-02: "No need for errors").
		for try := 0; err != nil && try < len(retryWaits) && transient(err) && partial.Len() == 0 && thought.Len() == 0 && ctx.Err() == nil; try++ {
			select {
			case <-ctx.Done():
			case <-time.After(retryWaits[try]):
				resp, err = s.llm.Chat(ctx, req, stream)
			}
		}
		if !firstAt.IsZero() && totals.first == 0 {
			totals.first = int(firstAt.Sub(start).Milliseconds())
		}
		if err != nil {
			if ctx.Err() != nil {
				// Stopped: what was written is kept, as written, marked
				// cut off so Continue carries it on.
				if partial.Len() > 0 || thought.Len() > 0 {
					if _, err := s.q.AddCopilotMessage(bg, store.AddCopilotMessageParams{ChatID: tn.chatID, RunID: &tn.run, Role: "assistant",
						Content: partial.String(), Reasoning: thought.String(), ToolCalls: []byte("[]"), Model: tn.model.Name, Note: noteCut,
						FirstMs: firstMs(totals.first)}); err != nil {
						return err
					}
				}
				end("stopped", "", false)
				return nil
			}
			return s.failed(bg, ctx, tn, totals, start, err, emit, end)
		}
		s.price(bg, &tn.model)
		totals.add(tn.model, resp.Usage)
		if wrap != "" {
			return s.wrapped(bg, tn, rows, resp, wrap, totals, start, emit)
		}
		if len(resp.Message.ToolCalls) == 0 && strings.TrimSpace(resp.Message.Content) == "" && call > 0 && !silent {
			silent = true // not stored: the next call asks for the answer
			continue
		}
		calls := make([]storedCall, len(resp.Message.ToolCalls))
		for i, tc := range resp.Message.ToolCalls {
			calls[i] = storedCall(tc)
		}
		raw, _ := json.Marshal(calls)
		if _, err := s.q.AddCopilotMessage(bg, store.AddCopilotMessageParams{ChatID: tn.chatID, RunID: &tn.run, Role: "assistant", Content: resp.Message.Content,
			Reasoning: resp.Message.Reasoning, ToolCalls: raw, Model: tn.model.Name, FirstMs: firstMs(totals.first)}); err != nil {
			return err
		}
		if len(calls) == 0 {
			end("done", "", false)
			return nil
		}
		waiting, err := s.step(ctx, tn, cites, pics, calls, emit)
		if err != nil {
			return s.broke(bg, ctx, tn, totals, start, err, end)
		}
		if ctx.Err() != nil {
			end("stopped", "", false)
			return nil
		}
		if waiting {
			end("waiting", "", true)
			return nil
		}
	}
}

// wrapped stores the wrap-up's answer and ends the run as done but
// unfinished (why: reason), so the chat offers to go on; after a silent
// end (wrapEmpty) it is simply done. Tool calls the
// model made anyway are dropped; an empty answer gets Hearth's own line
// naming where the turn looked (lookedIn), streamed like the model's.
func (s *Service) wrapped(bg context.Context, tn turn, rows []store.CopilotPathRow, resp llm.Response, reason string, totals runTotals, start time.Time, emit Emit) error {
	text := resp.Message.Content
	if strings.TrimSpace(text) == "" {
		text = s.lookedIn(rows)
		emit(TurnEvent{Type: "text", Text: text})
	}
	unfinished := reason
	if reason == wrapEmpty {
		unfinished = "" // it had finished looking
	}
	if _, err := s.q.AddCopilotMessage(bg, store.AddCopilotMessageParams{ChatID: tn.chatID, RunID: &tn.run, Role: "assistant", Content: text,
		Reasoning: resp.Message.Reasoning, ToolCalls: []byte("[]"), Model: tn.model.Name, Note: unfinished, FirstMs: firstMs(totals.first)}); err != nil {
		return err
	}
	ri := s.finish(bg, tn.run, "done", "", unfinished, totals, start)
	ri.Prompt, ri.Model = tn.prompt, tn.model.Name
	emit(TurnEvent{Type: "done", FirstMs: totals.first, Run: &ri})
	return nil
}

// price fills in a model's prices from the proxy's list, after its answer
// (never in front of the first word): a model the list names no price
// for costs "unknown", not nothing.
func (s *Service) price(ctx context.Context, m *llm.ModelInfo) {
	if m.CostIn != 0 || m.CostOut != 0 {
		return
	}
	if info, ok, err := s.llm.Info(ctx, m.Name); err == nil && ok {
		m.CostIn, m.CostOut = info.CostIn, info.CostOut
	}
}

func firstMs(ms int) *int32 {
	if ms == 0 {
		return nil
	}
	return new(int32(ms))
}

// broke ends a run that a stop or a server error cut short: stopped when
// the person stopped it, failed otherwise (the error goes on up).
func (s *Service) broke(bg, ctx context.Context, tn turn, t runTotals, start time.Time, err error, end func(string, string, bool)) error {
	if ctx.Err() != nil {
		end("stopped", "", false)
		return nil
	}
	s.finish(bg, tn.run, "failed", "Hearth could not go on with this answer", "", t, start)
	return err
}

// retryWaits are the pauses before asking a busy model again.
var retryWaits = []time.Duration{time.Second, 3 * time.Second}

// transient says whether a model call may work if asked again: the model
// busy (429), its server failing for a moment (500 to 504), or the
// connection dropped before an answer.
func transient(err error) bool {
	var me *llm.Error
	if errors.As(err, &me) {
		return me.Status == 429 || (me.Status >= 500 && me.Status <= 504)
	}
	return true
}

// modelTrouble is what the person reads when the model could not answer,
// in plain words by its kind: never the provider's own message, which is
// in the log (the reason, for admins).
func modelTrouble(status int) string {
	switch {
	case status == 401 || status == 403:
		return "The model refused Hearth's key. An admin can check it in Administration, Copilot, or you can choose another model."
	case status == 402:
		return "The model's account has run out of credit. An admin can add credit, or you can choose another model."
	case status == 404 || status == 400:
		return "This model cannot answer this chat. Choose another model and ask again."
	case status == 413:
		return "This chat is too long for the model. Start a new chat, or choose a model that reads more."
	case status == 429:
		return "The model is busy. Ask again in a moment, or choose another model."
	}
	return "The model could not answer just now. Ask again, or choose another model."
}

// failed reports a model failure in the stream (the person sees the
// reason) rather than as an error answer, which the stream has already
// started past, and records it on the run, so the chat shows it when
// opened again.
func (s *Service) failed(bg, ctx context.Context, tn turn, t runTotals, start time.Time, err error, emit Emit, end func(string, string, bool)) error {
	var me *llm.Error
	if errors.As(err, &me) {
		s.log.WarnContext(ctx, "copilot: model failed", "status", me.Status, "reason", me.Reason)
		reason := modelTrouble(me.Status)
		emit(TurnEvent{Type: "error", Error: reason})
		end("failed", reason, false)
		return nil
	}
	s.finish(bg, tn.run, "failed", "The model could not be reached", "", t, start)
	return err
}

// step runs one answer's tool calls: an action's proposal is made and
// stored for the person to decide; the reads run together through the
// runner (side by side, each under its own time limit), each step line
// updated as its call ends. Every call gets its result stored, a
// failure's too, since the model's next request must answer every call;
// a step stopped part way stores the results that had come, and the
// calls cut short read as such (historian.go). waiting: an action waits
// for the person.
func (s *Service) step(ctx context.Context, tn turn, cites *citations, pics tool.Pictures, calls []storedCall, emit Emit) (bool, error) {
	results := make([]*tool.Outcome, len(calls))
	waiting := false
	var reads []tool.Pending
	var readAt []int
	var lines []ToolStep
	for i, tc := range calls {
		t, ok := s.tools.Offered(tc.Name, tn.settings)
		if !ok {
			// A tool one of the person's switches keeps out says which.
			results[i] = &tool.Outcome{State: "failed", Text: s.tools.NotOffered(tc.Name, tn.settings), Note: "no such tool"}
			continue
		}
		// No arguments at all (some models send "" for a tool without
		// any) are none, not an error.
		var args tool.Args
		if strings.TrimSpace(tc.Args) != "" && json.Unmarshal([]byte(tc.Args), &args) != nil {
			results[i] = &tool.Outcome{State: "failed", Text: "Could not: the arguments were not JSON.", Note: "bad arguments"}
			continue
		}
		if args == nil {
			args = tool.Args{}
		}
		// Each call reads Files as the person the switches leave (keepOut),
		// with its own record of what was kept from it.
		p := tool.Pending{Tool: t, Call: &tool.Call{Person: tn.keep.person(tn.p), Args: args, Model: tn.model.Name, Settings: tn.settings, Sources: cites,
			Chat: turnChat{s: s, run: tn.run, cites: cites}, Pictures: pics, Pages: chatPages{s: s, chat: tn.chatID, user: tn.p.ID}, Open: defaultBook(tn.open, tn.attached),
			Origin: tn.origin,
			Presentations: chatPresentations{s: s, chat: tn.chatID, user: tn.p.ID, model: tn.model.Name, author: tn.p.Name,
				imageModel: tn.settings[SettingImageModel], question: tn.question}}}
		if t.Kind == tool.Action {
			prop, refused, err := s.run.Propose(ctx, p)
			if err != nil {
				return false, err
			}
			if refused != nil {
				results[i] = refused
				st := stepOf(t, tc.ID, args, "failed")
				st.Note = refused.Note
				emit(TurnEvent{Type: "step", Step: &st})
				continue
			}
			if err := s.propose(ctx, tn, tc, p, prop, emit); err != nil {
				return false, err
			}
			waiting = true
			continue
		}
		// A read that could carry text out of Hearth or keep it for later
		// chats waits for the person when the text may not be theirs
		// (tool.Hold): the same card as an action, and nothing runs
		// before their Confirm.
		if t.Hold != nil {
			if prop, held := t.Hold(p.Call); held {
				if err := s.propose(ctx, tn, tc, p, prop, emit); err != nil {
					return false, err
				}
				waiting = true
				continue
			}
		}
		st := stepOf(t, tc.ID, args, "running")
		emit(TurnEvent{Type: "step", Step: &st})
		reads, readAt, lines = append(reads, p), append(readAt, i), append(lines, st)
	}
	if len(reads) > 0 {
		outs, err := s.run.Read(ctx, reads, tn.lim, func(j int, o tool.Outcome) {
			st := lines[j]
			st.State, st.Note, st.View = o.State, o.Note, o.View
			emit(TurnEvent{Type: "step", Step: &st})
		})
		for j, o := range outs {
			if o.State != "" {
				results[readAt[j]] = &o
			}
		}
		if err != nil {
			// Stopped part way: what the calls that finished found is
			// kept, so going on (Continue) does not search it again; the
			// rest read as cut short (historian.go).
			if err := s.store(context.WithoutCancel(ctx), tn, calls, results); err != nil {
				s.log.ErrorContext(ctx, "copilot: keep a stopped step's results", "run", tn.run, "err", err)
			}
			return false, err
		}
	}
	return waiting, s.store(context.WithoutCancel(ctx), tn, calls, results)
}

// propose keeps a call as a proposal for the person to decide (an
// action, or a read that is held) and shows its card.
func (s *Service) propose(ctx context.Context, tn turn, tc storedCall, p tool.Pending, prop tool.Proposal, emit Emit) error {
	argsRaw, _ := json.Marshal(p.Call.Args)
	fields, _ := json.Marshal(prop.Fields)
	a, err := s.q.AddCopilotAction(ctx, store.AddCopilotActionParams{ChatID: tn.chatID, RunID: &tn.run, ToolCallID: tc.ID, Tool: tc.Name, Args: argsRaw,
		Summary: prop.Summary, Fields: fields})
	if err != nil {
		return err
	}
	av := s.actionView(a)
	emit(TurnEvent{Type: "action", Action: &av})
	return nil
}

// store keeps a step's results, each under its call (nil: none, an
// action waiting or a call cut short).
func (s *Service) store(bg context.Context, tn turn, calls []storedCall, results []*tool.Outcome) error {
	for i, r := range results {
		if r == nil {
			continue
		}
		if _, err := s.q.AddCopilotMessage(bg, store.AddCopilotMessageParams{ChatID: tn.chatID, RunID: &tn.run, Role: "tool", Content: r.Text, ToolCalls: []byte("[]"),
			ToolCallID: calls[i].ID, ToolName: calls[i].Name, Note: r.Note, View: r.View, Pictures: r.Pictures}); err != nil {
			return err
		}
	}
	return nil
}

func nonZero(n int64) *int64 {
	if n == 0 {
		return nil
	}
	return &n
}
