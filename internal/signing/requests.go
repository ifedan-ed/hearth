package signing

// Signing requests, the sender's side: a PDF sent to signers, in order or
// all at once, each with the identity check the sender chose for them.
//
// When a request is sent, every field is added to the document as a form
// field (a signature field for each signature, text fields for initials,
// name, date and text), before anyone signs. Each signer then confirms
// who they are, agrees to sign electronically, fills their text fields
// and signs their signature fields (signer.go); each signature is an
// incremental update made with a certificate Hearth's authority issues
// for that signer (ca.go), naming them, so every earlier signature stays
// valid and each one says who made it. When the last signer has signed,
// the request is completed (complete.go): validation data, an archive
// timestamp, the sealed signing record, and copies to everyone.
//
// A signer reaches the request through a link (/sign/<token>), mailed to
// them and shown to the owner. The token is derived from the signer's id
// with a key from the master key, so it can be mailed again without being
// stored; the database holds only its hash.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/fieldrules"
	"hearth/internal/files"
	"hearth/internal/pdfengine"
)

// NewSignRequest is a request to send.
type NewSignRequest struct {
	FileID  int64  `json:"fileId"`
	Name    string `json:"name,omitempty" maxLength:"200"`
	Message string `json:"message,omitempty" maxLength:"4000"`
	// Ordered: signers sign one after another, in the order given;
	// otherwise all at once.
	Ordered bool `json:"ordered"`
	// ExpiresDays: the request closes after this many days (0: never).
	ExpiresDays int `json:"expiresDays,omitempty" minimum:"0" maximum:"365"`
	// RemindDays: signers who have not signed are reminded this often (0:
	// never).
	RemindDays int                `json:"remindDays,omitempty" minimum:"0" maximum:"60"`
	Signers    []NewRequestSigner `json:"signers" minItems:"1" maxItems:"20"`
	Fields     []NewSignField     `json:"fields" minItems:"1" maxItems:"200"`
	// DraftID: the draft this request was prepared in (drafts.go), removed
	// as the request is sent; one already gone is no matter.
	DraftID int64 `json:"draftId,omitempty"`
}

// NewRequestSigner is one signer: a Hearth account (Username) or anyone
// with an email address (Name and Email), and how they confirm who they
// are (identity.go).
//
// Placeholder: someone not known yet. Name is then only a label ("Signer
// 3", "Co-author"; empty: "Signer <n>"); their fields go into the
// document with everyone's, and the sender names the person later
// (placeholders.go). Verify is then ignored.
type NewRequestSigner struct {
	Placeholder bool   `json:"placeholder,omitempty"`
	Username    string `json:"username,omitempty" maxLength:"100"`
	Name        string `json:"name,omitempty" maxLength:"200"`
	Email       string `json:"email,omitempty" maxLength:"320"`
	Verify      string `json:"verify,omitempty" enum:"link,email_code,account"`
}

// NewSignField is a field for one signer (by their index in Signers).
type NewSignField struct {
	Signer int     `json:"signer" minimum:"0"`
	Kind   string  `json:"kind" enum:"signature,initials,date,name,text"`
	Box    PageBox `json:"box"`
	Label  string  `json:"label,omitempty" maxLength:"100"`
	// Rules (text only) are what the signer's answer must be: a number,
	// a date, an email address, a pattern, limits (internal/fieldrules).
	// Written into the PDF with the field, so other readers keep to them
	// too, and checked when the signer signs.
	Rules *fieldrules.FieldRules `json:"rules,omitempty"`
	// Field names the document's own empty signature field this one is
	// placed at (the request screen offers each as a place to assign):
	// that field is taken out as the request's is added in its place, so
	// the signature goes in one field there, never in a field stacked
	// over another.
	Field string `json:"field,omitempty" maxLength:"200"`
}

// SignRequest is a request as its owner sees it.
type SignRequest struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Message   string     `json:"message"`
	Ordered   bool       `json:"ordered"`
	Status    string     `json:"status"`
	FileID    int64      `json:"fileId"`
	CreatedAt time.Time  `json:"createdAt"`
	SentAt    *time.Time `json:"sentAt,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// FinishedAt: completed, declined, cancelled or expired then.
	FinishedAt      *time.Time `json:"finishedAt,omitempty"`
	RemindDays      int        `json:"remindDays"`
	ResultPath      string     `json:"resultPath,omitempty"`
	CertificatePath string     `json:"certificatePath,omitempty"`
	// Record: the sealed signing record can be downloaded.
	Record bool `json:"record"`
	// Archive: the document has an archive timestamp, renewed by
	// ArchiveDue.
	Archive    bool       `json:"archive"`
	ArchiveDue *time.Time `json:"archiveDue,omitempty"`
	// LegalHold keeps the request from deletion.
	LegalHold bool `json:"legalHold"`
	// Trail: the audit trail's hash chain checked now.
	Trail   TrailState      `json:"trail"`
	Signers []RequestSigner `json:"signers,omitempty"`
	Fields  []SignField     `json:"fields,omitempty"`
	Events  []SignEvent     `json:"events,omitempty"`
}

// TrailState is the result of checking a trail's hash chain.
type TrailState struct {
	Intact bool   `json:"intact"`
	Head   string `json:"head,omitempty"`
	// Broken says where it stopped being what was recorded.
	Broken string `json:"broken,omitempty"`
}

// RequestSigner is one signer of a request.
type RequestSigner struct {
	ID       int64  `json:"id"`
	Position int    `json:"position"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Hearth   bool   `json:"hearth"`
	// Status unassigned: a placeholder, nobody named yet.
	Status   string     `json:"status" enum:"waiting,pending,signed,declined,unassigned"`
	SignedAt *time.Time `json:"signedAt,omitempty"`
	Reason   string     `json:"declinedReason,omitempty"`
	// Verify is the identity check, VerifiedAt and Verified its result.
	Verify     string     `json:"verify" enum:"link,email_code,account"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
	Verified   string     `json:"verified,omitempty"`
	// ConsentedAt: they agreed to sign electronically then.
	ConsentedAt *time.Time `json:"consentedAt,omitempty"`
	// PaperRequestedAt: they asked to sign on paper then.
	PaperRequestedAt *time.Time `json:"paperRequestedAt,omitempty"`
	// Link is the signer's address (only for the owner, and the signer).
	Link string `json:"link,omitempty"`
}

// SignField is one field.
type SignField struct {
	ID       int64   `json:"id"`
	SignerID int64   `json:"signerId"`
	Kind     string  `json:"kind"`
	Box      PageBox `json:"box"`
	Label    string  `json:"label,omitempty"`
	Value    string  `json:"value,omitempty"`
	// Rules: a text field's rules ("" kinds and any text: none).
	Rules *fieldrules.FieldRules `json:"rules,omitempty"`
}

// SignEvent is one entry of the audit trail.
type SignEvent struct {
	Seq          int       `json:"seq"`
	At           time.Time `json:"at"`
	Kind         string    `json:"kind"`
	Actor        string    `json:"actor"`
	IP           string    `json:"ip,omitempty"`
	UserAgent    string    `json:"userAgent,omitempty"`
	SHA256Before string    `json:"sha256Before,omitempty"`
	SHA256After  string    `json:"sha256After,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	Hash         string    `json:"hash"`
}

// linkToken is signer id's link secret.
func (s *Service) linkToken(id int64) string {
	k := hmac.New(sha256.New, s.d.MasterKey)
	k.Write([]byte("hearth signing link key"))
	m := hmac.New(sha256.New, k.Sum(nil))
	m.Write([]byte("signer:" + strconv.FormatInt(id, 10)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Link is a signer's address.
func (s *Service) Link(id int64) string { return s.d.Origin + "/sign/" + s.linkToken(id) }

// who names a signer in the trail and in signatures: "Name <email>", or
// the name alone for an account without an address.
func who(sg store.SignSigner) string {
	if sg.Email == "" {
		return sg.Name
	}
	return sg.Name + " <" + sg.Email + ">"
}

// fieldName is a request field's name in the PDF.
func fieldName(f store.SignField) string {
	if f.Kind == "signature" {
		return "hearth_sig_" + strconv.FormatInt(f.ID, 10)
	}
	return "hearth_field_" + strconv.FormatInt(f.ID, 10)
}

// truncate shortens s to at most n bytes without splitting a character
// (the database refuses broken UTF-8).
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Create sends a request for u.
func (s *Service) Create(ctx context.Context, u User, in NewSignRequest, c Client) (SignRequest, error) {
	fu := u.files()
	node, err := s.fileByID(ctx, fu, in.FileID)
	if err != nil {
		return SignRequest{}, err
	}
	if !node.Perm.Has(files.PermShare) {
		return SignRequest{}, ErrNoShare
	}
	doc, node, err := s.readPDF(ctx, fu, node.Path)
	if err != nil {
		return SignRequest{}, err
	}
	pages, err := s.pageCount(ctx, doc)
	if err != nil {
		return SignRequest{}, err
	}
	signers, err := s.checkSigners(ctx, in.Signers)
	if err != nil {
		return SignRequest{}, err
	}
	named := false
	for _, sg := range signers {
		named = named || !sg.placeholder
	}
	if !named {
		return SignRequest{}, ErrNobodyNamed
	}
	hasSig, err := checkFields(in.Fields, len(signers), pages)
	if err != nil {
		return SignRequest{}, err
	}
	for _, ok := range hasSig {
		if !ok {
			return SignRequest{}, ErrIncomplete
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSuffix(node.Name, path.Ext(node.Name))
	}
	var expires *time.Time
	if in.ExpiresDays > 0 {
		t := s.now().Add(time.Duration(in.ExpiresDays) * 24 * time.Hour)
		expires = &t
	}
	if in.RemindDays < 0 || in.RemindDays > 60 {
		return SignRequest{}, fault.Invalid("bad_reminder", "Reminders every 1 to 60 days, or none")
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
	sum := sha256Hex(doc)
	id, err := q.CreateSignRequest(ctx, store.CreateSignRequestParams{OwnerID: u.ID, FileID: node.ID, Folder: path.Dir(node.Path),
		Name: name, Message: strings.TrimSpace(in.Message), Ordered: in.Ordered, Doc: doc, DocSha256: sum,
		ExpiresAt: expires, RemindDays: int32(in.RemindDays)})
	if err != nil {
		return SignRequest{}, err
	}
	rows := make([]store.SignSigner, len(signers))
	ids := make([]int64, len(signers))
	for i, sg := range signers {
		if rows[i], err = s.insertSigner(ctx, q, id, i+1, sg); err != nil {
			return SignRequest{}, err
		}
		ids[i] = rows[i].ID
	}
	add, err := s.addFields(ctx, q, id, ids, in.Fields)
	if err != nil {
		return SignRequest{}, err
	}
	// The fields go into the document before anyone signs.
	prepared, err := s.withFields(ctx, doc, add, false)
	if err != nil {
		return SignRequest{}, err
	}
	if err := q.SetSignRequestDoc(ctx, store.SetSignRequestDocParams{ID: id, Doc: prepared, DocSha256: sha256Hex(prepared), Certs: [][]byte{}}); err != nil {
		return SignRequest{}, err
	}
	methods := make([]string, len(rows))
	for i, r := range rows {
		methods[i] = fmt.Sprintf("%d. %s: %s", r.Position, r.Name, r.VerifyMethod)
		if r.Status == "unassigned" {
			methods[i] = fmt.Sprintf("%d. %s: not assigned yet", r.Position, r.Name)
		}
	}
	if err := s.appendEvent(ctx, q, id, entry{kind: evCreated, actor: u.name(), client: c, before: sum, after: sha256Hex(prepared),
		// The file's name only: every signer gets this trail with the
		// record, and the folders above it are the sender's.
		detail: fmt.Sprintf("%d signers (%s), %d fields, from %s", len(rows), strings.Join(methods, "; "), len(in.Fields), node.Name)}); err != nil {
		return SignRequest{}, err
	}
	if err := q.SetSignRequestStatus(ctx, store.SetSignRequestStatusParams{ID: id, Status: "active"}); err != nil {
		return SignRequest{}, err
	}
	turn, _, err := s.advance(ctx, q, id, in.Ordered)
	if err != nil {
		return SignRequest{}, err
	}
	if err := s.appendEvent(ctx, q, id, entry{kind: evSent, actor: u.name(), client: c}); err != nil {
		return SignRequest{}, err
	}
	if in.DraftID != 0 {
		// The draft goes with the sending. Gone already, it was sent: the
		// answer was lost and Send pressed again must not mail everyone twice.
		n, err := q.DeleteSignDraft(ctx, store.DeleteSignDraftParams{ID: in.DraftID, OwnerID: u.ID})
		if err != nil {
			return SignRequest{}, err
		}
		if n == 0 {
			return SignRequest{}, fault.Conflict("draft_gone", "This draft was already sent or deleted")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return SignRequest{}, err
	}
	// Committed: what follows is done even when the person has closed the
	// page by then.
	ctx = context.WithoutCancel(ctx)
	for _, r := range turn {
		s.tellSigner(ctx, id, r, "invite")
	}
	s.schedule(ctx, id, in.RemindDays, expires)
	return s.Get(ctx, u, id)
}

// checkFields checks fields for n signers (by index) on a document of
// pages pages, and says which signers have a signature field.
func checkFields(fields []NewSignField, n, pages int) ([]bool, error) {
	hasSig := make([]bool, n)
	for _, f := range fields {
		if f.Signer < 0 || f.Signer >= n {
			return nil, fault.Invalid("bad_field", "A field names a signer that is not on the list")
		}
		if f.Box.Page < 1 || f.Box.Page > pages {
			return nil, fault.Invalid("bad_field", fmt.Sprintf("A field is on page %d; the document has %d", f.Box.Page, pages))
		}
		switch f.Kind {
		case "signature":
			hasSig[f.Signer] = true
		case "initials", "date", "name", "text":
		default:
			return nil, fault.Invalid("bad_field", "Fields are signature, initials, date, name or text")
		}
		if f.Rules != nil && f.Kind != "text" {
			return nil, fault.Invalid("bad_field", "Only a text field takes rules")
		}
	}
	return hasSig, nil
}

// insertSigner stores a checked signer of request at position, with the
// hash of their link token (derived from the row's id, so set after it).
func (s *Service) insertSigner(ctx context.Context, q *store.Queries, request int64, position int, sg checked) (store.SignSigner, error) {
	placeholder := tokenHash(fmt.Sprintf("pending:%d:%d:%d", request, position, s.now().UnixNano()))
	r, err := q.AddSigner(ctx, store.AddSignerParams{RequestID: request, Position: int32(position), UserID: sg.userID, Name: sg.name,
		Email: sg.email, TokenHash: placeholder, VerifyMethod: sg.verify})
	if err != nil {
		return r, err
	}
	r.TokenHash = tokenHash(s.linkToken(r.ID))
	if err := q.SetSignerToken(ctx, store.SetSignerTokenParams{ID: r.ID, TokenHash: r.TokenHash}); err != nil {
		return r, err
	}
	if sg.placeholder {
		r.Status = "unassigned"
		err = q.SetSignerStatus(ctx, store.SetSignerStatusParams{ID: r.ID, Status: r.Status})
	}
	return r, err
}

// addFields stores fields for the signers (their row ids by the fields'
// signer index) and returns the engine steps that add them to the
// document (doc 1) as form fields, a text field's rules with it.
func (s *Service) addFields(ctx context.Context, q *store.Queries, request int64, signerIDs []int64, fields []NewSignField) ([]pdfengine.Step, error) {
	var add []pdfengine.Step
	for _, f := range fields {
		// A text field's rules, made normal (refused when they cannot be
		// written); the signer must answer it, so it is Required.
		var rules []byte
		var n fieldrules.FieldRules
		if f.Rules != nil {
			n = *f.Rules
			n.Required, n.Custom = true, false
			var err error
			if n, err = n.Normal(); err != nil {
				return nil, err
			}
			rules, _ = json.Marshal(n)
		}
		row, err := q.AddSignField(ctx, store.AddSignFieldParams{RequestID: request, SignerID: signerIDs[f.Signer], Kind: f.Kind,
			Page: int32(f.Box.Page), X: f.Box.X, Y: f.Box.Y, W: f.Box.W, H: f.Box.H, Label: strings.TrimSpace(f.Label), Rules: rules})
		if err != nil {
			return nil, err
		}
		kind := "text"
		if f.Kind == "signature" {
			kind = "signature"
		}
		if f.Field != "" {
			add = append(add, pdfengine.Step{Tool: "form_delete_field", Args: map[string]any{"doc": 1, "field": f.Field}})
		}
		add = append(add, pdfengine.Step{Tool: "form_add_field", Args: map[string]any{"doc": 1, "page": f.Box.Page, "type": kind, "rect": f.Box.rect(), "name": fieldName(row)}})
		if f.Rules != nil {
			more, err := fieldrules.Steps(fieldName(row), n, 1)
			if err != nil {
				return nil, err
			}
			add = append(add, more...)
		}
	}
	return add, nil
}

// withFields runs the steps that add fields on doc and returns the
// result. incremental: saved as an update appended to doc, which is
// checked (a document already signed keeps its signatures only so);
// otherwise written afresh, as a request is when it is sent.
func (s *Service) withFields(ctx context.Context, doc []byte, add []pdfengine.Step, incremental bool) ([]byte, error) {
	save := map[string]any{"doc": 1, "path": "out.pdf"}
	if incremental {
		save["full"] = false
	}
	steps := append([]pdfengine.Step{{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}}}, add...)
	steps = append(steps, pdfengine.Step{Tool: "doc_save", Args: save})
	var out []byte
	if err := s.run(ctx, map[string][]byte{"in.pdf": doc}, steps, func(j *pdfengine.Job, _ *pdfengine.Report) error {
		var err error
		out, err = j.ReadFile("out.pdf")
		return err
	}); err != nil {
		return nil, err
	}
	if incremental && !bytes.HasPrefix(out, doc) {
		return nil, fmt.Errorf("signing: the engine rewrote the document instead of adding to it")
	}
	return out, nil
}

// checked is a signer, resolved.
type checked struct {
	// placeholder: nobody named yet (name is its label).
	placeholder bool
	userID      *int64
	name        string
	email       string
	verify      string
}

// checkSigners resolves Hearth accounts, checks addresses and that each
// signer's identity check can work for them; nobody may be on the list
// twice.
func (s *Service) checkSigners(ctx context.Context, in []NewRequestSigner) ([]checked, error) {
	if len(in) == 0 || len(in) > maxSigners {
		return nil, fault.Invalid("bad_signers", "One to 20 signers")
	}
	seen := map[string]bool{}
	out := make([]checked, 0, len(in))
	for i, sg := range in {
		var c checked
		if sg.Placeholder {
			label := strings.TrimSpace(sg.Name)
			if label == "" {
				label = fmt.Sprintf("Signer %d", i+1)
			}
			out = append(out, checked{placeholder: true, name: label, verify: VerifyLink})
			continue
		}
		if sg.Username != "" {
			row, err := s.q.GetUserByUsername(ctx, sg.Username)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fault.Invalid("bad_signer", "No account is called "+sg.Username)
			}
			if err != nil {
				return nil, err
			}
			id := row.ID
			c = checked{userID: &id, name: row.DisplayName, email: ""}
			if c.name == "" {
				c.name = row.Username
			}
			if row.Email != nil {
				c.email = *row.Email
			}
		} else {
			c = checked{name: strings.TrimSpace(sg.Name), email: strings.TrimSpace(sg.Email)}
			a, err := mail.ParseAddress(c.email)
			if err != nil || a.Address != c.email || strings.ContainsAny(c.email, "\r\n") {
				return nil, fault.Invalid("bad_signer", "Not an email address: "+sg.Email)
			}
			if c.name == "" {
				return nil, fault.Invalid("bad_signer", "Every signer needs a name")
			}
		}
		c.verify = sg.Verify
		switch sg.Verify {
		case VerifyLink:
		case VerifyEmailCode:
			if c.email == "" {
				return nil, fault.Invalid("bad_verify", c.name+" has no email address for a code")
			}
			if !s.mailOn() {
				return nil, ErrNoMail
			}
		case VerifyAccount:
			if c.userID == nil {
				return nil, fault.Invalid("bad_verify", c.name+" has no Hearth account to sign in with")
			}
		default:
			return nil, fault.Invalid("bad_verify", "Choose how "+c.name+" confirms who they are")
		}
		key := signerKey(c.userID, c.email)
		if seen[key] {
			return nil, fault.Invalid("bad_signer", c.name+" is on the list twice")
		}
		seen[key] = true
		out = append(out, c)
	}
	return out, nil
}

// signerKey is who a signer is, for refusing the same person twice: their
// account, or their address.
func signerKey(userID *int64, email string) string {
	if userID != nil {
		return "u:" + strconv.FormatInt(*userID, 10)
	}
	return strings.ToLower(email)
}

// owned loads a request u owns.
func (s *Service) owned(ctx context.Context, u User, id int64) (store.GetSignRequestRow, error) {
	r, err := s.q.GetSignRequest(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && r.OwnerID != u.ID) {
		return r, ErrNotFound
	}
	return r, err
}

func toRequest(r store.GetSignRequestRow) SignRequest {
	return SignRequest{ID: r.ID, Name: r.Name, Message: r.Message, Ordered: r.Ordered, Status: r.Status, FileID: r.FileID,
		CreatedAt: r.CreatedAt, SentAt: r.SentAt, ExpiresAt: r.ExpiresAt, FinishedAt: r.FinishedAt, RemindDays: int(r.RemindDays),
		ResultPath: r.ResultPath, CertificatePath: r.CertificatePath, Record: r.RecordSha256 != "", Archive: r.Archive,
		ArchiveDue: r.ArchiveDue, LegalHold: r.LegalHold}
}

func toSigner(r store.SignSigner) RequestSigner {
	return RequestSigner{ID: r.ID, Position: int(r.Position), Name: r.Name, Email: r.Email, Hearth: r.UserID != nil, Status: r.Status,
		SignedAt: r.SignedAt, Reason: r.DeclinedReason, Verify: r.VerifyMethod, VerifiedAt: r.VerifiedAt, Verified: r.VerifyDetail,
		ConsentedAt: r.ConsentedAt, PaperRequestedAt: r.PaperRequestedAt}
}

func toField(f store.SignField) SignField {
	return SignField{ID: f.ID, SignerID: f.SignerID, Kind: f.Kind, Box: PageBox{Page: int(f.Page), X: f.X, Y: f.Y, W: f.W, H: f.H}, Label: f.Label, Value: f.Value,
		Rules: rulesOf(f)}
}

// rulesOf is a field's stored rules, or nil (none, or unreadable).
func rulesOf(f store.SignField) *fieldrules.FieldRules {
	if len(f.Rules) == 0 {
		return nil
	}
	var r fieldrules.FieldRules
	if json.Unmarshal(f.Rules, &r) != nil {
		return nil
	}
	return &r
}

// Get is a request with its signers (and their links), fields and trail,
// the trail's hash chain checked.
func (s *Service) Get(ctx context.Context, u User, id int64) (SignRequest, error) {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return SignRequest{}, err
	}
	out := toRequest(r)
	signers, err := s.q.ListSigners(ctx, id)
	if err != nil {
		return SignRequest{}, err
	}
	for _, sg := range signers {
		v := toSigner(sg)
		if r.Status == "active" && (sg.Status == "waiting" || sg.Status == "pending") {
			v.Link = s.Link(sg.ID)
		}
		out.Signers = append(out.Signers, v)
	}
	fields, err := s.q.ListSignFields(ctx, id)
	if err != nil {
		return SignRequest{}, err
	}
	for _, f := range fields {
		out.Fields = append(out.Fields, toField(f))
	}
	events, head, verr := s.trailOf(ctx, s.q, id)
	var broken *trailBroken
	if verr != nil && !errors.As(verr, &broken) {
		return SignRequest{}, verr
	}
	out.Trail = TrailState{Intact: verr == nil, Head: head}
	if verr != nil {
		out.Trail.Broken = verr.Error()
	}
	for _, e := range events {
		out.Events = append(out.Events, SignEvent{Seq: e.Seq, At: e.At, Kind: e.Kind, Actor: e.Actor, IP: e.IP, UserAgent: e.UserAgent,
			SHA256Before: e.SHA256Before, SHA256After: e.SHA256After, Detail: e.Detail, Hash: e.Hash})
	}
	return out, nil
}

// Sent lists u's requests, newest first, with their signers.
func (s *Service) Sent(ctx context.Context, u User) ([]SignRequest, error) {
	rows, err := s.q.ListSentRequests(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]SignRequest, 0, len(rows))
	for _, r := range rows {
		v := toRequest(store.GetSignRequestRow(r))
		signers, err := s.q.ListSigners(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, sg := range signers {
			v.Signers = append(v.Signers, toSigner(sg))
		}
		out = append(out, v)
	}
	return out, nil
}

// SigningInboxItem is a request u is a signer of.
type SigningInboxItem struct {
	RequestID int64      `json:"requestId"`
	Name      string     `json:"name"`
	From      string     `json:"from"`
	Status    string     `json:"status"`
	Mine      string     `json:"mine" enum:"waiting,pending,signed,declined"`
	SentAt    *time.Time `json:"sentAt,omitempty"`
	SignedAt  *time.Time `json:"signedAt,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// Link opens the request to sign (or, once done, to read it).
	Link string `json:"link"`
}

// Inbox lists the requests u is asked to sign.
func (s *Service) Inbox(ctx context.Context, u User) ([]SigningInboxItem, error) {
	rows, err := s.q.ListInboxRequests(ctx, &u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]SigningInboxItem, 0, len(rows))
	names := map[int64]string{}
	for _, r := range rows {
		from, ok := names[r.OwnerID]
		if !ok {
			if o, err := s.userByID(ctx, r.OwnerID); err == nil {
				from = o.name()
			}
			names[r.OwnerID] = from
		}
		out = append(out, SigningInboxItem{RequestID: r.RequestID, Name: r.Name, From: from, Status: r.RequestStatus, Mine: r.SignerStatus,
			SentAt: r.SentAt, SignedAt: r.SignedAt, ExpiresAt: r.ExpiresAt, Link: "/sign/" + s.linkToken(r.SignerID)})
	}
	return out, nil
}

// Cancel closes an open request: its sender's, or one on a file of u's
// (standing.go).
func (s *Service) Cancel(ctx context.Context, u User, id int64, c Client) (SignRequest, error) {
	if _, err := s.owned(ctx, u, id); errors.Is(err, ErrNotFound) {
		return s.cancelOnFile(ctx, u, id, c)
	} else if err != nil {
		return SignRequest{}, err
	}
	if err := s.close(ctx, id, "cancelled", u.name(), c, ""); err != nil {
		return SignRequest{}, err
	}
	return s.Get(ctx, u, id)
}

// close ends an active request with status (cancelled, expired) in a
// transaction of its own, then tells everyone.
func (s *Service) close(ctx context.Context, id int64, status, actor string, c Client, detail string) error {
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := s.closeIn(ctx, s.q.WithTx(tx), id, status, actor, c, detail); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.afterClose(context.WithoutCancel(ctx), id, status, detail)
	return nil
}

// closeIn ends an active request with status inside the caller's
// transaction.
func (s *Service) closeIn(ctx context.Context, q *store.Queries, id int64, status, actor string, c Client, detail string) error {
	r, err := q.GetSignRequestForUpdate(ctx, id)
	if err != nil {
		return err
	}
	if r.Status != "active" {
		return ErrClosed
	}
	if status == "expired" {
		// Signed by everyone in time: it only waits for its closing work.
		signers, err := q.ListSigners(ctx, id)
		if err != nil {
			return err
		}
		if everyoneSigned(signers) {
			return ErrClosed
		}
	}
	if err := q.SetSignRequestStatus(ctx, store.SetSignRequestStatusParams{ID: id, Status: status}); err != nil {
		return err
	}
	return s.appendEvent(ctx, q, id, entry{kind: status, actor: actor, client: c, detail: detail})
}

// afterClose tells everyone a request closed unsigned and seals its
// record, so a declined or cancelled request is as well documented as a
// completed one (the record stays with Hearth; it goes into nobody's
// files).
func (s *Service) afterClose(ctx context.Context, id int64, status, detail string) {
	signers, _ := s.q.ListSigners(ctx, id)
	for _, sg := range signers {
		if sg.Status == "waiting" || sg.Status == "pending" {
			s.tellSigner(ctx, id, sg, status)
		}
	}
	s.tellOwner(ctx, id, status, detail)
	if err := s.Finish(ctx, id); err != nil {
		s.finishLater(ctx, id, err)
	}
}

// Remind mails every signer whose turn it is, now.
func (s *Service) Remind(ctx context.Context, u User, id int64, c Client) (SignRequest, error) {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return SignRequest{}, err
	}
	if r.Status != "active" {
		return SignRequest{}, ErrClosed
	}
	if stop, err := s.stopped(ctx, u.ID, r.FileID); err != nil {
		return SignRequest{}, err
	} else if stop {
		return SignRequest{}, ErrNoShare
	}
	if err := s.remindPending(ctx, id, u.name(), c); err != nil {
		return SignRequest{}, err
	}
	return s.Get(ctx, u, id)
}

func (s *Service) remindPending(ctx context.Context, id int64, actor string, c Client) error {
	signers, err := s.q.ListSigners(ctx, id)
	if err != nil {
		return err
	}
	for _, sg := range signers {
		if sg.Status != "pending" {
			continue
		}
		s.tellSigner(ctx, id, sg, "reminder")
		_ = s.q.SignerReminded(ctx, sg.ID)
		sid := sg.ID
		if err := s.recordEvent(ctx, id, entry{signer: &sid, kind: evReminded, actor: actor, client: c, detail: sg.Email}); err != nil {
			return err
		}
	}
	return nil
}

// ErrHeld refuses deleting a request under a legal hold.
var ErrHeld = fault.Conflict("legal_hold", "This request is on legal hold; release the hold first")

// Delete removes a request that is no longer open and not on hold.
func (s *Service) Delete(ctx context.Context, u User, id int64) error {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return err
	}
	if r.Status == "active" {
		return fault.Conflict("still_open", "Cancel the request before deleting it")
	}
	if r.LegalHold {
		return ErrHeld
	}
	return s.q.DeleteSignRequest(ctx, id)
}

// SetHold puts a request on legal hold (kept whatever the retention
// settings say, and not deletable) or releases it.
func (s *Service) SetHold(ctx context.Context, u User, id int64, hold bool, c Client) (SignRequest, error) {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return SignRequest{}, err
	}
	if r.LegalHold != hold {
		tx, err := s.d.Pool.Begin(ctx)
		if err != nil {
			return SignRequest{}, err
		}
		defer tx.Rollback(ctx)
		q := s.q.WithTx(tx)
		if err := q.SetLegalHold(ctx, store.SetLegalHoldParams{ID: id, LegalHold: hold}); err != nil {
			return SignRequest{}, err
		}
		detail := map[bool]string{true: "on", false: "released"}[hold]
		if err := s.appendEvent(ctx, q, id, entry{kind: evHold, actor: u.name(), client: c, detail: detail}); err != nil {
			return SignRequest{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return SignRequest{}, err
		}
	}
	return s.Get(ctx, u, id)
}

// Document is the request's document as it stands (signed so far, or the
// final file).
func (s *Service) Document(ctx context.Context, u User, id int64) ([]byte, string, error) {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return nil, "", err
	}
	d, err := s.q.SignRequestDoc(ctx, id)
	return d.Doc, r.Name + ".pdf", err
}

// Record is the request's sealed signing record, for its owner.
func (s *Service) Record(ctx context.Context, u User, id int64) ([]byte, string, error) {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return nil, "", err
	}
	rec, err := s.q.SignRequestRecord(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if len(rec.Record) == 0 {
		return nil, "", ErrNotFound
	}
	return rec.Record, r.Name + " (signing certificate).pdf", nil
}

// Expire closes requests past their date (the scheduler's sweep).
func (s *Service) Expire(ctx context.Context) error {
	ids, err := s.q.DueSignRequests(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.close(ctx, id, "expired", "Hearth", Client{}, ""); err != nil && !errors.Is(err, ErrClosed) {
			return err
		}
	}
	return nil
}
