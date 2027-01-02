package signing

// Verifying signed PDFs: every signature in a file, as the PDF engine
// validates it (integrity, the certificate chain, the timestamp, changes
// made after signing), against Hearth's own authority and the system's
// trusted roots, with the PAdES level each reaches and whether the file
// carries its own validation data.

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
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
	// TrailUnread: the file holds more attachments than are looked through
	// for a trail, so whether it carries one is not known. It says nothing
	// against the signatures, which are checked apart from it.
	TrailUnread bool `json:"trailUnread,omitempty"`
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
// the events give. The events are read one at a time and not kept: a few
// bytes of a file anyone may have made are an event of two hundred here.
func checkAttachedTrail(ctx context.Context, doc []byte) (*TrailCheck, error) {
	js, err := attachedJSON(ctx, doc, trail.Format)
	if err != nil || js == nil {
		return nil, err
	}
	// Of trail.Export only what is looked at.
	var ex struct {
		Request  int64                `json:"request"`
		Origin   string               `json:"origin"`
		Document trail.ExportDocument `json:"document"`
		Events   json.RawMessage      `json:"events"`
		Head     string               `json:"head"`
	}
	if err := json.Unmarshal(js, &ex); err != nil {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(ex.Events))
	if t, _ := dec.Token(); t != json.Delim('[') {
		return nil, nil
	}
	tc := &TrailCheck{Request: ex.Request, Origin: ex.Origin, Document: ex.Document.Name, SignedSHA256: ex.Document.SignedSHA256,
		SignedBytes: ex.Document.SignedBytes, Head: ex.Head}
	head, e := "", trail.Event{}
	for dec.More() {
		e = trail.Event{}
		if dec.Decode(&e) != nil {
			return nil, nil
		}
		tc.Events++
		if tc.Broken != "" {
			continue
		}
		if err := trail.Follows(ex.Request, tc.Events, head, e); err != nil {
			tc.Broken = err.Error()
		}
		head = e.Hash
	}
	if tc.Broken == "" && head != ex.Head {
		tc.Broken = "the stated head is not the last event's hash"
	}
	tc.Intact = tc.Broken == ""
	return tc, nil
}

// attachedJSON returns the first embedded file in a PDF that is JSON of
// the given format. It reads the file streams the way Hearth's PDF engine
// writes them (a direct /Length, Flate or no filter); a file written
// otherwise is simply not found, which Verify reports as no trail.
//
// It runs in the server on a file anyone may have made, so its work has an
// end: the file is gone through once, the first bytes of each attachment
// say whether it is worth unpacking (a trail begins with its format), and
// after maxLooked attachments or maxUnpacked bytes it gives up with
// errTrailUnread, as it does with ctx's error when the person leaves.
func attachedJSON(ctx context.Context, doc []byte, format string) ([]byte, error) {
	budget := int64(maxUnpacked)
	head := make([]byte, 512)
	br := bufio.NewReader(nil)
	var zr io.ReadCloser
	// unpack reads raw's first bytes into b, or all of raw.
	unpack := func(raw []byte, flate bool, limit int64) ([]byte, error) {
		if !flate {
			return raw[:min(int64(len(raw)), limit)], nil
		}
		br.Reset(bytes.NewReader(raw))
		var err error
		if zr == nil {
			zr, err = zlib.NewReader(br)
		} else {
			err = zr.(zlib.Resetter).Reset(br, nil)
		}
		if err != nil {
			return nil, err
		}
		if limit <= int64(len(head)) {
			n, _ := io.ReadFull(zr, head[:limit])
			return head[:n], nil
		}
		return io.ReadAll(io.LimitReader(zr, limit))
	}
	for looked := 0; ; looked++ {
		j := bytes.Index(doc, []byte("/Type /EmbeddedFile"))
		if j < 0 {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if looked == maxLooked {
			return nil, errTrailUnread
		}
		doc = doc[j:]
		k := bytes.Index(doc, []byte("stream"))
		if k < 0 {
			return nil, nil
		}
		flate := bytes.Contains(doc[:k], []byte("/FlateDecode"))
		doc = bytes.TrimPrefix(doc[k+len("stream"):], []byte("\r"))
		doc = bytes.TrimPrefix(doc, []byte("\n"))
		end := bytes.Index(doc, []byte("endstream"))
		if end < 0 {
			return nil, nil
		}
		raw := doc[:end]
		doc = doc[end:]
		if b, err := unpack(raw, flate, int64(len(head))); err != nil || !bytes.Contains(b, []byte(format)) {
			continue
		}
		b, err := unpack(raw, flate, budget+1)
		if budget -= int64(len(b)); budget < 0 {
			return nil, errTrailUnread
		}
		if err != nil && len(b) == 0 {
			continue
		}
		var is struct {
			Format string `json:"format"`
		}
		if json.Unmarshal(bytes.TrimSpace(b), &is) == nil && is.Format == format {
			return bytes.TrimSpace(b), nil
		}
	}
}

// How far attachedJSON looks: more attachments than any portfolio has, and
// far more than the longest trail unpacked.
const (
	maxLooked   = 200_000
	maxUnpacked = 16 << 20
)

// errTrailUnread: the file holds too much to look through for a trail.
var errTrailUnread = errors.New("signing: too many attachments to look for an audit trail")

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
	out := SignatureVerification{Trust: desc, Signatures: []SignatureReport{}}
	switch out.Trail, err = checkAttachedTrail(ctx, doc); {
	case errors.Is(err, errTrailUnread):
		out.TrailUnread = true
	case err != nil:
		return SignatureVerification{}, err
	}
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
