package office

import (
	"context"

	"hearth/internal/events"
	"hearth/internal/files"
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
	// Session is the end of the access token the copy was made with, so
	// only the tab it was made in asks where it goes.
	Session string `json:"session"`
	Path    string `json:"path"`
	// Name is the name asked for: the copy may have a number after it
	// here, where the name is taken, and none in another folder.
	Name string `json:"name"`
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
	if err := s.hub.Publish(context.WithoutCancel(ctx), []int64{a.Person.ID}, nil, EventCopy, Copy{Session: end, Path: n.Path, Name: name}); err != nil {
		s.log.WarnContext(ctx, "office: the page was not told of a copy", "file", n.ID, "err", err)
	}
}
