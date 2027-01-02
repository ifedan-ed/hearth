package office

import (
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/kv"
)

// Access that ends while a document is open. The engine asks Hearth at the
// open and at a save, and in between lets everybody in the document type;
// what they type is saved by whoever saves next. So when a share ends or
// gives less, the people whose open editor rested on it are taken out of it
// at once: the engine is told to drop them, and their page says so.
//
// Whom a share reached (a folder's, a team's, one shared on) is not worked
// out: the tokens in use are few, and each is asked what it may do now.
//
// What they typed before is saved right after: Hearth asks the engine to.
// The engine saves with the token of whoever typed last, and renews the
// document's lock with that of whoever opened it last, which may be theirs.
// So an ended token still answers for that and nothing else (Authorize), in
// the name of the person who had shared the document with them: it saves for
// lastSaves, and holds the lock for its life. When the last editor leaves
// and nobody typed since, the engine saves once more with it: that is
// answered without writing, as the file has it (PutFile). Refused, the
// engine would put the document aside and open that copy the next time.

// EventEnded tells an open editor's page that its access ended (named as the
// events beside it on the page's list, which is on the first page: bytes).
const EventEnded = "files.ended"

// Ended is what the page is told.
type Ended struct {
	File int64 `json:"file"`
	// View: the document can still be read, only not changed.
	View bool `json:"view"`
}

// lastWords is how long a page that was told has to send the engine what was
// typed before (the editor holds a few seconds of it), and to close. It
// takes no typing meanwhile. The drop after it is for a page that did not
// hear.
const lastWords = 2 * time.Second

// lastSaves is how long after the end the engine may still save with the
// token. The drop is only a word to the person's browser: one that was
// tampered with could stay and type on.
const lastSaves = time.Minute

// endWait bounds the whole look at the open tokens.
const endWait = time.Minute

// openKey is the set of the tokens' keys, by when each ends for good.
const openKey = kv.Prefix + "office:open"

// AccessEnded is called after a share made by maker was removed or gives
// less, or somebody left a team or a group or had their account disabled
// (maker 0: the file's owner stands in, or for a space's file somebody else
// who is editing it). It returns at once: nobody's click waits for the
// engine.
func (s *Service) AccessEnded(maker int64) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), endWait)
		defer cancel()
		if err := s.endAccess(ctx, maker); err != nil {
			s.log.WarnContext(ctx, "office: open documents not checked after a share ended", "err", err)
		}
	}()
}

// endAccess looks at every token in use and ends those whose person may no
// longer do what the token was made for.
func (s *Service) endAccess(ctx context.Context, maker int64) error {
	now := itoa(s.now().UnixMilli())
	if err := s.kv.Do(ctx, s.kv.B().Zremrangebyscore().Key(openKey).Min("-inf").Max(now).Build()).Error(); err != nil {
		return err
	}
	keys, err := s.kv.Do(ctx, s.kv.B().Zrange().Key(openKey).Min("0").Max("-1").Build()).AsStrSlice()
	if err != nil || len(keys) == 0 {
		return err
	}
	set, err := s.current(ctx)
	if err != nil || set.ready() != nil {
		return err
	}
	found, err := valkey.MGet(s.kv, ctx, keys)
	if err != nil {
		return err
	}
	type gone struct {
		key  string
		g    Grant
		view bool // may still read it
	}
	var ended []gone
	editing := map[int64]int64{} // a file and somebody who goes on in it
	for _, key := range keys {
		var g Grant
		m := found[key]
		raw, err := m.AsBytes()
		if err != nil || json.Unmarshal(raw, &g) != nil || g.EndedAt != 0 {
			// Lapsed, or ended already.
			_ = s.kv.Do(ctx, s.kv.B().Zrem().Key(openKey).Member(key).Build()).Error()
			continue
		}
		a, err := s.reach(ctx, set, g)
		if err != nil {
			if _, refused := fault.As(err); !refused {
				// Not known: nobody is put out of a document for that.
				s.log.WarnContext(ctx, "office: an open document's access not checked", "file", g.FileID, "err", err)
				continue
			}
		} else if a.CanWrite || !g.Write {
			if a.CanWrite && g.UserID != 0 {
				editing[g.FileID] = g.UserID
			}
			continue
		}
		ended = append(ended, gone{key, g, err == nil})
	}
	drop := map[int64][]string{}
	for _, e := range ended {
		g, who := e.g, userIDOf(&e.g)
		if err := s.end(ctx, e.key, g, cmp.Or(maker, s.homeOf(ctx, g.FileID), editing[g.FileID])); err != nil {
			s.log.WarnContext(ctx, "office: an access token was not ended", "file", g.FileID, "err", err)
		}
		if g.Write {
			drop[g.FileID] = append(drop[g.FileID], who)
		}
		s.tellEnded(ctx, g, who, e.view)
	}
	if len(drop) == 0 || len(s.jwtSecret) == 0 {
		return nil
	}
	select {
	case <-time.After(lastWords):
	case <-ctx.Done():
	}
	for file, who := range drop {
		// The engine knows people by the id CheckFileInfo gave it.
		if code, err := s.command(ctx, set, map[string]any{"c": "drop", "key": itoa(file), "users": who}); err != nil || code != commandDone {
			s.log.WarnContext(ctx, "office: people without access not taken out of a document", "file", file, "engine_error", code, "err", err)
		}
		if code, err := s.askSave(ctx, set, file); err != nil || code != commandDone && code != commandNotOpen && code != commandNoChange {
			s.log.WarnContext(ctx, "office: not saved at once after an access ended; the engine saves when the last editor leaves", "file", file, "engine_error", code, "err", err)
		}
	}
	return nil
}

// homeOf is whose own files hold a file; 0 for a space's.
func (s *Service) homeOf(ctx context.Context, file int64) int64 {
	e, err := s.q.GetEntryByID(ctx, file)
	if err != nil {
		return 0
	}
	id, _ := files.HomeOwner(e.StorageKey)
	return id
}

// end marks a token's grant ended. Only one made for editing gets a name
// to save in (For): a reader has typed nothing.
func (s *Service) end(ctx context.Context, key string, g Grant, maker int64) error {
	g.EndedAt = s.now().UnixMilli()
	if g.Write {
		g.For = maker
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	left := max(1, (g.Expires-g.EndedAt)/1000)
	err = s.kv.Do(ctx, s.kv.B().Set().Key(key).Value(string(raw)).Xx().ExSeconds(left).Build()).Error()
	if valkey.IsValkeyNil(err) {
		// Lapsed meanwhile.
		return nil
	}
	return err
}

// tellEnded tells the page: a person's by their event stream, a link's
// visitor's by the one it holds while the document is open (VisitorEnded).
func (s *Service) tellEnded(ctx context.Context, g Grant, who string, view bool) {
	if s.hub == nil {
		return
	}
	var sessions []string
	if g.UserID == 0 {
		sessions = []string{who}
	}
	if err := s.hub.Publish(ctx, []int64{g.UserID}, sessions, EventEnded, Ended{File: g.FileID, View: view}); err != nil {
		s.log.WarnContext(ctx, "office: a page was not told that its access ended", "file", g.FileID, "err", err)
	}
}

// VisitorEnded is the stream of a link's visitor (user 0: nobody signed
// in), for the documents they opened through the link.
func (s *Service) VisitorEnded(shareID int64, visitor string) (*events.Sub, func()) {
	sub := s.hub.Subscribe(0, userIDOf(&Grant{ShareID: shareID, Visitor: visitor}))
	return sub, func() { s.hub.Unsubscribe(sub) }
}
