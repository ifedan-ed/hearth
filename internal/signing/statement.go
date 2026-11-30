package signing

// The production statement: a plain technical account of how a request's
// records were produced, for a person who must certify computer-produced
// evidence (in Nigeria, the certificate of section 84(4) of the Evidence
// Act 2011, which identifies the document, describes how it was produced
// and the device involved, and is signed by a person responsible for the
// device's operation). Hearth can describe the system and the steps; it
// cannot give that certificate, which is the responsible person's own
// statement, signed by them. The statement says so in its first lines and
// is made on request, never stored.

import (
	"context"
	"fmt"
)

// Statement is request id's production statement as a PDF, for its owner.
func (s *Service) Statement(ctx context.Context, u User, id int64) ([]byte, string, error) {
	r, err := s.owned(ctx, u, id)
	if err != nil {
		return nil, "", err
	}
	rec, err := s.q.SignRequestRecord(ctx, id)
	if err != nil {
		return nil, "", err
	}
	_, head, terr := s.trailOf(ctx, s.q, id)
	tsa := s.d.Engine.TSA()
	if tsa == "" {
		tsa = "none set up"
	}
	chain := "intact: every event's hash checked at the time of this statement; head"
	if terr != nil {
		chain, head = "NOT intact: "+terr.Error(), ""
	}
	d := statementDoc{
		Made: s.now().UTC().Format(recordStamp),
		Records: [][2]string{
			{"Request", fmt.Sprintf("%d, \"%s\", status %s, sent by %s on %s", r.ID, r.Name, r.Status, u.name(), r.CreatedAt.UTC().Format(recordStamp))},
			{"Original document SHA-256", r.OriginalSha256},
			{"Document as kept now SHA-256", r.DocSha256},
		},
		Chain: chain,
		Head:  head,
		System: []string{
			fmt.Sprintf("Hearth, a self-hosted document system, build %s, at %s.", s.d.Build, s.d.Origin),
			"PDF signatures made by Hearth's PDF engine (hearth-pdf, on PdfCraft) as PAdES signatures (ETSI EN 319 142-1), each with a certificate issued for its signer by " + s.caName() + ".",
			"Timestamps from the timestamp authority at " + tsa + " (RFC 3161).",
			"Server times are the operating system's clock; timestamps are the authority's.",
			"This statement and the signing certificate are set as PDF/A-3 documents by Typst, from the request's records only.",
		},
		Steps: []string{
			"The sender chooses a PDF in their files, the signers, each signer's identity check and the fields; Hearth adds the fields to the document and records its SHA-256 before and after.",
			"Each signer opens their own link and passes their identity check (the link itself, a code mailed to them, or a Hearth sign-in); Hearth records the result.",
			"Each signer reads the disclosure and agrees to sign electronically (or declines, or asks for paper); Hearth records the answer and the text agreed to.",
			"Each signer adopts a signature and presses Sign; Hearth signs the document with a certificate issued for that signer at that moment, as an incremental update, and records the document's SHA-256 before and after.",
			"When all have signed, Hearth adds validation data and, when archiving, an archive timestamp; then it makes the signing certificate, attaches the audit trail to it and seals it with its own seal certificate and a timestamp.",
			"Every step above is an event in the audit trail with its time, network address and browser; each event carries a SHA-256 hash covering the event before it, so a later change to any event is detectable.",
		},
		Checks: "The documents can be checked without Hearth: any PAdES validator checks the signatures and the seal; " +
			"the audit trail inside the signing certificate can be checked with the published hash rule.",
	}
	if rec.RecordSha256 != "" {
		d.Records = append(d.Records, [2]string{"Signing certificate (sealed record) SHA-256", rec.RecordSha256})
	}
	doc, err := s.typeset(ctx, "statement.typ", d, nil)
	return doc, r.Name + " (how it was produced).pdf", err
}

// statementDoc is the statement's facts as its template
// (typst/statement.typ) reads them.
type statementDoc struct {
	Made    string      `json:"made"`
	Records [][2]string `json:"records"`
	Chain   string      `json:"chain"`
	// Head is the trail's last hash, when the chain is intact.
	Head   string   `json:"head"`
	System []string `json:"system"`
	Steps  []string `json:"steps"`
	Checks string   `json:"checks"`
}
