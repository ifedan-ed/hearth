package signing

// The signer's side of a request, reached through their link
// (/sign/<token>), in the order the law and the record want it:
//
//  1. who they are: the identity check the sender chose (identity.go);
//  2. their agreement to sign electronically: the instance's disclosure,
//     agreed to or not (declining is recorded and the sender told), or a
//     request to sign on paper instead;
//  3. the document, their fields filled and their signature adopted and
//     placed, then the explicit act: pressing Sign. Each signature is a
//     PAdES signature made with a certificate issued for this signer, as
//     an incremental update, so the document's hash before and after is
//     in the trail;
//  4. once everyone has signed, the signed document and the signing
//     record to download (and by mail, notify.go).
//
// Until the check is passed the link shows only the request's name and
// sender: not the message, the other signers or the document.

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/fieldrules"
	"hearth/internal/plaintext"
)

// LinkSigner is who a link names, resolved, and who opened it (the access
// check of the public signing routes).
type LinkSigner struct {
	signer  store.SignSigner
	visitor Visitor
}

// SignerByLink resolves a link token; unknown tokens are ErrNotFound.
func (s *Service) SignerByLink(ctx context.Context, token string, v Visitor) (*LinkSigner, error) {
	if len(token) < 20 || len(token) > 100 {
		return nil, ErrNotFound
	}
	r, err := s.q.SignerByToken(ctx, tokenHash(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// The stored hash matched; the token must also be the one the key
	// makes for this signer (a leaked database alone cannot forge one).
	if !hmac.Equal([]byte(s.linkToken(r.ID)), []byte(token)) {
		return nil, ErrNotFound
	}
	return &LinkSigner{signer: r, visitor: v}, nil
}

// SignerView is what a signer sees.
type SignerView struct {
	Request string `json:"request"`
	From    string `json:"from"`
	Status  string `json:"status"`
	// Step is where the signer is: verify (confirm who they are), consent
	// (agree to sign electronically), sign, waiting (others sign first),
	// signed (they have; others have not), done (everyone has) or closed.
	Step    string        `json:"step" enum:"verify,consent,sign,waiting,signed,done,closed"`
	Me      RequestSigner `json:"me"`
	Verify  VerifyState   `json:"verify"`
	Expires *time.Time    `json:"expiresAt,omitempty"`
	// The rest only once the check is passed.
	Message string          `json:"message,omitempty"`
	Others  []RequestSigner `json:"others"`
	Fields  []SignField     `json:"fields"`
	// Disclosure is the text to agree to before signing.
	Disclosure string `json:"disclosure,omitempty"`
	// PaperRequested: the signer asked to sign on paper.
	PaperRequested bool `json:"paperRequested"`
	// Record: the signing record can be downloaded too.
	Record bool `json:"record"`
}

// VerifyState is the identity check as the page needs it.
type VerifyState struct {
	Method string `json:"method" enum:"link,email_code,account"`
	// Destination is where codes go, partly hidden.
	Destination string `json:"destination,omitempty"`
	// Account is the Hearth account to sign in as (account checks), and
	// SignedInAs another account the browser is signed in to instead.
	Account    string `json:"account,omitempty"`
	SignedInAs string `json:"signedInAs,omitempty"`
	Passed     bool   `json:"passed"`
}

// View is the request as signer ls sees it; the first view is recorded,
// and so is a link or account check passed by opening it.
func (s *Service) View(ctx context.Context, ls *LinkSigner, c Client) (SignerView, error) {
	r, err := s.q.GetSignRequest(ctx, ls.signer.RequestID)
	if err != nil {
		return SignerView{}, err
	}
	if r.Status == "active" || r.Status == "completed" {
		if err := s.noteVerified(ctx, ls, c); err != nil {
			return SignerView{}, err
		}
	}
	// The signer's row as it is now (another tab may have moved it on).
	me, err := s.q.GetSigner(ctx, ls.signer.ID)
	if err != nil {
		return SignerView{}, err
	}
	ls.signer = me
	owner, _ := s.userByID(ctx, r.OwnerID)
	passed := ls.verified()
	out := SignerView{Request: r.Name, From: owner.name(), Status: r.Status, Expires: r.ExpiresAt, Others: []RequestSigner{}, Fields: []SignField{},
		Me: toSigner(me), PaperRequested: me.PaperRequestedAt != nil, Record: r.Status == "completed" && r.RecordSha256 != ""}
	if !passed {
		// Whoever opened a forwarded link sees it as verify.destination has it.
		out.Me.Email = maskEmail(me.Email)
	}
	out.Verify = VerifyState{Method: me.VerifyMethod, Passed: passed}
	switch me.VerifyMethod {
	case VerifyEmailCode:
		out.Verify.Destination = maskEmail(me.Email)
	case VerifyAccount:
		if me.UserID != nil {
			if a, err := s.userByID(ctx, *me.UserID); err == nil {
				out.Verify.Account = a.Username
			}
		}
		if ls.visitor.UserID != 0 && !passed {
			out.Verify.SignedInAs = ls.visitor.Username
		}
	}
	out.Step = signerStep(r.Status, me, passed)
	if !passed {
		return out, nil
	}
	out.Message = r.Message
	signers, err := s.q.ListSigners(ctx, r.ID)
	if err != nil {
		return SignerView{}, err
	}
	for _, sg := range signers {
		if sg.ID != me.ID {
			v := toSigner(sg)
			v.Email, v.Verified = "", ""
			out.Others = append(out.Others, v)
		}
	}
	fields, err := s.q.ListSignFields(ctx, r.ID)
	if err != nil {
		return SignerView{}, err
	}
	for _, f := range fields {
		if f.SignerID == me.ID {
			out.Fields = append(out.Fields, toField(f))
		}
	}
	if out.Step == "consent" {
		set, err := s.settings(ctx)
		if err != nil {
			return SignerView{}, err
		}
		out.Disclosure = set.Disclosure
	}
	if r.Status == "active" {
		if err := s.once(ctx, r.ID, me, evViewed, "", c); err != nil {
			return SignerView{}, err
		}
	}
	return out, nil
}

// signerStep is where a signer stands.
func signerStep(status string, me store.SignSigner, passed bool) string {
	switch {
	case status == "declined" || status == "cancelled" || status == "expired" || status == "draft":
		return "closed"
	case !passed:
		return "verify"
	case status == "completed":
		return "done"
	case me.Status == "signed":
		return "signed"
	case me.Status == "declined":
		return "closed"
	case me.Status == "waiting" || me.Status == "unassigned":
		return "waiting"
	case me.ConsentedAt == nil:
		return "consent"
	}
	return "sign"
}

// once records an event of kind for signer me unless one with the same
// detail is already there (opening the page or the document again is not
// news).
func (s *Service) once(ctx context.Context, request int64, me store.SignSigner, kind, detail string, c Client) error {
	evs, err := s.q.ListSignEvents(ctx, request)
	if err != nil {
		return err
	}
	for _, e := range evs {
		if e.Kind == kind && e.SignerID != nil && *e.SignerID == me.ID && e.Detail == detail {
			return nil
		}
	}
	id := me.ID
	return s.recordEvent(ctx, request, entry{signer: &id, kind: kind, actor: who(me), client: c, detail: detail})
}

// SignerDocument is the document as it stands, for the signer to read;
// the first read is recorded (after completion, as a download of the
// signed document).
func (s *Service) SignerDocument(ctx context.Context, ls *LinkSigner, c Client) ([]byte, string, error) {
	if !ls.verified() {
		return nil, "", ErrVerifyFirst
	}
	if err := s.noteVerified(ctx, ls, c); err != nil {
		return nil, "", err
	}
	r, err := s.q.GetSignRequest(ctx, ls.signer.RequestID)
	if err != nil {
		return nil, "", err
	}
	if r.Status == "cancelled" || r.Status == "expired" {
		return nil, "", ErrClosed
	}
	d, err := s.q.SignRequestDoc(ctx, r.ID)
	if err != nil {
		return nil, "", err
	}
	kind, detail := evDocumentViewed, ""
	if r.Status == "completed" {
		kind, detail = evDownloaded, "Signed document"
	}
	if err := s.once(ctx, r.ID, ls.signer, kind, detail, c); err != nil {
		return nil, "", err
	}
	return d.Doc, r.Name + ".pdf", nil
}

// SignerRecord is the sealed signing record of a completed request.
func (s *Service) SignerRecord(ctx context.Context, ls *LinkSigner, c Client) ([]byte, string, error) {
	if !ls.verified() {
		return nil, "", ErrVerifyFirst
	}
	r, err := s.q.GetSignRequest(ctx, ls.signer.RequestID)
	if err != nil {
		return nil, "", err
	}
	rec, err := s.q.SignRequestRecord(ctx, r.ID)
	if err != nil {
		return nil, "", err
	}
	if r.Status != "completed" || len(rec.Record) == 0 {
		return nil, "", ErrNotFound
	}
	if err := s.once(ctx, r.ID, ls.signer, evDownloaded, "Signing record", c); err != nil {
		return nil, "", err
	}
	return rec.Record, r.Name + " (signing certificate).pdf", nil
}

// openSigner loads the request and the signer for a change, locked, and
// checks the signer may act: verified, the request open, not answered.
func (s *Service) openSigner(ctx context.Context, q *store.Queries, ls *LinkSigner) (store.SignRequest, store.SignSigner, error) {
	if !ls.verified() {
		return store.SignRequest{}, store.SignSigner{}, ErrVerifyFirst
	}
	// The request is locked while the signer acts: two signers of a
	// parallel request sign one after the other, each on top of the last.
	r, err := q.GetSignRequestForUpdate(ctx, ls.signer.RequestID)
	if err != nil {
		return r, store.SignSigner{}, err
	}
	me, err := q.GetSigner(ctx, ls.signer.ID)
	if err != nil {
		return r, me, err
	}
	switch {
	case me.Status == "signed" || me.Status == "declined":
		return r, me, ErrAlreadyDone
	case r.Status != "active":
		return r, me, ErrClosed
	}
	return r, me, nil
}

// Consent records the signer's agreement to sign electronically, with the
// disclosure they were shown.
func (s *Service) Consent(ctx context.Context, ls *LinkSigner, c Client) (SignerView, error) {
	if err := s.noteVerified(ctx, ls, c); err != nil {
		return SignerView{}, err
	}
	_, sum, err := s.disclosure(ctx)
	if err != nil {
		return SignerView{}, err
	}
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return SignerView{}, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	r, me, err := s.openSigner(ctx, q, ls)
	if err != nil {
		return SignerView{}, err
	}
	if me.ConsentedAt == nil {
		now := s.now()
		if err := q.SetSignerConsent(ctx, store.SetSignerConsentParams{ID: me.ID, ConsentedAt: &now, ConsentSha256: sum}); err != nil {
			return SignerView{}, err
		}
		id := me.ID
		if err := s.appendEvent(ctx, q, r.ID, entry{signer: &id, kind: evConsented, actor: who(me), client: c,
			detail: "Agreed to sign electronically (disclosure " + sum + ")"}); err != nil {
			return SignerView{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return SignerView{}, err
	}
	return s.View(ctx, ls, c)
}

// PaperCopy records that the signer asks to sign on paper, and tells the
// sender; the request stays open (the signer may still sign here or
// decline).
func (s *Service) PaperCopy(ctx context.Context, ls *LinkSigner, note string, c Client) (SignerView, error) {
	if err := s.noteVerified(ctx, ls, c); err != nil {
		return SignerView{}, err
	}
	note = truncate(strings.TrimSpace(plaintext.Typed(note)), 1000)
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return SignerView{}, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	r, me, err := s.openSigner(ctx, q, ls)
	if err != nil {
		return SignerView{}, err
	}
	now := s.now()
	if err := q.SetSignerPaper(ctx, store.SetSignerPaperParams{ID: me.ID, PaperRequestedAt: &now}); err != nil {
		return SignerView{}, err
	}
	id := me.ID
	if err := s.appendEvent(ctx, q, r.ID, entry{signer: &id, kind: evPaperRequested, actor: who(me), client: c, detail: note}); err != nil {
		return SignerView{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SignerView{}, err
	}
	// Committed: what follows is done even when the person has closed the
	// page by then.
	ctx = context.WithoutCancel(ctx)
	s.tellOwner(ctx, r.ID, "paper", me.Name)
	s.mailOwner(ctx, r.ID, "paper", me.ID)
	return s.View(ctx, ls, c)
}

// SignerInput is a signer's answer.
type SignerInput struct {
	// Signature is the picture they adopted (PNG), Source how they made
	// it, and Initials theirs for initials fields (typed when not given).
	Signature []byte `json:"signature"`
	Source    string `json:"source" enum:"drawn,typed,image"`
	Initials  string `json:"initials,omitempty" maxLength:"10"`
	// Values are the text fields' contents, by field id.
	Values map[string]string `json:"values,omitempty"`
	// HideDetails leaves the name and date off the signature fields'
	// boxes, so only the picture shows (SelfSign.HideDetails).
	HideDetails bool `json:"hideDetails,omitempty"`
	// Today is the day where the signer is (2006-01-02), for the date
	// fields: in the evening in the Americas it is tomorrow in UTC already.
	Today string `json:"today,omitempty" maxLength:"10"`
}

// signedDay is the day a date field gets: the signer's own, which is never
// more than a day from UTC's; anything else, and UTC's stands.
func signedDay(said string, now time.Time) string {
	now = now.UTC()
	for _, days := range []int{-1, 1} {
		if d := now.AddDate(0, 0, days).Format(time.DateOnly); d == said {
			return d
		}
	}
	return now.Format(time.DateOnly)
}

// initialsOf makes initials from a name ("Jane Q. Example" -> "JQE").
func initialsOf(name string) string {
	var b strings.Builder
	for _, w := range strings.Fields(name) {
		for _, r := range w {
			if unicode.IsLetter(r) {
				b.WriteRune(unicode.ToUpper(r))
				break
			}
		}
	}
	return b.String()
}

// sourceWords names how a signature was made, for the record.
var sourceWords = map[string]string{"drawn": "drawn", "typed": "typed", "image": "an uploaded picture"}

// SignAsSigner signs the request as the link's signer: the explicit act
// after the check and the agreement.
func (s *Service) SignAsSigner(ctx context.Context, ls *LinkSigner, in SignerInput, c Client) (SignerView, error) {
	if err := s.noteVerified(ctx, ls, c); err != nil {
		return SignerView{}, err
	}
	if err := checkPNG(in.Signature); err != nil {
		return SignerView{}, err
	}
	how, ok := sourceWords[in.Source]
	if !ok {
		return SignerView{}, faultInvalid("bad_source", "Say how the signature was made: drawn, typed or image")
	}
	next, done, err := s.signNow(ctx, ls, in, how, c)
	if err != nil {
		return SignerView{}, err
	}
	// Committed: what follows is done even when the person has closed the
	// page by then.
	ctx = context.WithoutCancel(ctx)
	s.tellOwner(ctx, ls.signer.RequestID, "signed", ls.signer.Name)
	for _, sg := range next {
		s.tellSigner(ctx, ls.signer.RequestID, sg, "invite")
	}
	if done {
		// The signature is kept whatever follows: a failure in the closing
		// work is retried by a job (finish.go), never put to the signer.
		if err := s.Finish(ctx, ls.signer.RequestID); err != nil {
			s.finishLater(ctx, ls.signer.RequestID, err)
		}
	}
	return s.View(ctx, ls, c)
}

// signNow makes the signature and keeps it: who is to sign next, and
// whether everyone has.
func (s *Service) signNow(ctx context.Context, ls *LinkSigner, in SignerInput, how string, c Client) ([]store.SignSigner, bool, error) {
	// One at a time per request, each holding a connection while the engine
	// signs; so not more at once than leave the others theirs, and nothing
	// in here may ask the pool for a second one.
	leave, err := s.place(ctx)
	if err != nil {
		return nil, false, err
	}
	defer leave()
	// The authority's certificate, read before the transaction.
	ca, err := s.ca(ctx)
	if err != nil {
		return nil, false, err
	}
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	r, me, err := s.openSigner(ctx, q, ls)
	if err != nil {
		return nil, false, err
	}
	switch {
	case me.Status != "pending":
		return nil, false, ErrNotYourTurn
	case me.ConsentedAt == nil:
		return nil, false, ErrConsent
	}
	fields, err := q.ListSignFields(ctx, r.ID)
	if err != nil {
		return nil, false, err
	}
	fill := map[string]any{}
	var sigs []signature
	reason := "Signed by " + who(me) + " through Hearth"
	initials := strings.TrimSpace(plaintext.Typed(in.Initials))
	if initials == "" {
		initials = initialsOf(me.Name)
	}
	var pages []string
	for _, f := range fields {
		if f.SignerID != me.ID {
			continue
		}
		var v string
		switch f.Kind {
		case "signature":
			sigs = append(sigs, signature{field: fieldName(f), reason: reason, mark: in.Signature, hideDetails: in.HideDetails})
			pages = append(pages, strconv.Itoa(int(f.Page)))
			continue
		case "initials":
			v = initials
		case "name":
			v = me.Name
		case "date":
			v = signedDay(in.Today, s.now())
		case "text":
			v = strings.TrimSpace(plaintext.Typed(in.Values[strconv.FormatInt(f.ID, 10)]))
			if v == "" {
				return nil, false, ErrMissingValue
			}
			// The field's rules, as the PDF's own script would refuse it;
			// without a limit of their own, the page's.
			rules := fieldrules.FieldRules{}
			if r := rulesOf(f); r != nil {
				rules = *r
			}
			if rules.MaxChars == 0 {
				rules.MaxChars = 500
			}
			if msg := rules.Check(v); msg != "" {
				name := f.Label
				if name == "" {
					name = "A field"
				}
				return nil, false, fault.Invalid("breaks_rule", name+": "+msg)
			}
		}
		fill[fieldName(f)] = v
		if err := q.SetSignFieldValue(ctx, store.SetSignFieldValueParams{ID: f.ID, SignerID: me.ID, Value: v}); err != nil {
			return nil, false, err
		}
	}
	// A certificate for this signer, naming them, valid long enough to
	// outlive any request (the timestamp proves when it was used).
	is, err := s.newCert(ca, me.Name, me.Email, 2*365*24*time.Hour)
	if err != nil {
		return nil, false, err
	}
	p12, pw, err := ca.p12(is)
	if err != nil {
		return nil, false, err
	}
	before := r.DocSha256
	out, certs, err := s.certSign(ctx, r.Doc, identity{p12: p12, password: pw, hearth: true}, fill, sigs, false)
	if err != nil {
		return nil, false, err
	}
	// The certificate signs this once; its key is not kept.
	if err := s.keepCert(ctx, q, is, "signer", me.UserID, me.Email, []byte{}); err != nil {
		return nil, false, err
	}
	after := sha256Hex(out)
	if err := q.SetSignRequestDoc(ctx, store.SetSignRequestDocParams{ID: r.ID, Doc: out, DocSha256: after, Certs: certs}); err != nil {
		return nil, false, err
	}
	if err := q.SetSignerStatus(ctx, store.SetSignerStatusParams{ID: me.ID, Status: "signed"}); err != nil {
		return nil, false, err
	}
	// The record of intent: what was adopted (the picture's own hash), where
	// it went, with which certificate, and who was signed in for an account
	// check.
	detail := fmt.Sprintf("Pressed Sign: signature %s (picture SHA-256 %s) in %d field(s) on page %s; certificate %s",
		how, sha256Hex(in.Signature), len(sigs), strings.Join(pages, ", "), is.serial())
	if me.VerifyMethod == VerifyAccount {
		detail += "; " + ls.visitor.accountDetail()
	}
	id := me.ID
	if err := s.appendEvent(ctx, q, r.ID, entry{signer: &id, kind: evSigned, actor: who(me), client: c, before: before, after: after, detail: detail}); err != nil {
		return nil, false, err
	}
	// Who is next (placeholders.go, advance); all signed: done.
	next, done, err := s.advance(ctx, q, r.ID, r.Ordered)
	if err != nil {
		return nil, false, err
	}
	return next, done, tx.Commit(ctx)
}

// DeclineAsSigner declines the request for everyone (also how a signer
// who does not agree to sign electronically answers).
func (s *Service) DeclineAsSigner(ctx context.Context, ls *LinkSigner, reason string, c Client) (SignerView, error) {
	if err := s.noteVerified(ctx, ls, c); err != nil {
		return SignerView{}, err
	}
	reason = truncate(strings.TrimSpace(plaintext.Typed(reason)), 1000)
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return SignerView{}, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	r, me, err := s.openSigner(ctx, q, ls)
	if err != nil {
		return SignerView{}, err
	}
	if err := q.SetSignerStatus(ctx, store.SetSignerStatusParams{ID: me.ID, Status: "declined", DeclinedReason: reason}); err != nil {
		return SignerView{}, err
	}
	if err := s.closeIn(ctx, q, r.ID, "declined", who(me), c, reason); err != nil {
		return SignerView{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SignerView{}, err
	}
	// Committed: what follows is done even when the person has closed the
	// page by then.
	ctx = context.WithoutCancel(ctx)
	s.afterClose(ctx, r.ID, "declined", reason)
	s.mailOwner(ctx, r.ID, "declined", me.ID)
	return s.View(ctx, ls, c)
}
