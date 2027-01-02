package signing

// Adding a signer to a request already sent: a co-author who joins late.
//
// The new signer's fields go into the document as an incremental update,
// so nothing already in it changes and every signature made so far stays
// valid. Before anyone has signed, any kind of field may be added. Once
// someone has, only signature fields: a signature field added after a
// signature is an allowed change (PDF readers and pyHanko accept it),
// whereas a new text field (initials, date, name, text) is a change to
// the signed form that validators report as tampering with the earlier
// signatures. The new signer then signs on top of the signed file, as the
// next round. Nobody who has signed is asked again.

import (
	"context"
	"fmt"
	"strings"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// maxSigners is how many signers a request may have, late ones included.
const maxSigners = 20

// LateSigner is a signer added to a request already sent.
type LateSigner struct {
	Signer NewRequestSigner `json:"signer"`
	// Position is where they sign in a request signed one after another
	// (1: first); 0, or past the end: last. A place before someone whose
	// turn has come is refused. Ignored when everyone signs at once.
	Position int `json:"position,omitempty" minimum:"0" maximum:"20"`
	// Fields are the new signer's (each field's signer is 0, the new
	// signer); at least one signature.
	Fields []NewSignField `json:"fields" minItems:"1" maxItems:"200"`
}

// Refusals of a late signer.
var (
	ErrTooManySigners = fault.Invalid("bad_signers", fmt.Sprintf("A request has at most %d signers", maxSigners))
	ErrSignedOnlySig  = fault.Invalid("signed_already", "Someone has already signed: only signature fields can be added now")
)

// AddSigner adds a signer, and their fields, to u's open request. They are
// mailed their link when it is their turn (at once when everyone signs at
// once), and the trail records who added them and when.
func (s *Service) AddSigner(ctx context.Context, u User, id int64, in LateSigner, c Client) (SignRequest, error) {
	if r, err := s.owned(ctx, u, id); err != nil {
		return SignRequest{}, err
	} else if err := s.maySend(ctx, u, r.FileID); err != nil {
		return SignRequest{}, err
	}
	if in.Signer.Placeholder {
		return SignRequest{}, fault.Invalid("bad_signer", "Name the person")
	}
	list, err := s.checkSigners(ctx, []NewRequestSigner{in.Signer})
	if err != nil {
		return SignRequest{}, err
	}
	sg := list[0]
	for _, f := range in.Fields {
		if f.Signer != 0 {
			return SignRequest{}, fault.Invalid("bad_field", "A field names a signer that is not on the list")
		}
	}

	// It holds a connection while the engine adds the fields (finish.go,
	// place).
	leave, err := s.place(ctx)
	if err != nil {
		return SignRequest{}, err
	}
	defer leave()
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return SignRequest{}, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	// The request is locked: a signer signing now waits, and signs the
	// document with the new fields in it (or this waits for them).
	r, err := q.GetSignRequestForUpdate(ctx, id)
	if err != nil {
		return SignRequest{}, err
	}
	if r.Status != "active" {
		return SignRequest{}, ErrClosed
	}
	signers, err := q.ListSigners(ctx, id)
	if err != nil {
		return SignRequest{}, err
	}
	if len(signers) >= maxSigners {
		return SignRequest{}, ErrTooManySigners
	}
	if err := notListed(signers, sg); err != nil {
		return SignRequest{}, err
	}
	// A placeholder is nobody yet: the new signer may go before it.
	signed, last, turnCame := false, 0, 0
	for _, o := range signers {
		signed = signed || o.Status == "signed"
		last = max(last, int(o.Position))
		if o.Status != "waiting" && o.Status != "unassigned" {
			turnCame = max(turnCame, int(o.Position))
		}
	}
	pages, err := s.pageCount(ctx, r.Doc)
	if err != nil {
		return SignRequest{}, err
	}
	hasSig, err := checkFields(in.Fields, 1, pages)
	if err != nil {
		return SignRequest{}, err
	}
	if !hasSig[0] {
		return SignRequest{}, ErrIncomplete
	}
	if signed {
		for _, f := range in.Fields {
			// Nor may a field go from the document for theirs.
			if f.Kind != "signature" || f.Field != "" {
				return SignRequest{}, ErrSignedOnlySig
			}
		}
	}

	// Their place: last unless the sender chose one in an ordered request,
	// and never before someone whose turn has already come.
	pos := last + 1
	if r.Ordered && in.Position > 0 && in.Position <= last {
		if in.Position <= turnCame {
			return SignRequest{}, fault.Invalid("bad_position", fmt.Sprintf("Signers up to number %d have had their turn: choose %d or later", turnCame, turnCame+1))
		}
		pos = in.Position
		if err := q.SignersOutOfTheWay(ctx, store.SignersOutOfTheWayParams{RequestID: id, Position: int32(pos)}); err != nil {
			return SignRequest{}, err
		}
		if err := q.SignersBackOneLater(ctx, id); err != nil {
			return SignRequest{}, err
		}
	}
	row, err := s.insertSigner(ctx, q, id, pos, sg)
	if err != nil {
		return SignRequest{}, err
	}
	add, err := s.addFields(ctx, q, id, []int64{row.ID}, in.Fields)
	if err != nil {
		return SignRequest{}, err
	}
	doc, err := s.withFields(ctx, r.Doc, add, true)
	if err != nil {
		return SignRequest{}, err
	}
	before, after := sha256Hex(r.Doc), sha256Hex(doc)
	if err := q.SetSignRequestDoc(ctx, store.SetSignRequestDocParams{ID: id, Doc: doc, DocSha256: after, Certs: [][]byte{}}); err != nil {
		return SignRequest{}, err
	}
	kinds := make([]string, len(in.Fields))
	for i, f := range in.Fields {
		kinds[i] = f.Kind
	}
	sid := row.ID
	if err := s.appendEvent(ctx, q, id, entry{signer: &sid, kind: evSignerAdded, actor: u.name(), client: c, before: before, after: after,
		detail: fmt.Sprintf("%d. %s: %s; fields: %s", pos, who(store.SignSigner{Name: sg.name, Email: sg.email}), sg.verify, strings.Join(kinds, ", "))}); err != nil {
		return SignRequest{}, err
	}
	// Everyone at once: their turn is now. One after another: when the
	// signers before them have signed (now, if a placeholder held it).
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
