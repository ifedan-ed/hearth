package talk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/searchpage"
)

// What only a Standard room has, because the server can read it
// (docs/plans/talk-standard.md): messages the server writes itself (the
// Copilot's answers, bots, reminders), search across chats, and the
// Copilot reading the chat on the server.

// ErrNotStandard: the room is Encrypted, and what was asked needs a
// Standard one.
var ErrNotStandard = fault.New(409, "talk_not_standard", "Only a Standard chat can do that")

// Poster is who a message the server writes is from: a kind ("copilot",
// "webhook", "bot", "command") and the name shown (a bot's own; the
// Copilot's is "Copilot").
type Poster struct {
	Bot  string
	Name string
}

// Post writes a message into a Standard room as the server, from p: kind
// 1 (written, ref its thread's root or 0) or 5 (a notice). payload is the
// message's fields besides v, bot and botName, which Post sets. The
// sender is 0; the room's members get it as any message.
func (s *Service) Post(ctx context.Context, room int64, p Poster, kind int16, ref int64, payload map[string]any) (Sent, error) {
	r, err := store.New(s.d.Pool).TalkRoom(ctx, room)
	if err != nil {
		return Sent{}, orNoRoomIfMissing(err)
	}
	if !r.Standard {
		return Sent{}, ErrNotStandard
	}
	body := map[string]any{}
	for k, v := range payload {
		body[k] = v
	}
	body["v"], body["bot"], body["botName"] = 1, p.Bot, p.Name
	b, err := json.Marshal(body)
	if err != nil {
		return Sent{}, err
	}
	client := make([]byte, 16)
	_, _ = rand.Read(client)
	m := PlainMessage(Head{Kind: kind, Room: room, Ref: ref, Client: client}, b)
	pl, ok := ParsePlain(m)
	if !ok {
		return Sent{}, ErrBadMessage
	}
	return s.sendPlain(ctx, 0, true, pl, m)
}

// IsStandard says whether a room is Standard (one statement).
func (s *Service) IsStandard(ctx context.Context, room int64) (bool, error) {
	r, err := store.New(s.d.Pool).TalkRoom(ctx, room)
	if err != nil {
		return false, orNoRoomIfMissing(err)
	}
	return r.Standard, nil
}

// Found is one message a search found.
type Found struct {
	Room     int64  `json:"room"`
	RoomKind string `json:"roomKind"`
	RoomName string `json:"roomName"`
	// Seq is the message to show (an edit's: the message it changed);
	// Thread its thread's root when it is a reply in one.
	Seq    int64     `json:"seq"`
	Thread int64     `json:"thread,omitempty"`
	Sender int64     `json:"sender"`
	At     time.Time `json:"at"`
	// Snippet is the words around the match, the matched ones between <<
	// and >>.
	Snippet string `json:"snippet"`
}

var searchWord = regexp.MustCompile(`[\p{L}\p{N}]+`)

// searchQuery is what a person typed as a text query: every word, the
// last also as a beginning (finding while typing).
func searchQuery(q string) string {
	words := searchWord.FindAllString(strings.ToLower(q), 12)
	for i, w := range words {
		words[i] = w + ":*"
	}
	return strings.Join(words, " & ")
}

// Search finds messages holding every word in the person's Standard
// rooms (only room, when not 0), newest first, a page from at. Encrypted
// rooms are searched on the device; the server cannot read them.
func (s *Service) Search(ctx context.Context, user, room int64, q string, limit, at int) ([]Found, int, bool, error) {
	tq := searchQuery(q)
	if tq == "" || at > searchpage.MaxOffset {
		return []Found{}, 0, false, nil
	}
	rows, err := store.New(s.d.Pool).TalkSearch(ctx, store.TalkSearchParams{UserID: user, Query: tq, RoomID: room, Off: int32(at), Lim: int32(limit + 1)})
	if err != nil {
		return nil, 0, false, err
	}
	out := make([]Found, 0, len(rows))
	for i, r := range rows {
		if i == limit {
			break
		}
		f := Found{Room: r.RoomID, RoomKind: r.RoomKind, RoomName: r.RoomName, Seq: r.Target, Sender: r.SenderID, At: r.CreatedAt, Snippet: r.Snippet}
		if r.Kind == KindMessage && r.Ref > 0 {
			f.Thread = r.Ref
		}
		out = append(out, f)
	}
	return out, at + len(out), len(rows) > limit, nil
}

// ChatLine is one message of a Standard room as the Copilot reads it.
type ChatLine struct {
	From string
	At   time.Time
	Text string
}

// RecentLines reads a Standard room's last written messages up to seq
// (0: the newest), oldest first, as text with each writer's name, edits
// applied and deleted messages left out: what the Copilot reads of the
// chat, for user, without what they deleted with the chat. At most limit
// messages.
func (s *Service) RecentLines(ctx context.Context, user, room, upto int64, limit int) ([]ChatLine, error) {
	q := store.New(s.d.Pool)
	if upto <= 0 {
		upto = 1 << 62
	}
	// Edits and deletions come among the messages: read a little more.
	rows, err := q.TalkRecentPlain(ctx, store.TalkRecentPlainParams{RoomID: room, UserID: user, Upto: upto, Lim: int32(limit * 2)})
	if err != nil {
		return nil, err
	}
	// A deletion or an edit counts only from the message's own writer
	// (TalkSend stores no other; held here too, so nothing read to the
	// Copilot depends on that alone): kept by the message and its sender.
	type by struct{ seq, sender int64 }
	gone, edited := map[by]bool{}, map[by]string{}
	var ids []int64
	type line struct {
		seq, sender int64
		at          time.Time
		b           Body
	}
	var kept []line
	for _, r := range rows {
		pl, ok := ParsePlain(r.Body)
		if !ok {
			continue
		}
		b := ReadBody(pl.Payload)
		switch r.Kind {
		case KindDelete:
			gone[by{r.Ref, r.SenderID}] = true
		case KindEdit:
			// Newest first: the first edit seen is the last made.
			if _, ok := edited[by{r.Ref, r.SenderID}]; !ok {
				edited[by{r.Ref, r.SenderID}] = b.Text
			}
		default:
			own := by{r.Seq, r.SenderID}
			if gone[own] || len(kept) == limit {
				continue
			}
			if t, ok := edited[own]; ok {
				b.Text = t
			}
			kept = append(kept, line{r.Seq, r.SenderID, r.CreatedAt, b})
			if r.SenderID > 0 {
				ids = append(ids, r.SenderID)
			}
		}
	}
	names := map[int64]string{}
	if len(ids) > 0 {
		people, err := q.TalkNames(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, p := range people {
			names[p.ID] = displayName(p.DisplayName, p.Username)
		}
	}
	out := make([]ChatLine, 0, len(kept))
	for i := len(kept) - 1; i >= 0; i-- {
		l := kept[i]
		from := Writer(l.sender, l.b, names[l.sender])
		text := strings.TrimSpace(strings.Join([]string{l.b.Title, l.b.Text}, " "))
		if text == "" {
			if w := Words(KindMessage, mustJSON(l.b)); w != nil {
				text = *w
			}
		}
		if text != "" {
			out = append(out, ChatLine{From: from, At: l.at, Text: text})
		}
	}
	return trimLines(out), nil
}

// trimLines keeps the newest lines within the Copilot's bound, each cut
// to copilotLine characters.
func trimLines(lines []ChatLine) []ChatLine {
	total := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if r := []rune(lines[i].Text); len(r) > copilotLine {
			lines[i].Text = string(r[:copilotLine])
		}
		total += len(lines[i].Text)
		if total > copilotChars {
			return lines[i+1:]
		}
	}
	return lines
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// MessageText is one Standard room message's text and its writer's name
// as Writer gives it (a draft reply's subject).
func (s *Service) MessageText(ctx context.Context, room, seq int64) (ChatLine, error) {
	q := store.New(s.d.Pool)
	r, err := q.TalkMessageAt(ctx, store.TalkMessageAtParams{RoomID: room, Seq: seq})
	if db.NotFound(err) {
		return ChatLine{}, ErrBadMessage
	}
	if err != nil {
		return ChatLine{}, err
	}
	if r.Kind == kindExpired {
		return ChatLine{}, ErrNoMessage
	}
	pl, ok := ParsePlain(r.Body)
	if !ok {
		return ChatLine{}, ErrNotStandard
	}
	b := ReadBody(pl.Payload)
	member := ""
	if r.SenderID > 0 {
		people, err := q.TalkNames(ctx, []int64{r.SenderID})
		if err != nil {
			return ChatLine{}, err
		}
		if len(people) == 1 {
			member = displayName(people[0].DisplayName, people[0].Username)
		}
	}
	return ChatLine{From: Writer(r.SenderID, b, member), At: r.CreatedAt, Text: b.Text}, nil
}

// The Copilot in a Standard room. The server can read the chat, so it
// answers by itself: a member's message that starts "@Copilot" in a room
// the Copilot is let into is answered by a job (CopilotKind), which reads
// the chat up to the question, asks the Copilot as the member who asked
// (their model, the organisation's AI policy, through the model proxy
// only) and writes the answer into the room as the Copilot's. Nothing of
// the chat is kept or logged outside the room.

// CopilotKind is the job that answers "@Copilot" in a Standard room.
const CopilotKind = "talk.copilot"

// CopilotLines and copilotChars are how much of the chat the Copilot
// reads for an answer: the most its one call takes (internal/copilot,
// MaxChatLines and its material's bound), newest kept.
const (
	CopilotLines = 50
	copilotChars = 40_000
	copilotLine  = 8_000
)

// Asker is what Talk asks of the Copilot: an answer to a member's
// question about the chat's lines, oldest first, its text streamed.
type Asker interface {
	AskChat(ctx context.Context, asker int64, question string, lines []ChatLine, text func(string)) (string, error)
}

var mentionsCopilot = regexp.MustCompile(`(?i)^\s*@copilot\b[\s,:]*`)

// copilotJob is an answer to make.
type copilotJob struct {
	Room  int64 `json:"room"`
	Seq   int64 `json:"seq"`
	Asker int64 `json:"asker"`
	// Root: the thread the question was asked in (0: the chat).
	Root int64 `json:"root,omitempty"`
}

// copilotAsked queues the Copilot's answer to a member's message that
// names it, when the room has the Copilot in. Only messages that name it
// cost a statement more.
func (s *Service) copilotAsked(ctx context.Context, h Head, payload []byte, seq int64) {
	if s.d.Jobs == nil || s.d.Asker == nil || h.Kind != KindMessage || h.Sender <= 0 || !mentionsCopilot.MatchString(ReadBody(payload).Text) {
		return
	}
	if err := s.CopilotOn(ctx, h.Room); err != nil {
		return
	}
	key := strconv.FormatInt(h.Room, 10) + ":" + strconv.FormatInt(seq, 10)
	if _, err := s.d.Jobs.Enqueue(ctx, CopilotKind, key, copilotJob{Room: h.Room, Seq: seq, Asker: h.Sender, Root: h.Ref}, time.Now()); err != nil {
		s.d.Log.WarnContext(ctx, "talk: copilot answer not queued", "room", h.Room, "err", err)
	}
}

// unlessRefused is err for a job to try again; nil when it is a refusal,
// which trying again does not change.
func unlessRefused(err error) error {
	if _, ok := fault.As(err); ok {
		return nil
	}
	return err
}

// CopilotJob answers one "@Copilot" question (the job's handler). The
// room's members see the Copilot typing while it answers; a refusal (the
// Copilot switched off since, the asker's limit) is said in the room as
// the Copilot's short line, so the question is never left hanging.
func (s *Service) CopilotJob(ctx context.Context, raw json.RawMessage) error {
	var j copilotJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return err
	}
	// Switched off since, or the message is gone: nothing to answer.
	if err := s.CopilotOn(ctx, j.Room); err != nil {
		return unlessRefused(err)
	}
	q, err := s.MessageText(ctx, j.Room, j.Seq)
	if err != nil {
		return unlessRefused(err)
	}
	lines, err := s.RecentLines(ctx, j.Asker, j.Room, j.Seq-1, CopilotLines)
	if err != nil {
		return err
	}
	members, err := store.New(s.d.Pool).TalkMemberIDs(ctx, j.Room)
	if err != nil {
		return err
	}
	s.publish(ctx, members, event{T: "typing", Room: j.Room, Bot: "copilot"})
	question := strings.TrimSpace(mentionsCopilot.ReplaceAllString(q.Text, ""))
	if question == "" {
		question = "Summarise the chat."
	}
	answer, err := s.d.Asker.AskChat(ctx, j.Asker, question, lines, func(string) {})
	payload := map[string]any{"for": j.Seq}
	if err != nil {
		// A refusal is said in the room; anything else (the model proxy
		// away) is tried again by the job.
		f, ok := fault.As(err)
		if !ok {
			return err
		}
		payload["text"], payload["failed"] = f.Message, true
	} else {
		payload["text"] = strings.TrimSpace(answer)
	}
	_, err = s.Post(ctx, j.Room, Poster{Bot: "copilot", Name: "Copilot"}, KindMessage, j.Root, payload)
	return err
}
