package office

import (
	"context"
	"encoding/json"
	"time"

	"github.com/valkey-io/valkey-go"

	"hearth/internal/events"
	"hearth/internal/files"
	"hearth/internal/kv"
)

// EventCopy tells the page of an open editor that its Save Copy as made a
// file (Copy). The engine asks for a name and a format and hands the
// finished copy to Hearth's server; it says nothing of it to the page and
// has no folders to show. So the copy is made beside the document, and the
// page, told so, lets the person choose the folder in Hearth's own chooser
// and moves it there.
const EventCopy = "files.copy"

// Copy is a copy just made.
type Copy struct {
	// ID is the copy's file id: told twice, it is one copy.
	ID int64 `json:"id"`
	// Session is the end of the access token the copy was made with, so
	// only the tab it was made in asks where it goes.
	Session string `json:"session"`
	Path    string `json:"path"`
	// Name is the name asked for: the copy may have a number after it
	// here, where the name is taken, and none in another folder.
	Name string `json:"name"`
}

// copyKept: how long a tab's last copy is kept for its page to ask for. An
// event sent while the page's stream was down never came (LastCopy).
const copyKept = 5 * time.Minute

func copyKey(person int64, session string) string {
	return kv.Prefix + "office:copy:" + itoa(person) + ":" + session
}

// LastCopy is the copy last made in a tab, by the end of its access token;
// nil when there was none lately.
func (s *Service) LastCopy(ctx context.Context, person int64, session string) (*Copy, error) {
	raw, err := s.kv.Do(ctx, s.kv.B().Get().Key(copyKey(person, session)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Copy
	return &c, json.Unmarshal(raw, &c)
}

// SetHub gives the Service the event stream. Called at start-up only;
// without it copies stay beside their document.
func (s *Service) SetHub(h *events.Hub) { s.hub = h }

// copied tells the person's page of a copy they may move elsewhere. A
// link's visitor has no folders to choose from.
func (s *Service) copied(ctx context.Context, a *Access, n files.Node, name string) {
	if s.hub == nil || a.Person == nil || !n.Perm.Has(files.PermDelete) {
		return
	}
	end := a.Token[max(0, len(a.Token)-12):]
	ctx = context.WithoutCancel(ctx)
	c := Copy{ID: n.ID, Session: end, Path: n.Path, Name: name}
	raw, _ := json.Marshal(c)
	// Kept before it is told, so a page asking in between finds it.
	err := s.kv.Do(ctx, s.kv.B().Set().Key(copyKey(a.Person.ID, end)).Value(string(raw)).Ex(copyKept).Build()).Error()
	if told := s.hub.Publish(ctx, []int64{a.Person.ID}, nil, EventCopy, c); told != nil {
		err = told
	}
	if err != nil {
		s.log.WarnContext(ctx, "office: the page was not told of a copy", "file", n.ID, "err", err)
	}
}
