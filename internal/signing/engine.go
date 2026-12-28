package signing

// The PDF engine's part in signing: one job per step a person takes, each
// the engine tools in order (internal/pdfengine). Positions on a page are
// in points from the top-left of the page as displayed, as the engine's
// form and image tools take them and as the browser measures them.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"hearth/internal/fault"
	"hearth/internal/pdfengine"
)

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func faultInvalid(code, msg string) error { return fault.Invalid(code, msg) }

// PageBox is a rectangle on a page: points from the top-left of the page as
// displayed.
type PageBox struct {
	Page int     `json:"page" minimum:"1"`
	X    float64 `json:"x" minimum:"0"`
	Y    float64 `json:"y" minimum:"0"`
	W    float64 `json:"w" minimum:"8" maximum:"2000"`
	H    float64 `json:"h" minimum:"8" maximum:"2000"`
}

func (b PageBox) rect() []float64 { return []float64{b.X, b.Y, b.X + b.W, b.Y + b.H} }

// identity is a certificate and key as the engine takes them.
type identity struct {
	p12      []byte
	password string
	// hearth: issued by Hearth's authority, so its fresh revocation list
	// goes into the validation data.
	hearth bool
}

// run runs steps in a fresh job with the given files, and hands the job
// to read before it is removed. An engine refusal comes back as a 422
// with the engine's words.
func (s *Service) run(ctx context.Context, in map[string][]byte, steps []pdfengine.Step, read func(*pdfengine.Job, *pdfengine.Report) error) error {
	if !s.d.Engine.Enabled() {
		return ErrNoEngine
	}
	j, err := s.d.Engine.NewJob()
	if err != nil {
		return err
	}
	defer j.Close()
	for name, data := range in {
		if err := j.PutBytes(name, data); err != nil {
			return err
		}
	}
	rep, err := j.Run(ctx, steps)
	var se *pdfengine.StepError
	if errors.As(err, &se) {
		return se.Fault()
	}
	if err != nil {
		return err
	}
	return read(j, rep)
}

// signature is one certificate signature to make.
type signature struct {
	// field signs an existing empty signature field; with box instead, a
	// field is added there first (Box.Page set), or the signature is
	// invisible (neither).
	field  string
	box    *PageBox
	reason string
	// mark is the picture shown in the signature (PNG); nil: the name.
	mark []byte
	// hideDetails leaves the signer's name, the date and their labels
	// ("Digitally signed by", "Date: ") off the visible signature: the
	// picture alone fills the box (with no picture the box is left
	// blank). The certificate, the signing time and the timestamp stay in
	// the signature itself, where a validator's signature panel shows
	// them; only the drawn words go.
	hideDetails bool
}

// noDetails is the engine's appearance with every line of text off (the
// engine shows name, date and labels by default; reason, location and the
// certificate's subject are off already).
var noDetails = map[string]any{"name": false, "date": false, "labels": false, "reason": false, "location": false, "distinguished_name": false}

// certSign makes certificate signatures on doc, each an incremental
// update so earlier ones stay valid, then (with a timestamp authority)
// adds the long-term validation data. Returns the signed file and the
// certificates involved (for later validation data).
//
// fill, when not empty, fills form fields first (name to value), saved as
// its own incremental update: filling in a form is a change earlier
// signatures allow.
func (s *Service) certSign(ctx context.Context, doc []byte, id identity, fill map[string]any, sigs []signature, ltv bool) ([]byte, [][]byte, error) {
	in := map[string][]byte{"d0.pdf": doc, "id.p12": id.p12}
	var steps []pdfengine.Step
	cur := "d0.pdf"
	if len(fill) > 0 {
		steps = append(steps,
			pdfengine.Step{Tool: "doc_open", Args: map[string]any{"path": cur}},
			pdfengine.Step{Tool: "form_fill", Args: map[string]any{"doc": 1, "values": fill}},
			pdfengine.Step{Tool: "doc_save", Args: map[string]any{"doc": 1, "full": false}},
		)
	}
	for i, sg := range sigs {
		field := sg.field
		if field == "" && sg.box != nil {
			// A new field, saved first (incrementally) and then signed.
			field = fmt.Sprintf("HearthSignature%d", len(steps)+1)
			steps = append(steps,
				pdfengine.Step{Tool: "doc_open", Args: map[string]any{"path": cur}},
				pdfengine.Step{Tool: "form_add_field", Args: map[string]any{"doc": openCount(steps) + 1, "page": sg.box.Page, "type": "signature", "rect": sg.box.rect(), "name": field}},
				pdfengine.Step{Tool: "doc_save", Args: map[string]any{"doc": openCount(steps) + 1, "full": false}},
			)
		}
		args := map[string]any{"path": cur, "out": fmt.Sprintf("d%d.pdf", i+1), "id": "id.p12", "password": id.password, "reason": sg.reason}
		if field != "" {
			args["field"] = field
		}
		if sg.mark != nil {
			name := fmt.Sprintf("mark%d.png", i)
			in[name] = sg.mark
			args["graphic"] = map[string]any{"image": name}
		}
		if sg.hideDetails {
			args["appearance"] = noDetails
		}
		if tsa := s.d.Engine.TSA(); tsa != "" {
			args["tsa"] = tsa
		}
		steps = append(steps, pdfengine.Step{Tool: "hearth_sign", Args: args})
		cur = fmt.Sprintf("d%d.pdf", i+1)
	}
	var out []byte
	var certs [][]byte
	err := s.run(ctx, in, steps, func(j *pdfengine.Job, rep *pdfengine.Report) error {
		var err error
		if out, err = j.ReadFile(cur); err != nil {
			return err
		}
		for _, st := range rep.Steps {
			if st.Tool != "hearth_sign" || len(st.Result) == 0 {
				continue
			}
			var r struct {
				Certs []string `json:"certs"`
			}
			if err := json.Unmarshal(st.Result[0], &r); err != nil {
				return err
			}
			for _, name := range r.Certs {
				c, err := j.ReadFile(name)
				if err != nil {
					return err
				}
				certs = append(certs, c)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if ltv && s.d.Engine.TSA() != "" {
		if out, err = s.addLTV(ctx, out, certs, false); err != nil {
			return nil, nil, err
		}
	}
	return out, certs, nil
}

// openCount is how many documents the steps so far opened (doc ids are
// handed out in order, from 1).
func openCount(steps []pdfengine.Step) int {
	n := 0
	for _, st := range steps {
		if st.Tool == "doc_open" || st.Tool == "doc_create" {
			n++
		}
	}
	return n
}

// addLTV adds the validation data (PAdES B-LT): the given certificates,
// a revocation list from Hearth's authority issued now (after the
// signatures, as validators want), and the OCSP answers or lists the
// other certificates name. With archive, a document timestamp then goes
// over everything (B-LTA); run again on an archived file, it adds the
// validation data for the last timestamp and a new one over it, which is
// how an archive timestamp is renewed (archive.go). Needs a timestamp
// authority.
func (s *Service) addLTV(ctx context.Context, doc []byte, certs [][]byte, archive bool) ([]byte, error) {
	crl, err := s.CRL(ctx)
	if err != nil {
		return nil, err
	}
	caDER, err := s.CACert(ctx)
	if err != nil {
		return nil, err
	}
	in := map[string][]byte{"in.pdf": doc, "hearth.crl": crl, "ca.der": caDER}
	crls := []string{"hearth.crl"}
	if s.evidence != nil {
		for i, c := range s.evidence() {
			n := fmt.Sprintf("extra%d.crl", i)
			in[n] = c
			crls = append(crls, n)
		}
	}
	names := []string{"ca.der"}
	for i, c := range certs {
		n := fmt.Sprintf("c%d.der", i)
		in[n] = c
		names = append(names, n)
	}
	args := map[string]any{"path": "in.pdf", "out": "out.pdf", "certs": names, "crls": crls, "fetch": true}
	if archive {
		args["archive"], args["tsa"] = true, s.d.Engine.TSA()
	}
	var out []byte
	err = s.run(ctx, in, []pdfengine.Step{{Tool: "hearth_ltv", Args: args}}, func(j *pdfengine.Job, _ *pdfengine.Report) error {
		var err error
		out, err = j.ReadFile("out.pdf")
		return err
	})
	return out, err
}

// stamp draws a picture onto a page (a signature without a certificate,
// Fill & Sign style). It changes the page itself, so it is for documents
// nobody has signed with a certificate yet.
func (s *Service) stamp(ctx context.Context, doc, png []byte, box PageBox) ([]byte, error) {
	var out []byte
	err := s.run(ctx, map[string][]byte{"in.pdf": doc, "mark.png": png}, []pdfengine.Step{
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "page_add_image", Args: map[string]any{"doc": 1, "page": box.Page, "path": "mark.png", "rect": pdfengine.FitPNG(png, box.rect())}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "out.pdf"}},
	}, func(j *pdfengine.Job, _ *pdfengine.Report) error {
		var err error
		out, err = j.ReadFile("out.pdf")
		return err
	})
	return out, err
}

// ErrDynamicXFA refuses to sign a dynamic XFA form: its pages are laid out
// by the viewer from the form, and any save by the engine (adding a
// signature field, a signature, a picture) writes the laid-out pages
// back as page content, which blanks them for viewers that do not read
// XFA. The PDF workspace refuses changes to such a form the same way
// (internal/pdfops, the same code), so a screen handles both alike.
var ErrDynamicXFA = fault.Invalid("xfa_dynamic", "This is a dynamic XFA form: it can be read here, not signed. Signing would blank its pages for most viewers.")

// pageCount reads a PDF's number of pages (and that it opens at all), and
// refuses a dynamic XFA form (ErrDynamicXFA).
func (s *Service) pageCount(ctx context.Context, doc []byte) (int, error) {
	var n int
	err := s.run(ctx, map[string][]byte{"in.pdf": doc}, []pdfengine.Step{
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "doc_info", Args: map[string]any{"doc": 1}},
	}, func(_ *pdfengine.Job, rep *pdfengine.Report) error {
		var r struct {
			Pages int `json:"pages"`
		}
		var info struct {
			XFA *string `json:"xfa"`
		}
		if err := rep.First(0, &r); err != nil {
			return err
		}
		if err := rep.First(1, &info); err != nil {
			return err
		}
		if info.XFA != nil && *info.XFA == "dynamic" {
			return ErrDynamicXFA
		}
		n = r.Pages
		return nil
	})
	return n, err
}
