package notes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/kv"
)

// Live co-editing. The editors (Yjs on ProseMirror, in the browser) agree
// on a page by exchanging Yjs updates, which merge in any order. Hearth's
// server does not read them: it numbers each update, keeps it until an
// editor folds it into a saved state (SavePage), and passes it to every
// other tab that has the page open, through Hearth's one event stream.
// A tab that missed some (the stream dropped) asks for the updates after
// the last number it has. The Markdown file stays the truth: an editor
// saves it a moment after typing stops.

// ErrNotReady: the page has no co-editing state yet (an editor must
// start it first).
var ErrNotReady = fault.Conflict("not_ready", "Open the page again")

// maxUpdate bounds one update (a paste of a long text is tens of KB).
const maxUpdate = 4 << 20

// viewersKey holds who has a page open: a hash of session to viewer.
func viewersKey(id string) string { return kv.Prefix + "notes:viewers:" + id }

// viewerTTL is how long a tab counts as open after its last heartbeat.
const viewerTTL = 70 * time.Second

// NoteViewer is someone with the page open.
type NoteViewer struct {
	UserID  int64  `json:"userId"`
	Name    string `json:"name"`
	Session string `json:"-"`
	Seen    int64  `json:"-"`
	// Tab tells a person's own tabs apart (the session's first letters).
	Tab string `json:"tab"`
}

// viewerRow is a viewer as kept in Valkey.
type viewerRow struct {
	UserID int64  `json:"u"`
	Name   string `json:"n"`
	Seen   int64  `json:"t"`
}

// InitY stores the first co-editing state of a page, made by an editor
// from the document it loaded at etag. Only one first state is kept: a
// second tab that raced is told to load the page again.
func (s *Service) InitY(ctx context.Context, u files.User, id string, state []byte, etag string) error {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return err
	}
	if !canEdit(n) {
		return ErrReadOnly
	}
	if len(state) == 0 || len(state) > maxPage*4 {
		return fault.Invalid("bad_state", "No state")
	}
	done, err := s.q().InitNoteYState(ctx, store.InitNoteYStateParams{ID: id, Ystate: state, Etag: etag})
	if err != nil {
		return err
	}
	if done == 0 {
		return ErrNotReady
	}
	return nil
}

// PushUpdate numbers an editor's update, keeps it and passes it on to
// the other tabs with the page open.
func (s *Service) PushUpdate(ctx context.Context, u files.User, session, id string, data []byte) (int64, error) {
	_, n, err := s.pageAt(ctx, u, id)
	if err != nil {
		return 0, err
	}
	if !canEdit(n) {
		return 0, ErrReadOnly
	}
	if len(data) == 0 || len(data) > maxUpdate {
		return 0, fault.Invalid("bad_update", "Empty or too large")
	}
	// The number and its update together or not at all: every tab waits for
	// a number that is missing.
	var seq int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		var err error
		if seq, err = q.NextNoteSeq(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotReady
		} else if err != nil {
			return err
		}
		return q.AddNoteUpdate(ctx, store.AddNoteUpdateParams{PageID: id, Seq: seq, Data: data})
	})
	if err != nil {
		return 0, err
	}
	// The sender's session too: every tab of a browser has the same one. A
	// Yjs update taken in twice changes nothing.
	s.tellViewers(ctx, id, "notes.update", map[string]any{"page": id, "seq": seq, "data": data})
	return seq, nil
}

// NoteUpdate is one numbered co-editing update.
type NoteUpdate struct {
	Seq  int64  `json:"seq"`
	Data []byte `json:"data"`
}

// UpdatesAfter are the updates after seq, for a tab that missed some.
func (s *Service) UpdatesAfter(ctx context.Context, u files.User, id string, after int64) ([]NoteUpdate, int64, error) {
	if _, _, err := s.pageAt(ctx, u, id); err != nil {
		return nil, 0, err
	}
	q := s.q()
	y, err := q.NoteYState(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	if after < y.Yseq {
		// Folded into the state already: the tab must load the page.
		return nil, y.Yseq, ErrNotReady
	}
	rows, err := q.NoteUpdatesAfter(ctx, store.NoteUpdatesAfterParams{PageID: id, After: after})
	if err != nil {
		return nil, 0, err
	}
	out := make([]NoteUpdate, 0, len(rows))
	for _, r := range rows {
		out = append(out, NoteUpdate{Seq: r.Seq, Data: r.Data})
	}
	return out, y.Ylast, nil
}

// Join marks a tab as having the page open (called again every half
// minute while it is) and answers who else has it open.
func (s *Service) Join(ctx context.Context, u files.User, name, session, id string) ([]NoteViewer, error) {
	if _, _, err := s.pageAt(ctx, u, id); err != nil {
		return nil, err
	}
	v, _ := json.Marshal(viewerRow{UserID: u.ID, Name: name, Seen: time.Now().Unix()})
	key := viewersKey(id)
	cmds := valkey.Commands{
		s.kv.B().Hset().Key(key).FieldValue().FieldValue(session, string(v)).Build(),
		s.kv.B().Expire().Key(key).Seconds(int64(viewerTTL.Seconds())).Build(),
	}
	for _, r := range s.kv.DoMulti(ctx, cmds...) {
		if err := r.Error(); err != nil {
			return nil, err
		}
	}
	all := s.viewers(ctx, id)
	s.tellViewers(ctx, id, "notes.presence", map[string]any{"page": id, "viewers": publicViewers(all)})
	return publicViewers(all), nil
}

// Leave marks a tab as having closed the page.
func (s *Service) Leave(ctx context.Context, u files.User, session, id string) error {
	if _, _, err := s.pageAt(ctx, u, id); err != nil {
		return err
	}
	if err := s.kv.Do(ctx, s.kv.B().Hdel().Key(viewersKey(id)).Field(session).Build()).Error(); err != nil {
		return err
	}
	all := s.viewers(ctx, id)
	s.tellViewers(ctx, id, "notes.presence", map[string]any{"page": id, "viewers": publicViewers(all)})
	// Another tab of the same browser may still have the page open, under
	// the session just taken off: it joins again.
	s.tell(ctx, id, []int64{u.ID}, []string{session}, "notes.presence", map[string]any{"page": id, "viewers": publicViewers(all), "left": true})
	return nil
}

func publicViewers(vs []NoteViewer) []NoteViewer {
	out := make([]NoteViewer, 0, len(vs))
	for _, v := range vs {
		h := sha256.Sum256([]byte(v.Session))
		v.Tab = hex.EncodeToString(h[:4])
		out = append(out, v)
	}
	return out
}

// viewers are the tabs with a page open, dropping those gone quiet.
func (s *Service) viewers(ctx context.Context, id string) []NoteViewer {
	m, err := s.kv.Do(ctx, s.kv.B().Hgetall().Key(viewersKey(id)).Build()).AsStrMap()
	if err != nil {
		return nil
	}
	cutoff := time.Now().Add(-viewerTTL).Unix()
	var out []NoteViewer
	var gone []string
	for sess, raw := range m {
		var r viewerRow
		if json.Unmarshal([]byte(raw), &r) != nil || r.Seen < cutoff {
			gone = append(gone, sess)
			continue
		}
		out = append(out, NoteViewer{UserID: r.UserID, Name: r.Name, Session: sess, Seen: r.Seen})
	}
	if len(gone) > 0 {
		_ = s.kv.Do(ctx, s.kv.B().Hdel().Key(viewersKey(id)).Field(gone...).Build()).Error()
	}
	return out
}

// tellViewers sends an event to every tab with the page open.
func (s *Service) tellViewers(ctx context.Context, id, typ string, data any) {
	if s.hub == nil || s.kv == nil {
		return
	}
	vs := s.viewers(ctx, id)
	users := map[int64]bool{}
	var uids []int64
	var sessions []string
	for _, v := range vs {
		sessions = append(sessions, v.Session)
		if !users[v.UserID] {
			users[v.UserID] = true
			uids = append(uids, v.UserID)
		}
	}
	if len(sessions) > 0 {
		s.tell(ctx, id, uids, sessions, typ, data)
	}
}

// tell sends an event about a page to the sessions named.
func (s *Service) tell(ctx context.Context, id string, uids []int64, sessions []string, typ string, data any) {
	if s.hub == nil {
		return
	}
	if err := s.hub.Publish(context.WithoutCancel(ctx), uids, sessions, typ, data); err != nil {
		s.log.WarnContext(ctx, "notes: event not sent", "type", typ, "page", id, "err", err)
	}
}

// SessionOf names a tab's session for presence: the browser session, or
// the app's.
func SessionOf(sessionID string, userID int64) string {
	if sessionID != "" {
		return sessionID
	}
	return "u" + strconv.FormatInt(userID, 10)
}
