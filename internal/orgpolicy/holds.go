package orgpolicy

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Legal holds (docs/plans/organisations.md, O7): an admin puts a hold on
// chosen people, and while it is on nothing of theirs is deleted for good
// (internal/files retention.go keeps their trash and versions; their
// account cannot be deleted; mail through Hearth is not destroyed and
// their Hearth Mail mailbox gets a hold of its own, internal/mailprov
// holds.go; their Talk messages are not deleted) until an admin releases
// it. A hold on a space keeps every library of it the same way, and the
// space cannot be deleted. All are audited.

// HoldChange is a person's hold put on (or its reason changed) or
// released, as the listeners hear it after the commit. MailHold is the
// mail server's hold id on release ("" when none was placed).
type HoldChange struct {
	UserID   int64
	On       bool
	Reason   string
	MailHold string
}

// OnHold adds a listener of people's holds (the mail server's hold).
// Called at start-up only.
func (s *Service) OnHold(f func(ctx context.Context, c HoldChange)) { s.held = append(s.held, f) }

func (s *Service) tellHold(ctx context.Context, c HoldChange) {
	ctx = context.WithoutCancel(ctx) // it happened, whoever is still waiting
	for _, f := range s.held {
		f(ctx, c)
	}
}

// Hold is one person under a legal hold.
type Hold struct {
	UserID int64 `json:"userId"`
	// MailHeld: the person's Hearth Mail mailbox is held there too.
	MailHeld    bool      `json:"mailHeld"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Reason      string    `json:"reason"`
	HeldBy      string    `json:"heldBy"`
	HeldAt      time.Time `json:"heldAt"`
}

// Holds lists the people under a legal hold.
func (s *Service) Holds(ctx context.Context) ([]Hold, error) {
	rows, err := store.New(s.pool).ListLegalHolds(ctx)
	out := make([]Hold, len(rows))
	for i, r := range rows {
		out[i] = Hold{UserID: r.UserID, MailHeld: r.MailHold != "", Username: r.Username, DisplayName: r.DisplayName, Reason: r.Reason, HeldBy: r.HeldByName, HeldAt: r.HeldAt}
	}
	return out, err
}

// PutHold puts a hold on a person (or changes its reason).
func (s *Service) PutHold(ctx context.Context, actor audit.Actor, userID int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 500 {
		return fault.Invalid("reason", "Use at most 500 characters")
	}
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		u, err := q.GetUser(ctx, userID)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		made, err := q.PutLegalHold(ctx, store.PutLegalHoldParams{UserID: userID, Reason: reason, HeldBy: by(actor)})
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.LegalHoldOn, audit.UserTarget(u.ID, u.Username), map[string]any{"reason": reason, "new": made})
	})
	if err == nil {
		s.tellHold(ctx, HoldChange{UserID: userID, On: true, Reason: reason})
	}
	return err
}

// by is who put a hold, for its row (nobody known: the command line).
func by(actor audit.Actor) *int64 {
	if actor.ID == 0 {
		return nil
	}
	return &actor.ID
}

// ReleaseHold ends a person's hold; their things follow the ordinary
// rules again.
func (s *Service) ReleaseHold(ctx context.Context, actor audit.Actor, userID int64) error {
	var mailHold string
	err := db.InTx(ctx, s.pool, func(q *store.Queries) error {
		var err error
		mailHold, err = q.DeleteLegalHold(ctx, userID)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		name := ""
		if u, err := q.GetUser(ctx, userID); err == nil {
			name = u.Username
		}
		return audit.Record(ctx, q, actor, audit.LegalHoldOff, audit.UserTarget(userID, name), nil)
	})
	if err == nil {
		s.tellHold(ctx, HoldChange{UserID: userID, MailHold: mailHold})
	}
	return err
}

// SpaceHold is one space under an admin's legal hold.
type SpaceHold struct {
	SpaceID int64     `json:"spaceId"`
	Title   string    `json:"title"`
	Reason  string    `json:"reason"`
	HeldBy  string    `json:"heldBy"`
	HeldAt  time.Time `json:"heldAt"`
}

// SpaceHolds lists the spaces under a legal hold.
func (s *Service) SpaceHolds(ctx context.Context) ([]SpaceHold, error) {
	rows, err := store.New(s.pool).ListSpaceLegalHolds(ctx)
	out := make([]SpaceHold, len(rows))
	for i, r := range rows {
		out[i] = SpaceHold{SpaceID: r.SpaceID, Title: r.Title, Reason: r.Reason, HeldBy: r.HeldByName, HeldAt: r.HeldAt}
	}
	return out, err
}

// spaceTarget names a space in the log.
func spaceTarget(id int64, title string) audit.Target {
	return audit.Target{Type: "space", ID: id, Name: title}
}

// PutSpaceHold puts a hold on a space (or changes its reason): its
// libraries' trash and versions are kept, and the space and its libraries
// cannot be deleted, whatever its owners set, until an admin releases it.
func (s *Service) PutSpaceHold(ctx context.Context, actor audit.Actor, spaceID int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 500 {
		return fault.Invalid("reason", "Use at most 500 characters")
	}
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		sp, err := q.GetSpace(ctx, spaceID)
		if db.NotFound(err) {
			return fault.NotFound
		}
		if err != nil {
			return err
		}
		made, err := q.PutSpaceLegalHold(ctx, store.PutSpaceLegalHoldParams{SpaceID: spaceID, Reason: reason, HeldBy: by(actor)})
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.LegalHoldOn, spaceTarget(sp.ID, sp.Title), map[string]any{"reason": reason, "new": made})
	})
}

// ReleaseSpaceHold ends a space's hold.
func (s *Service) ReleaseSpaceHold(ctx context.Context, actor audit.Actor, spaceID int64) error {
	return db.InTx(ctx, s.pool, func(q *store.Queries) error {
		n, err := q.DeleteSpaceLegalHold(ctx, spaceID)
		if err != nil {
			return err
		}
		if n == 0 {
			return fault.NotFound
		}
		title := ""
		if sp, err := q.GetSpace(ctx, spaceID); err == nil {
			title = sp.Title
		}
		return audit.Record(ctx, q, actor, audit.LegalHoldOff, spaceTarget(spaceID, title), nil)
	})
}
