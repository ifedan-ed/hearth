package app

import (
	"context"
	"strconv"
	"strings"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/pim"
	"hearth/internal/shares"
	"hearth/internal/signals"
)

// What the personal ranking counts, wired where each thing already
// passes (internal/signals; docs/plans/one-index.md, step d). Every
// function here runs on the path of the change itself and only adds to
// the recorder's memory:
//
//   - a file saved over (files' "changed", through any door: the web,
//     WebDAV, a sync client, the office editor): an edit. A file made new
//     is not counted: an upload, an import and a sync client's first copy
//     are not yet work on the document; opening or editing it is.
//   - a share made: the sharer's signal on the file, and each of the two
//     people on the other (who shares with whom is who works with whom).
//   - a message the person sent, as the index first reads it: whom it
//     went to, counted as of the day it was sent.
//   - a meeting the person makes in their own calendar: its attendees.
//
// Opening is counted in internal/httpapi, where the viewers' routes are.

// fileRef is a file's ref in the index: its entry's id.
func fileRef(id int64) string { return strconv.FormatInt(id, 10) }

// savedFiles counts edits.
type savedFiles struct{ s *signals.Service }

// Changed implements files.Observer.
func (w savedFiles) Changed(_ context.Context, u files.User, _, _, action string, e *store.FsEntry) {
	if action == "changed" && e != nil && !e.IsDir {
		w.s.Note(u.ID, signals.KindFile, fileRef(e.ID), signals.Edit)
	}
}

// shared counts a share made.
func shared(s *signals.Service) func(shares.Made) {
	return func(m shares.Made) {
		s.Note(m.Actor.ID, signals.KindFile, fileRef(m.FileID), signals.Share)
		switch {
		case m.WithUser != "":
			s.People(m.Actor.ID, []string{m.WithUser}, signals.Person)
			s.People(m.WithUserID, []string{m.Actor.Username}, signals.Person)
		case m.WithEmail != "":
			s.People(m.Actor.ID, []string{m.WithEmail}, signals.Person)
		}
	}
}

// sentMail counts whom a sent message went to, as of when it was sent
// (a mailbox read for the first time counts years-old mail for almost
// nothing).
func sentMail(s *signals.Service) func(int64, []string, time.Time) {
	return func(userID int64, to []string, at time.Time) {
		s.People(userID, to, signals.Faded(signals.Person, at, time.Now()))
	}
}

// meetings counts the attendees of meetings a person makes.
type meetings struct{ s *signals.Service }

// Changed implements pim.Hook: a new event in the person's own calendar,
// made by them in the web app or their calendar app (not an import, a
// subscription's refresh, a migration or scheduling's own copies), with
// attendees.
func (m meetings) Changed(_ context.Context, c pim.Change) {
	if c.New == nil || c.Old != nil || c.New.Component != pim.CompEvent || c.Actor.ID != c.Collection.OwnerID ||
		(c.Origin != "web" && c.Origin != "dav") || !strings.Contains(c.New.Data, "ATTENDEE") {
		return
	}
	e, err := pim.ReadEvent(*c.New, c.Collection, "")
	if err != nil {
		return
	}
	var who []string
	for _, a := range e.Attendees {
		if !strings.EqualFold(a.Email, c.Actor.Email) {
			who = append(who, a.Email)
		}
	}
	m.s.People(c.Actor.ID, who, signals.Person)
}
