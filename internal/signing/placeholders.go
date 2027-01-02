package signing

// Placeholder signers: someone not known yet when a request is sent ("a
// co-author"). The sender places all of their fields, of any kind, with
// everyone else's, so the fields are in the document before anyone signs;
// the request goes out to the people already named. Later the sender
// names the person (Assign) and they get their link like anyone else:
// their text fields are filled and their signature made on top of the
// signatures before, which is form filling and signing, changes every
// earlier signature allows.
//
// A placeholder may also be removed, or all of them at once when everyone
// named has signed (FinishWithoutRest). Its fields stay in the document,
// empty: taking a field out of a signed document is a change earlier
// signatures do not allow (validators report it as tampering), whereas an
// empty field changes nothing they cover. A request completes when every
// signer has signed and no placeholder is left.

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Refusals about placeholders.
var (
	ErrNobodyNamed    = fault.Invalid("nobody_named", "Name at least one signer; the others can be placeholders")
	ErrNotPlaceholder = fault.Conflict("not_placeholder", "This signer has already been named")
	ErrOthersToSign   = fault.Conflict("others_to_sign", "Someone named has not signed yet")
)

// advance works out whose turn it is after a change to request id's
// signers, inside the caller's transaction: those whose turn has come are
// set pending and returned (to be mailed after the commit); done says
// everyone has signed and no placeholder is left.
//
// All at once: every named signer still waiting. One after another: the
// first signer in the order who has not signed, if they are waiting; a
// placeholder there holds the request until it is named or removed.
func (s *Service) advance(ctx context.Context, q *store.Queries, id int64, ordered bool) ([]store.SignSigner, bool, error) {
	signers, err := q.ListSigners(ctx, id)
	if err != nil {
		return nil, false, err
	}
	var next []store.SignSigner
	done := len(signers) > 0
	for _, sg := range signers {
		if sg.Status == "signed" {
			continue
		}
		done = false
		if sg.Status == "waiting" {
			next = append(next, sg)
		}
		if ordered {
			break
		}
	}
	for i := range next {
		next[i].Status = "pending"
		if err := q.SetSignerStatus(ctx, store.SetSignerStatusParams{ID: next[i].ID, Status: "pending"}); err != nil {
			return nil, false, err
		}
	}
	return next, done, nil
}

// openForOwner starts a change by u to their open request id: the
// transaction, the request locked (signers signing now wait), and its
// signers.
func (s *Service) openForOwner(ctx context.Context, u User, id int64) (pgx.Tx, *store.Queries, store.SignRequest, []store.SignSigner, error) {
	if _, err := s.owned(ctx, u, id); err != nil {
		return nil, nil, store.SignRequest{}, nil, err
	}
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, store.SignRequest{}, nil, err
	}
	q := s.q.WithTx(tx)
	r, err := q.GetSignRequestForUpdate(ctx, id)
	if err == nil && r.Status != "active" {
		err = ErrClosed
	}
	var signers []store.SignSigner
	if err == nil {
		signers, err = q.ListSigners(ctx, id)
	}
	if err != nil {
		tx.Rollback(ctx)
		return nil, nil, r, nil, err
	}
	return tx, q, r, signers, nil
}

// placeholderOf is signer among signers, refused unless it is a
// placeholder.
func placeholderOf(signers []store.SignSigner, signer int64) (store.SignSigner, error) {
	for _, sg := range signers {
		if sg.ID == signer {
			if sg.Status != "unassigned" {
				return sg, ErrNotPlaceholder
			}
			return sg, nil
		}
	}
	return store.SignSigner{}, ErrNotFound
}

// Assign names the person for a placeholder of u's open request: they get
// their link when it is their turn, and the trail records who named whom.
func (s *Service) Assign(ctx context.Context, u User, id, signer int64, in NewRequestSigner, c Client) (SignRequest, error) {
	if in.Placeholder {
		return SignRequest{}, fault.Invalid("bad_signer", "Name the person")
	}
	if r, err := s.owned(ctx, u, id); err != nil {
		return SignRequest{}, err
	} else if err := s.maySend(ctx, u, r.FileID); err != nil {
		return SignRequest{}, err
	}
	list, err := s.checkSigners(ctx, []NewRequestSigner{in})
	if err != nil {
		return SignRequest{}, err
	}
	person := list[0]
	tx, q, r, signers, err := s.openForOwner(ctx, u, id)
	if err != nil {
		return SignRequest{}, err
	}
	defer tx.Rollback(ctx)
	ph, err := placeholderOf(signers, signer)
	if err != nil {
		return SignRequest{}, err
	}
	if err := notListed(signers, person); err != nil {
		return SignRequest{}, err
	}
	if _, err := q.AssignPlaceholder(ctx, store.AssignPlaceholderParams{ID: ph.ID, UserID: person.userID, Name: person.name, Email: person.email,
		VerifyMethod: person.verify}); err != nil {
		return SignRequest{}, err
	}
	sid := ph.ID
	if err := s.appendEvent(ctx, q, id, entry{signer: &sid, kind: evAssigned, actor: u.name(), client: c,
		detail: fmt.Sprintf("%d. %s, was %q: %s", ph.Position, who(store.SignSigner{Name: person.name, Email: person.email}), ph.Name, person.verify)}); err != nil {
		return SignRequest{}, err
	}
	next, _, err := s.advance(ctx, q, id, r.Ordered)
	if err != nil {
		return SignRequest{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SignRequest{}, err
	}
	// Committed: what follows is done even when the person has closed the
	// page by then.
	ctx = context.WithoutCancel(ctx)
	for _, sg := range next {
		s.tellSigner(ctx, id, sg, "invite")
	}
	return s.Get(ctx, u, id)
}

// notListed refuses a person already among signers (placeholders are
// nobody yet).
func notListed(signers []store.SignSigner, c checked) error {
	for _, o := range signers {
		if o.Status != "unassigned" && signerKey(o.UserID, o.Email) == signerKey(c.userID, c.email) {
			return fault.Invalid("bad_signer", c.name+" is already a signer")
		}
	}
	return nil
}

// RemovePlaceholder takes a placeholder off u's open request; its fields
// stay in the document, empty. The request moves on (or completes) as if
// they had never been on it.
func (s *Service) RemovePlaceholder(ctx context.Context, u User, id, signer int64, c Client) (SignRequest, error) {
	tx, q, r, signers, err := s.openForOwner(ctx, u, id)
	if err != nil {
		return SignRequest{}, err
	}
	defer tx.Rollback(ctx)
	ph, err := placeholderOf(signers, signer)
	if err != nil {
		return SignRequest{}, err
	}
	if err := s.dropPlaceholders(ctx, q, u, id, []store.SignSigner{ph}, c, ""); err != nil {
		return SignRequest{}, err
	}
	return s.moveOn(ctx, tx, q, u, r)
}

// FinishWithoutRest removes every placeholder of u's open request once
// everyone named has signed, which completes it.
func (s *Service) FinishWithoutRest(ctx context.Context, u User, id int64, c Client) (SignRequest, error) {
	tx, q, r, signers, err := s.openForOwner(ctx, u, id)
	if err != nil {
		return SignRequest{}, err
	}
	defer tx.Rollback(ctx)
	var rest []store.SignSigner
	for _, sg := range signers {
		switch sg.Status {
		case "unassigned":
			rest = append(rest, sg)
		case "waiting", "pending":
			return SignRequest{}, ErrOthersToSign
		}
	}
	if len(rest) == 0 {
		return SignRequest{}, fault.Conflict("no_placeholders", "Every signer has been named")
	}
	if err := s.dropPlaceholders(ctx, q, u, id, rest, c, "finished without them"); err != nil {
		return SignRequest{}, err
	}
	return s.moveOn(ctx, tx, q, u, r)
}

// dropPlaceholders deletes placeholders (their fields' rows with them; the
// fields in the document stay, empty) and records each in the trail.
func (s *Service) dropPlaceholders(ctx context.Context, q *store.Queries, u User, id int64, phs []store.SignSigner, c Client, why string) error {
	for _, ph := range phs {
		n, err := q.DeletePlaceholder(ctx, ph.ID)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNotPlaceholder
		}
		detail := []string{fmt.Sprintf("%d. %s; its fields stay in the document, empty", ph.Position, ph.Name)}
		if why != "" {
			detail = append(detail, why)
		}
		if err := s.appendEvent(ctx, q, id, entry{kind: evUnassignedOut, actor: u.name(), client: c, detail: strings.Join(detail, "; ")}); err != nil {
			return err
		}
	}
	return nil
}

// moveOn ends a change to request r: whoever's turn it now is is told,
// and a request everyone has signed is completed.
func (s *Service) moveOn(ctx context.Context, tx pgx.Tx, q *store.Queries, u User, r store.SignRequest) (SignRequest, error) {
	next, done, err := s.advance(ctx, q, r.ID, r.Ordered)
	if err != nil {
		return SignRequest{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SignRequest{}, err
	}
	// Committed: what follows is done even when the person has closed the
	// page by then.
	ctx = context.WithoutCancel(ctx)
	for _, sg := range next {
		s.tellSigner(ctx, r.ID, sg, "invite")
	}
	if done {
		if err := s.Finish(ctx, r.ID); err != nil {
			s.finishLater(ctx, r.ID, err)
		}
	}
	return s.Get(ctx, u, r.ID)
}
