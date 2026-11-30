package signing

// Verifying signed PDFs: every signature in a file, as the PDF engine
// validates it (integrity, the certificate chain, the timestamp, changes
// made after signing), against Hearth's own authority and the system's
// trusted roots, with the PAdES level each reaches and whether the file
// carries its own validation data.

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"os"
	"strconv"
	"strings"

	"hearth/internal/pdfengine"
	"hearth/internal/signing/trail"
)

// SignatureCert is one certificate as the verify screen shows it.
type SignatureCert struct {
	Name       string `json:"name"`
	Subject    string `json:"subject"`
	Issuer     string `json:"issuer"`
	Email      string `json:"email,omitempty"`
	Serial     string `json:"serial"`
	ValidFrom  string `json:"validFrom"`
	ValidTo    string `json:"validTo"`
	SHA256     string `json:"sha256"`
	SelfSigned bool   `json:"selfSigned"`
}

// SignatureReport is one signature's verdict.
type SignatureReport struct {
	Field string `json:"field"`
	// Status: valid, unknown (intact, signer not trusted), invalid.
	Status      string          `json:"status"`
	Summary     string          `json:"summary"`
	Signer      string          `json:"signer"`
	Certificate *SignatureCert  `json:"certificate,omitempty"`
	Chain       []SignatureCert `json:"chain"`
	Date        string          `json:"date,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Location    string          `json:"location,omitempty"`
	Timestamp   bool            `json:"timestamp"`
	// TimestampTime is when the authority says the signature existed.
	TimestampTime string `json:"timestampTime,omitempty"`
	// DocTimestamp: a document timestamp, not a person's signature.
	DocTimestamp bool `json:"docTimestamp"`
	// Level is the PAdES level: B-B, B-T, B-LT or B-LTA.
	Level string `json:"level"`
	// Modification after signing: none, allowed or disallowed.
	Modification string   `json:"modification"`
	Changes      []string `json:"changes"`
	Details      []string `json:"details"`
	Revision     int      `json:"revision"`
}

// SignatureVerification is a file's signatures.
type SignatureVerification struct {
	FileID     int64             `json:"fileId"`
	Name       string            `json:"name"`
	Signatures []SignatureReport `json:"signatures"`
	AllValid   bool              `json:"allValid"`
	// LTV: the file carries validation data (a document security store).
	LTV     bool `json:"ltv"`
	LTVData struct {
		Certs int `json:"certs"`
		CRLs  int `json:"crls"`
		OCSPs int `json:"ocsps"`
	} `json:"ltvData"`
	// Trust names what was trusted.
	Trust string `json:"trust"`
	// Trail is the audit trail attached to a Hearth signing record,
	// checked against its hash rule (nil: the file carries none).
	Trail *TrailCheck `json:"trail,omitempty"`
}

// TrailCheck is an attached audit trail, checked.
type TrailCheck struct {
	Request  int64  `json:"request"`
	Origin   string `json:"origin"`
	Document string `json:"document"`
	// SignedSHA256 and SignedBytes name the signed document it is about.
	SignedSHA256 string `json:"signedSha256,omitempty"`
	SignedBytes  int    `json:"signedBytes,omitempty"`
	Events       int    `json:"events"`
	Head         string `json:"head"`
	Intact       bool   `json:"intact"`
	Broken       string `json:"broken,omitempty"`
}

// engineCert is a certificate as the engine reports it.
type engineCert struct {
	Name       string  `json:"name"`
	Subject    string  `json:"subject"`
	Issuer     string  `json:"issuer"`
	Email      *string `json:"email"`
	Serial     string  `json:"serial"`
	ValidFrom  string  `json:"valid_from"`
	ValidTo    string  `json:"valid_to"`
	SelfSigned bool    `json:"self_signed"`
	SHA256     string  `json:"sha256"`
}

func (c engineCert) summary() SignatureCert {
	out := SignatureCert{Name: c.Name, Subject: c.Subject, Issuer: c.Issuer, Serial: c.Serial, ValidFrom: c.ValidFrom, ValidTo: c.ValidTo, SHA256: c.SHA256, SelfSigned: c.SelfSigned}
	if c.Email != nil {
		out.Email = *c.Email
	}
	return out
}

// Verify checks every signature in a person's PDF.
func (s *Service) Verify(ctx context.Context, u User, fileID int64) (SignatureVerification, error) {
	fu := u.files()
	node, err := s.fileByID(ctx, fu, fileID)
	if err != nil {
		return SignatureVerification{}, err
	}
	doc, node, err := s.readPDF(ctx, fu, node.Path)
	if err != nil {
		return SignatureVerification{}, err
	}
	v, err := s.VerifyBytes(ctx, doc)
	v.FileID, v.Name = node.ID, node.Name
	return v, err
}

// checkAttachedTrail finds a Hearth audit trail attached to doc and
// checks it: every event's hash, and that the head it states is the one
// the events give.
func checkAttachedTrail(doc []byte) *TrailCheck {
	js := attachedJSON(doc, trail.Format)
	if js == nil {
		return nil
	}
	var ex trail.Export
	if err := json.Unmarshal(js, &ex); err != nil {
		return nil
	}
	tc := &TrailCheck{Request: ex.Request, Origin: ex.Origin, Document: ex.Document.Name, SignedSHA256: ex.Document.SignedSHA256,
		SignedBytes: ex.Document.SignedBytes, Events: len(ex.Events), Head: ex.Head}
	head, err := trail.Verify(ex.Request, ex.Events)
	switch {
	case err != nil:
		tc.Broken = err.Error()
	case head != ex.Head:
		tc.Broken = "the stated head is not the last event's hash"
	default:
		tc.Intact = true
	}
	return tc
}

// attachedJSON returns the first embedded file in a PDF that is JSON of
// the given format. It reads the file streams the way Hearth's PDF engine
// writes them (a direct /Length, Flate or no filter); a file written
// otherwise is simply not found, which Verify reports as no trail.
func attachedJSON(doc []byte, format string) []byte {
	for i := 0; ; {
		j := bytes.Index(doc[i:], []byte("/Type /EmbeddedFile"))
		if j < 0 {
			return nil
		}
		i += j + 1
		k := bytes.Index(doc[i:], []byte("stream"))
		if k < 0 {
			return nil
		}
		dict := doc[i : i+k]
		start := i + k + len("stream")
		if start < len(doc) && doc[start] == '\r' {
			start++
		}
		if start < len(doc) && doc[start] == '\n' {
			start++
		}
		end := bytes.Index(doc[start:], []byte("endstream"))
		if end < 0 {
			return nil
		}
		raw := doc[start : start+end]
		if bytes.Contains(dict, []byte("/FlateDecode")) {
			zr, err := zlib.NewReader(bytes.NewReader(raw))
			if err != nil {
				continue
			}
			raw, err = io.ReadAll(io.LimitReader(zr, 64<<20))
			if err != nil && len(raw) == 0 {
				continue
			}
		}
		var head struct {
			Format string `json:"format"`
		}
		if json.Unmarshal(bytes.TrimSpace(raw), &head) == nil && head.Format == format {
			return bytes.TrimSpace(raw)
		}
	}
}

// trustList is Hearth's authority and the system's roots, as one PEM.
func (s *Service) trustList(ctx context.Context) ([]byte, string, error) {
	ca, err := s.CACert(ctx)
	if err != nil {
		return nil, "", err
	}
	out := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca})
	trust := "Hearth's signing authority"
	if s.d.SystemRoots != "" {
		if sys, err := os.ReadFile(s.d.SystemRoots); err == nil {
			out = append(out, sys...)
			trust += " and the system's " + strconv.Itoa(strings.Count(string(sys), "BEGIN CERTIFICATE")) + " trusted roots"
		}
	}
	return out, trust, nil
}

// VerifyBytes checks every signature in doc.
func (s *Service) VerifyBytes(ctx context.Context, doc []byte) (SignatureVerification, error) {
	trust, desc, err := s.trustList(ctx)
	if err != nil {
		return SignatureVerification{}, err
	}
	out := SignatureVerification{Trust: desc, Signatures: []SignatureReport{}, Trail: checkAttachedTrail(doc)}
	err = s.run(ctx, map[string][]byte{"in.pdf": doc, "trust.pem": trust}, []pdfengine.Step{
		{Tool: "sign_trust", Args: map[string]any{"paths": []string{"trust.pem"}}},
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "sign_list", Args: map[string]any{"doc": 1}},
		{Tool: "hearth_dss", Args: map[string]any{"path": "in.pdf"}},
	}, func(_ *pdfengine.Job, rep *pdfengine.Report) error {
		var list struct {
			AllValid   bool `json:"all_valid"`
			Signatures []struct {
				Field         string       `json:"field"`
				Signed        bool         `json:"signed"`
				Status        string       `json:"status"`
				Summary       string       `json:"summary"`
				Signer        *string      `json:"signer"`
				Certificate   *engineCert  `json:"certificate"`
				Chain         []engineCert `json:"chain"`
				Date          *string      `json:"date"`
				Reason        *string      `json:"reason"`
				Location      *string      `json:"location"`
				SubFilter     *string      `json:"sub_filter"`
				Timestamp     bool         `json:"timestamp"`
				TimestampTime *string      `json:"timestamp_time"`
				Modification  string       `json:"modification"`
				Changes       []any        `json:"changes"`
				Details       []string     `json:"details"`
				Revision      int          `json:"revision"`
			} `json:"signatures"`
		}
		if err := rep.First(2, &list); err != nil {
			return err
		}
		var dss struct {
			Present bool `json:"present"`
			Certs   int  `json:"certs"`
			CRLs    int  `json:"crls"`
			OCSPs   int  `json:"ocsps"`
			VRI     int  `json:"vri"`
		}
		if err := rep.First(3, &dss); err != nil {
			return err
		}
		out.LTV = dss.Present
		out.LTVData.Certs, out.LTVData.CRLs, out.LTVData.OCSPs = dss.Certs, dss.CRLs, dss.OCSPs
		out.AllValid = list.AllValid
		// The newest document timestamp makes everything under it B-LTA.
		lastDocTS := -1
		for _, sg := range list.Signatures {
			if sg.SubFilter != nil && *sg.SubFilter == "ETSI.RFC3161" && sg.Revision > lastDocTS {
				lastDocTS = sg.Revision
			}
		}
		for _, sg := range list.Signatures {
			if !sg.Signed {
				continue
			}
			r := SignatureReport{Field: sg.Field, Status: sg.Status, Summary: sg.Summary, Timestamp: sg.Timestamp,
				Modification: sg.Modification, Details: sg.Details, Revision: sg.Revision, Chain: []SignatureCert{}, Changes: []string{}}
			if r.Details == nil {
				r.Details = []string{}
			}
			r.Signer = deref(sg.Signer)
			r.Date, r.Reason, r.Location, r.TimestampTime = deref(sg.Date), deref(sg.Reason), deref(sg.Location), deref(sg.TimestampTime)
			if sg.Certificate != nil {
				c := sg.Certificate.summary()
				r.Certificate = &c
			}
			for _, c := range sg.Chain {
				r.Chain = append(r.Chain, c.summary())
			}
			for _, c := range sg.Changes {
				if b, err := json.Marshal(c); err == nil {
					r.Changes = append(r.Changes, strings.Trim(string(b), `"`))
				}
			}
			r.DocTimestamp = sg.SubFilter != nil && *sg.SubFilter == "ETSI.RFC3161"
			switch {
			case r.DocTimestamp:
				r.Level = "document timestamp"
			case !sg.Timestamp:
				r.Level = "B-B"
			case lastDocTS > sg.Revision && dss.VRI > 0:
				r.Level = "B-LTA"
			case dss.VRI > 0:
				r.Level = "B-LT"
			default:
				r.Level = "B-T"
			}
			out.Signatures = append(out.Signatures, r)
		}
		return nil
	})
	return out, err
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
