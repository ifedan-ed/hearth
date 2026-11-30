package signing

// The signing record (the "signing certificate" PDF): what was signed, by
// whom, how each signer was identified and agreed, when and from where,
// with the document's fingerprints at each step, and the whole audit
// trail attached to it as audit-trail.json (trail.Export) with its last
// hash. The record is sealed: signed with Hearth's seal certificate,
// timestamped, given its validation data and, when archiving, an archive
// timestamp. So the trail is kept twice: in Hearth's database, where its
// hash chain shows any later change, and inside a sealed PDF that any
// PDF validator checks and anyone can read without Hearth.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"hearth/internal/db/store"
	"hearth/internal/signing/trail"
)

// recordStamp is how times are written in the record.
const recordStamp = "2006-01-02 15:04:05 UTC"

// methodWords names an identity check for the record and the screens.
var methodWords = map[string]string{
	VerifyLink:      "the signing link",
	VerifyEmailCode: "a code sent by email",
	VerifyAccount:   "a Hearth sign-in",
}

// exportTrail is the request's trail with what it is about, as it goes
// into the record.
func (s *Service) exportTrail(ctx context.Context, r store.GetSignRequestRow, signers []store.SignSigner, events []trail.Event, head string, doc []byte) (trail.Export, error) {
	out := trail.Export{Format: trail.Format, Request: r.ID, Origin: s.d.Origin, Events: events, Head: head, Texts: map[string]string{},
		Document: trail.ExportDocument{Name: r.Name, OriginalSHA256: r.OriginalSha256, Status: r.Status}}
	if r.Status == "completed" {
		out.Document.SignedSHA256, out.Document.SignedBytes = sha256Hex(doc), len(doc)
	}
	for _, sg := range signers {
		es := trail.ExportSigner{ID: sg.ID, Position: int(sg.Position), Name: sg.Name, Email: sg.Email, Status: sg.Status,
			Method: sg.VerifyMethod, Verified: sg.VerifyDetail, VerifiedAt: sg.VerifiedAt, ConsentedAt: sg.ConsentedAt,
			Disclosure: sg.ConsentSha256, SignedAt: sg.SignedAt}
		if sg.UserID != nil {
			if u, err := s.userByID(ctx, *sg.UserID); err == nil {
				es.Account = u.Username
			}
		}
		if sg.ConsentSha256 != "" {
			text, err := s.q.GetDisclosure(ctx, sg.ConsentSha256)
			if err != nil {
				return out, err
			}
			out.Texts[sg.ConsentSha256] = text
		}
		out.Signers = append(out.Signers, es)
	}
	return out, nil
}

// recordDoc is the record's facts as its template (typst/record.typ)
// reads them: every value a string or number, already in words, so the
// template only places them.
type recordDoc struct {
	Title      string          `json:"title"`
	Request    int64           `json:"request"`
	Sender     string          `json:"sender"`
	Keeper     string          `json:"keeper"`
	Document   recordDocument  `json:"document"`
	Signers    []recordSigner  `json:"signers"`
	Events     []recordEvent   `json:"events"`
	Head       string          `json:"head"`
	Attachment string          `json:"attachment"`
	Closing    []string        `json:"closing"`
	Texts      []recordDisclos `json:"disclosures"`
}

type recordDocument struct {
	Name     string  `json:"name"`
	Original string  `json:"original"`
	Signed   *string `json:"signed"`
	// SignedNote says what the signed hash covers.
	SignedNote string `json:"signedNote"`
}

type recordSigner struct {
	Position int    `json:"position"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Account  string `json:"account"`
	// Lines are label and value pairs: the identity check, the consent,
	// the signature.
	Lines [][2]string `json:"lines"`
}

type recordEvent struct {
	Seq    int    `json:"seq"`
	Date   string `json:"date"`
	Time   string `json:"time"`
	Kind   string `json:"kind"`
	Actor  string `json:"actor"`
	From   string `json:"from"`
	Detail string `json:"detail"`
	// Hashes are label and fingerprint pairs, in monospace.
	Hashes [][2]string `json:"hashes"`
}

type recordDisclos struct {
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
}

// recordData is the record's readable pages as data: what it says is
// what the plain-text record said before it was set by Typst, a table
// for the trail instead of indented lines.
func (s *Service) recordData(owner User, ex trail.Export) recordDoc {
	title := map[string]string{"completed": "Signing certificate"}[ex.Document.Status]
	if title == "" {
		title = "Signing record (" + ex.Document.Status + ")"
	}
	d := recordDoc{Title: title, Request: ex.Request, Sender: owner.name(), Keeper: hostOf(s.d.Origin), Head: ex.Head,
		Attachment: "Audit trail (" + ex.Format + ")", Signers: []recordSigner{}, Events: []recordEvent{}, Texts: []recordDisclos{},
		Document: recordDocument{Name: ex.Document.Name, Original: ex.Document.OriginalSHA256}}
	if ex.Document.SignedSHA256 != "" {
		sum := ex.Document.SignedSHA256
		d.Document.Signed = &sum
		d.Document.SignedNote = fmt.Sprintf("Of its first %d bytes; an archive timestamp added later appends to the file.", ex.Document.SignedBytes)
	}
	for _, sg := range ex.Signers {
		rs := recordSigner{Position: sg.Position, Name: sg.Name, Email: sg.Email, Account: sg.Account}
		id := "not done"
		if sg.VerifiedAt != nil {
			id = sg.Verified + ", " + sg.VerifiedAt.UTC().Format(recordStamp)
		}
		rs.Lines = append(rs.Lines, [2]string{"Identified by " + methodWords[sg.Method], id})
		if sg.ConsentedAt != nil {
			rs.Lines = append(rs.Lines, [2]string{"Agreed to sign electronically",
				sg.ConsentedAt.UTC().Format(recordStamp) + " (disclosure " + sg.Disclosure[:16] + ")"})
		}
		if sg.SignedAt != nil {
			rs.Lines = append(rs.Lines, [2]string{"Signed", sg.SignedAt.UTC().Format(recordStamp)})
		} else {
			rs.Lines = append(rs.Lines, [2]string{"Status", sg.Status})
		}
		d.Signers = append(d.Signers, rs)
	}
	for _, e := range ex.Events {
		re := recordEvent{Seq: e.Seq, Date: e.At.UTC().Format("2006-01-02"), Time: e.At.UTC().Format("15:04:05"), Kind: e.Kind,
			Actor: e.Actor, Detail: e.Detail}
		if e.IP != "" || e.UserAgent != "" {
			re.From = "from " + e.IP + ", " + truncate(e.UserAgent, 300)
		}
		if e.SHA256After != "" {
			re.Hashes = append(re.Hashes, [2]string{"before", e.SHA256Before}, [2]string{"after", e.SHA256After})
		}
		re.Hashes = append(re.Hashes, [2]string{"event hash", e.Hash})
		d.Events = append(d.Events, re)
	}
	d.Closing = []string{
		fmt.Sprintf("The audit trail is attached to this PDF as audit-trail.json, in the format %s.", trail.Format),
		fmt.Sprintf("Each signature in the document was made with a certificate issued for its signer by %s.", s.caName()),
		"This record is sealed by Hearth's signing service; its authority's certificate is at " + s.CertURL(),
	}
	// In a fixed order (by fingerprint), so the same request always gives
	// the same pages.
	sums := make([]string, 0, len(ex.Texts))
	for sum := range ex.Texts {
		sums = append(sums, sum)
	}
	sort.Strings(sums)
	for _, sum := range sums {
		d.Texts = append(d.Texts, recordDisclos{SHA256: sum, Text: ex.Texts[sum]})
	}
	return d
}

// sealRecord makes, seals and keeps the request's record (also told in
// the trail, with the record's hash), and returns it.
func (s *Service) sealRecord(ctx context.Context, id int64) ([]byte, error) {
	r, err := s.q.GetSignRequest(ctx, id)
	if err != nil {
		return nil, err
	}
	owner, err := s.userByID(ctx, r.OwnerID)
	if err != nil {
		return nil, err
	}
	signers, err := s.q.ListSigners(ctx, id)
	if err != nil {
		return nil, err
	}
	events, head, err := s.trailOf(ctx, s.q, id)
	if err != nil {
		// A broken chain is not sealed as if it were whole.
		return nil, err
	}
	d, err := s.q.SignRequestDoc(ctx, id)
	if err != nil {
		return nil, err
	}
	ex, err := s.exportTrail(ctx, r, signers, events, head, d.Doc)
	if err != nil {
		return nil, err
	}
	js, err := json.MarshalIndent(ex, "", " ")
	if err != nil {
		return nil, err
	}
	// Set by Typst with the trail attached (typeset.go); the PDF engine
	// then seals it.
	doc, err := s.typeset(ctx, "record.typ", s.recordData(owner, ex), jobFiles{"audit-trail.json": js})
	if err != nil {
		return nil, err
	}
	seal, err := s.seal(ctx)
	if err != nil {
		return nil, err
	}
	p12, pw, err := s.p12(ctx, seal)
	if err != nil {
		return nil, err
	}
	out, certs, err := s.certSign(ctx, doc, identity{p12: p12, password: pw, hearth: true}, nil,
		[]signature{{reason: fmt.Sprintf("Signing record of request %d; audit trail head %s", r.ID, head)}}, false)
	if err != nil {
		return nil, err
	}
	if s.d.Engine.TSA() != "" {
		if out, err = s.addLTV(ctx, out, certs, r.Status == "completed" && s.archiving(ctx)); err != nil {
			return nil, err
		}
	}
	sum := sha256Hex(out)
	if err := s.q.SetSignRequestRecord(ctx, store.SetSignRequestRecordParams{ID: id, Record: out, RecordSha256: sum, TrailHead: head}); err != nil {
		return nil, err
	}
	if err := s.recordEvent(ctx, id, entry{kind: evSealed, actor: "Hearth", after: sum,
		detail: fmt.Sprintf("Signing record sealed over the trail up to event %d", len(events))}); err != nil {
		return nil, err
	}
	return out, nil
}

// archiving reports whether completed documents get archive timestamps.
func (s *Service) archiving(ctx context.Context) bool {
	set, err := s.settings(ctx)
	return err == nil && set.Archive == "all" && s.d.Engine.TSA() != ""
}
