// Package typstlive is co-editing of Typst documents (docs/typst-v2.md,
// step 4): several people in one .typ file at once, each seeing the
// others' carets and selections, the server holding the text and writing
// the file.
//
// The same principles as Notes v2's live editing (docs/notes-v2.md, B1):
// the file is the truth and the server writes it, a moment after typing
// stops and when the last editor leaves, always as a new version in
// Files; the live state is a session with an epoch, dropped when nobody
// has the file open and it is written; an outside edit (a sync client,
// WebDAV) is merged into the live text, not lost.
//
// How the editors agree differs from Notes', because a .typ file is
// plain text and the server can read it: the server is the authority
// (CodeMirror's own collaboration model, @codemirror/collab). Each change
// an editor makes is a ChangeSet against a numbered version; the server
// takes it only when it was made against the newest version, applies it
// to its text in Go (text.go) and numbers it. An editor whose change
// lands late fetches what it missed, rebases its own changes over them
// (in the browser, the library's rebase) and sends them again. So the
// server never needs a CRDT to know the text: it has it, after every
// change, and writes it to the file as it is. A tab that was offline does
// the same when it is back, as long as the epoch it worked in is still
// open; after the epoch ends, its text is merged into the file's as text
// (Merge3), never applied as stale changes.
package typstlive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/kv"
)

// Refusals the editor acts on.
var (
	// ErrBehind: the change was made against an older version; fetch the
	// updates after it, rebase, send again.
	ErrBehind = fault.Conflict("live_behind", "Newer changes are waiting")
	// ErrEpoch: the live session this editor worked in has ended; its
	// text is merged as text (Rejoin).
	ErrEpoch = fault.Conflict("live_epoch", "The document was saved and reopened")
	ErrKind  = fault.Invalid("not_typst", "Only Typst documents are edited together here")
	ErrRead  = fault.New(403, "read_only", "You can read this document but not change it")
)

// Limits.
const (
	// MaxText is the largest document edited live (as Files' text editor).
	MaxText = 8 << 20
	// maxChange is the largest change one request carries (a paste).
	maxChange = 4 << 20
	// quiet is how long after the last change the file is written.
	quiet = 2 * time.Second
	// atMost is the longest the file goes unwritten while people type.
	atMost = 30 * time.Second
	// viewerTTL is how long an editor counts as there after its last
	// heartbeat.
	viewerTTL = 70 * time.Second
	// FlushKind is the job that writes the file.
	FlushKind = "typst.live_flush"
)

// Service is co-editing.
type Service struct {
	pool  *pgxpool.Pool
	q     *store.Queries
	files *files.Service
	hub   *events.Hub
	kv    valkey.Client
	jobs  *jobs.Runner
	log   *slog.Logger
}

// New returns the service.
func New(pool *pgxpool.Pool, f *files.Service, hub *events.Hub, kvc valkey.Client, j *jobs.Runner, log *slog.Logger) *Service {
	return &Service{pool: pool, q: store.New(pool), files: f, hub: hub, kv: kvc, jobs: j, log: log}
}

// Session is what an editor starts from.
type Session struct {
	Epoch   string `json:"epoch"`
	Version int64  `json:"version"`
	Text    string `json:"text"`
	// Editors are who else is in the document.
	Editors []Editor `json:"editors"`
}

// Update is one numbered change.
type Update struct {
	Version  int64  `json:"version" doc:"The version this change made"`
	ClientID string `json:"clientId"`
	Changes  Change `json:"changes" doc:"CodeMirror's ChangeSet as JSON"`
}

// Selection is a caret or selection, in UTF-16 positions of a version.
type Selection struct {
	Anchor int64 `json:"anchor"`
	Head   int64 `json:"head"`
}

// Editor is someone in the document, with where they are.
type Editor struct {
	ClientID string     `json:"clientId"`
	UserID   int64      `json:"userId"`
	Name     string     `json:"name"`
	Version  int64      `json:"version" doc:"The version Selection is in"`
	Sel      *Selection `json:"sel,omitempty"`
	session  string
	seen     int64
}

// document is the .typ file id names, as u sees it, and whether u may
// change it.
func (s *Service) document(ctx context.Context, u files.User, id int64) (files.Node, bool, error) {
	ns, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return files.Node{}, false, err
	}
	if len(ns) == 0 {
		return files.Node{}, false, files.ErrNotFound
	}
	n := ns[0]
	if n.IsDir || !strings.EqualFold(path.Ext(n.Name), ".typ") || n.Crypt != nil {
		return n, false, ErrKind
	}
	return n, n.Perm.Has(files.PermUpdate), nil
}

// lf is text with every line ended by one "\n", as the editor holds it:
// CodeMirror counts a line end as one character, so the positions in its
// changes fit no text that has "\r\n".
func lf(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// live is a document's session, its texts with the editor's line ends
// (one begun before readFile gave them so may still hold the file's).
func (s *Service) live(ctx context.Context, id int64) (store.TypstLive, error) {
	row, err := s.q.TypstLive(ctx, id)
	row.Text, row.BaseText = lf(row.Text), lf(row.BaseText)
	return row, err
}

// readFile is the file's text as u reads it, its line ends the editor's,
// with its etag.
func (s *Service) readFile(ctx context.Context, u files.User, p string) (string, string, error) {
	r, n, err := s.files.Read(ctx, u, p, 0, -1)
	if err != nil {
		return "", "", err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, MaxText+1))
	if err != nil {
		return "", "", err
	}
	if len(data) > MaxText {
		return "", "", fault.New(413, "too_large", "The document is too large to edit together")
	}
	return lf(string(bytes.ToValidUTF8(data, []byte("�")))), n.ETag, nil
}

func newEpoch() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Join opens the document's live session (starting one from the file
// when none is open: the server seeds it, once, so two tabs can never
// seed it twice) and marks the editor as there.
func (s *Service) Join(ctx context.Context, u files.User, name, session, clientID string, id int64) (Session, error) {
	n, canEdit, err := s.document(ctx, u, id)
	if err != nil {
		return Session{}, err
	}
	if len(s.editors(ctx, id)) == 0 {
		// Nobody is in it: what was left open (a closed tab) is written and
		// ended, and the file as it is now is the start.
		if err := s.Flush(ctx, u, id); err != nil {
			s.log.WarnContext(ctx, "typst live: the last session was not written", "file", id, "err", err)
		}
	}
	row, err := s.live(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		txt, etag, err := s.readFile(ctx, u, n.Path)
		if err != nil {
			return Session{}, err
		}
		if err := s.q.StartTypstLive(ctx, store.StartTypstLiveParams{FileID: id, Epoch: newEpoch(), Text: txt, BaseEtag: etag}); err != nil {
			return Session{}, err
		}
		row, err = s.live(ctx, id)
		if err != nil {
			return Session{}, err
		}
	} else if err != nil {
		return Session{}, err
	}
	eds, err := s.mark(ctx, u, name, session, clientID, id, row.Version, nil)
	if err != nil {
		return Session{}, err
	}
	if canEdit && row.Text != row.BaseText {
		// Not in the file yet: written soon, or this editor hears why not.
		if _, err := s.jobs.Enqueue(ctx, FlushKind, flushKey(id), flushJob{File: id, User: u.ID}, time.Now().Add(quiet)); err != nil {
			s.log.WarnContext(ctx, "typst live: flush not scheduled", "file", id, "err", err)
		}
	}
	return Session{Epoch: row.Epoch, Version: row.Version, Text: row.Text, Editors: eds}, nil
}

// Push takes the editor's changes, made against version in epoch. They
// are applied in order and numbered; the others are told.
func (s *Service) Push(ctx context.Context, u files.User, session, clientID string, id int64, epoch string, version int64, changes []Change) (int64, error) {
	_, canEdit, err := s.document(ctx, u, id)
	if err != nil {
		return 0, err
	}
	if !canEdit {
		return 0, ErrRead
	}
	size := 0
	for _, c := range changes {
		size += len(c)
	}
	if size > maxChange {
		return 0, fault.New(413, "too_large", "The change is too large")
	}
	var now int64
	var flushNow bool
	err = s.tx(ctx, func(q *store.Queries) error {
		row, err := q.LockTypstLive(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Epoch != epoch) {
			return ErrEpoch
		}
		if err != nil {
			return err
		}
		if version != row.Version {
			return ErrBehind
		}
		txt := lf(row.Text)
		for i, c := range changes {
			if txt, err = Apply(txt, c); err != nil {
				return fault.Invalid("bad_change", "The change does not fit the document")
			}
			if err := q.AddTypstLiveUpdate(ctx, store.AddTypstLiveUpdateParams{FileID: id, Version: row.Version + int64(i) + 1, ClientID: clientID, Changes: c}); err != nil {
				return err
			}
		}
		if len(txt) > MaxText {
			return fault.New(413, "too_large", "The document is too large to edit together")
		}
		now = row.Version + int64(len(changes))
		flushNow = time.Since(row.WrittenAt) > atMost
		return q.SetTypstLiveText(ctx, store.SetTypstLiveTextParams{FileID: id, Version: now, Text: txt})
	})
	if err != nil {
		return 0, err
	}
	s.tell(ctx, id, session, "typst.live", map[string]any{"file": id, "epoch": epoch, "version": now})
	at := time.Now().Add(quiet)
	if flushNow {
		at = time.Now()
	}
	if _, err := s.jobs.Enqueue(ctx, FlushKind, flushKey(id), flushJob{File: id, User: u.ID}, at); err != nil {
		s.log.WarnContext(ctx, "typst live: flush not scheduled", "file", id, "err", err)
	}
	return now, nil
}

// Pull is the updates after version in epoch.
func (s *Service) Pull(ctx context.Context, u files.User, id int64, epoch string, after int64) ([]Update, error) {
	if _, _, err := s.document(ctx, u, id); err != nil {
		return nil, err
	}
	row, err := s.q.TypstLive(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Epoch != epoch) {
		return nil, ErrEpoch
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.q.TypstLiveUpdatesAfter(ctx, store.TypstLiveUpdatesAfterParams{FileID: id, After: after})
	if err != nil {
		return nil, err
	}
	out := make([]Update, len(rows))
	for i, r := range rows {
		out[i] = Update{Version: r.Version, ClientID: r.ClientID, Changes: r.Changes}
	}
	return out, nil
}

// Rejoin merges the text of an editor whose epoch ended (a tab back from
// a long time offline) into the document: base is the text it last had
// from the server, mine what it has now. The merge is made as a change
// of the live text, so everyone gets it; the editor then starts again
// from the returned session.
func (s *Service) Rejoin(ctx context.Context, u files.User, name, session, clientID string, id int64, base, mine string) (Session, error) {
	_, canEdit, err := s.document(ctx, u, id)
	if err != nil {
		return Session{}, err
	}
	if !canEdit {
		return Session{}, ErrRead
	}
	if len(mine) > MaxText || len(base) > MaxText {
		return Session{}, fault.New(413, "too_large", "The document is too large to edit together")
	}
	sess, err := s.Join(ctx, u, name, session, clientID, id)
	if err != nil {
		return Session{}, err
	}
	merged := Merge3(base, mine, sess.Text)
	if merged == sess.Text {
		return sess, nil
	}
	v, err := s.Push(ctx, u, session, "server-merge", id, sess.Epoch, sess.Version, []Change{Diff(sess.Text, merged)})
	if errors.Is(err, ErrBehind) {
		// Someone typed meanwhile: start again from their text.
		return s.Rejoin(ctx, u, name, session, clientID, id, base, mine)
	}
	if err != nil {
		return Session{}, err
	}
	sess.Version, sess.Text = v, merged
	return sess, nil
}

// Presence records where an editor's caret and selection are (in
// version's positions) and tells the others; with sel nil it is a
// heartbeat.
func (s *Service) Presence(ctx context.Context, u files.User, name, session, clientID string, id, version int64, sel *Selection) ([]Editor, error) {
	if _, _, err := s.document(ctx, u, id); err != nil {
		return nil, err
	}
	return s.mark(ctx, u, name, session, clientID, id, version, sel)
}

// Leave marks an editor of u's as gone. When nobody is left, the file is
// written now and the session ends (flush).
func (s *Service) Leave(ctx context.Context, u files.User, clientID string, id int64) error {
	_, canEdit, err := s.document(ctx, u, id)
	if err != nil {
		return err
	}
	for _, e := range s.editors(ctx, id) {
		if e.ClientID == clientID && e.UserID != u.ID {
			return nil
		}
	}
	if err := s.kv.Do(ctx, s.kv.B().Hdel().Key(editorsKey(id)).Field(clientID).Build()).Error(); err != nil {
		return err
	}
	s.tell(ctx, id, "", "typst.presence", map[string]any{"file": id, "editors": s.editors(ctx, id)})
	if len(s.editors(ctx, id)) == 0 {
		if !canEdit {
			// The waiting flush stays its editor's, whose rights write it.
			return s.Flush(ctx, u, id)
		}
		_, err := s.jobs.Enqueue(ctx, FlushKind, flushKey(id), flushJob{File: id, User: u.ID}, time.Now())
		return err
	}
	return nil
}

// editorRow is an editor as kept in Valkey.
type editorRow struct {
	UserID  int64      `json:"u"`
	Name    string     `json:"n"`
	Session string     `json:"s"`
	Seen    int64      `json:"t"`
	Version int64      `json:"v"`
	Sel     *Selection `json:"sel,omitempty"`
}

func editorsKey(id int64) string { return kv.Prefix + "typst:editors:" + itoa(id) }
func flushKey(id int64) string   { return itoa(id) }
func itoa(n int64) string        { b, _ := json.Marshal(n); return string(b) }

// mark records the editor (and keeps its last selection when sel is nil)
// and tells everyone in the document who is there.
func (s *Service) mark(ctx context.Context, u files.User, name, session, clientID string, id, version int64, sel *Selection) ([]Editor, error) {
	key := editorsKey(id)
	if sel == nil {
		if raw, err := s.kv.Do(ctx, s.kv.B().Hget().Key(key).Field(clientID).Build()).ToString(); err == nil {
			var old editorRow
			if json.Unmarshal([]byte(raw), &old) == nil {
				sel, version = old.Sel, max(version, old.Version)
			}
		}
	}
	v, _ := json.Marshal(editorRow{UserID: u.ID, Name: name, Session: session, Seen: time.Now().Unix(), Version: version, Sel: sel})
	for _, r := range s.kv.DoMulti(ctx,
		s.kv.B().Hset().Key(key).FieldValue().FieldValue(clientID, string(v)).Build(),
		s.kv.B().Expire().Key(key).Seconds(int64(viewerTTL.Seconds())).Build()) {
		if err := r.Error(); err != nil {
			return nil, err
		}
	}
	eds := s.editors(ctx, id)
	s.tell(ctx, id, session, "typst.presence", map[string]any{"file": id, "editors": eds})
	return eds, nil
}

// editors are the editors in a document, dropping those gone quiet.
func (s *Service) editors(ctx context.Context, id int64) []Editor {
	m, err := s.kv.Do(ctx, s.kv.B().Hgetall().Key(editorsKey(id)).Build()).AsStrMap()
	if err != nil {
		return []Editor{}
	}
	cutoff := time.Now().Add(-viewerTTL).Unix()
	out := []Editor{}
	var gone []string
	for cid, raw := range m {
		var r editorRow
		if json.Unmarshal([]byte(raw), &r) != nil || r.Seen < cutoff {
			gone = append(gone, cid)
			continue
		}
		out = append(out, Editor{ClientID: cid, UserID: r.UserID, Name: r.Name, Version: r.Version, Sel: r.Sel, session: r.Session, seen: r.Seen})
	}
	if len(gone) > 0 {
		_ = s.kv.Do(ctx, s.kv.B().Hdel().Key(editorsKey(id)).Field(gone...).Build()).Error()
	}
	return out
}

// tell sends an event to every editor's tab (the sender's too: another
// tab of the same session may have the document open; a tab ignores news
// of a version it has).
func (s *Service) tell(ctx context.Context, id int64, _ string, typ string, data any) {
	var uids []int64
	var sessions []string
	seen := map[int64]bool{}
	for _, e := range s.editors(ctx, id) {
		sessions = append(sessions, e.session)
		if !seen[e.UserID] {
			seen[e.UserID] = true
			uids = append(uids, e.UserID)
		}
	}
	if len(sessions) == 0 {
		return
	}
	if err := s.hub.Publish(context.WithoutCancel(ctx), uids, sessions, typ, data); err != nil {
		s.log.WarnContext(ctx, "typst live: event not sent", "type", typ, "err", err)
	}
}

// flushJob names the document to write and whose rights write it.
type flushJob struct {
	File int64 `json:"file"`
	User int64 `json:"user"`
}

// FlushJob is the job kind that writes the live text to the file: as the
// person whose change scheduled it (users is how it finds them), only
// when the text differs, with If-Match on the version the session read,
// so an outside edit is never overwritten: it is merged (Merge3) and the
// merge made a change everyone gets. With nobody left in the document,
// the session ends after the write. A write that failed is tried again for
// about a day, and the editors are told ("typst.unsaved").
func (s *Service) FlushJob(user func(context.Context, int64) (files.User, error)) jobs.Kind {
	return jobs.Kind{Name: FlushKind, MaxAttempts: 33, Handler: func(ctx context.Context, raw json.RawMessage) error {
		var j flushJob
		if err := json.Unmarshal(raw, &j); err != nil {
			return err
		}
		u, err := user(ctx, j.User)
		if err != nil {
			return err
		}
		if err := s.Flush(ctx, u, j.File); err != nil {
			why := ""
			if f, ok := fault.As(err); ok {
				why = f.Message
			}
			s.tell(ctx, j.File, "", "typst.unsaved", map[string]any{"file": j.File, "message": why})
			return err
		}
		return nil
	}}
}

// Flush writes the live text to the file now (see FlushJob). As someone who
// may not change the file it writes nothing, and ends the session only when
// nobody is in it and it holds nothing unwritten.
func (s *Service) Flush(ctx context.Context, u files.User, id int64) error {
	row, err := s.live(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	n, canEdit, err := s.document(ctx, u, id)
	if err != nil {
		if errors.Is(err, files.ErrNotFound) {
			if _, err := s.q.GetEntryByID(ctx, id); !errors.Is(err, pgx.ErrNoRows) {
				// Only no longer this person's: what is unwritten waits for
				// the next who may change it.
				return err
			}
			// Deleted: the session ends with it.
			return s.q.EndTypstLive(ctx, store.EndTypstLiveParams{FileID: id, Epoch: row.Epoch, Version: row.Version})
		}
		return err
	}
	if !canEdit {
		if row.Text != row.BaseText || len(s.editors(ctx, id)) > 0 {
			return nil
		}
		return s.q.EndTypstLive(ctx, store.EndTypstLiveParams{FileID: id, Epoch: row.Epoch, Version: row.Version})
	}
	cur, etag, err := s.readFile(ctx, u, n.Path)
	if err != nil {
		return err
	}
	txt, version := row.Text, row.Version
	if etag != row.BaseEtag && cur != row.BaseText && cur != txt {
		// Changed outside the editor since the session read it: merge,
		// and give the editors the merge as a change.
		merged := Merge3(row.BaseText, txt, cur)
		if merged != txt {
			var pushErr error
			version, pushErr = s.Push(ctx, u, "", "server-merge", id, row.Epoch, row.Version, []Change{Diff(txt, merged)})
			if errors.Is(pushErr, ErrBehind) {
				// Someone typed meanwhile; the next flush merges.
				_, err := s.jobs.Enqueue(ctx, FlushKind, flushKey(id), flushJob{File: id, User: u.ID}, time.Now().Add(quiet))
				return err
			}
			if pushErr != nil {
				return pushErr
			}
			txt = merged
		}
		// The live text now holds what the file says: if the write below
		// fails, the next one does not merge the same change in again.
		if err := s.q.SetTypstLiveBase(ctx, store.SetTypstLiveBaseParams{FileID: id, BaseText: cur, BaseEtag: etag}); err != nil {
			return err
		}
	}
	newEtag := etag
	if txt != cur {
		out, _, err := s.files.Write(ctx, u, n.Path, strings.NewReader(txt), int64(len(txt)), files.WriteOptions{IfMatch: etag})
		if err != nil {
			if f, ok := fault.As(err); ok && f.Status == 412 {
				// Written outside between the read and the write: again.
				_, err := s.jobs.Enqueue(ctx, FlushKind, flushKey(id), flushJob{File: id, User: u.ID}, time.Now().Add(quiet))
				return err
			}
			return err
		}
		newEtag = out.ETag
	}
	if err := s.q.SetTypstLiveBase(ctx, store.SetTypstLiveBaseParams{FileID: id, BaseText: txt, BaseEtag: newEtag}); err != nil {
		return err
	}
	if len(s.editors(ctx, id)) == 0 {
		// Nobody left: the session ends (unless a change came in since
		// the text written); the next opening starts a new epoch from the
		// file.
		if err := s.q.EndTypstLive(ctx, store.EndTypstLiveParams{FileID: id, Epoch: row.Epoch, Version: version}); err != nil {
			return err
		}
	}
	s.tell(ctx, id, "", "typst.saved", map[string]any{"file": id, "version": version})
	return nil
}

func (s *Service) tx(ctx context.Context, fn func(q *store.Queries) error) error {
	t, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback(ctx) }()
	if err := fn(s.q.WithTx(t)); err != nil {
		return err
	}
	return t.Commit(ctx)
}
