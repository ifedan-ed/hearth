package signing

// Signing a document's own signature field (SelfSign.Field), the way ISO
// 32000 and PAdES mean it: the signature dictionary becomes the field's
// /V, its look goes into the field's existing widget, and the whole is
// an update appended to the file. Nothing is added to a page, so a form
// whose security settings allow filling and signing but not changes to
// its content (bit 9 without bit 4, as the /P -1052 forms Word and
// Acrobat write) can be signed with a certificate, its flags and
// passwords untouched; earlier signatures stay intact.
//
// Two things are checked here rather than left to the engine's words:
// the field must be one of the document's signature fields and not
// signed yet, with a certificate or by hand (before any work), and the signature must not break an
// earlier one. The second is decided by the engine's own validator on
// the signed result, before it is written anywhere: an earlier signature
// whose changes after signing were allowed and are now disallowed was
// broken by this one, which is what a FieldMDP lock naming the field
// (or a certification that allows no changes) means. Reading the locks
// ourselves would be a second reading of /Lock, FieldMDP and DocMDP next
// to the validator's; asking the validator keeps one.

import (
	"context"
	"fmt"

	"hearth/internal/fault"
	"hearth/internal/pdfdetect"
	"hearth/internal/pdfengine"
)

var (
	// ErrNoSignatureField: the request names a field the document has no
	// signature field of.
	ErrNoSignatureField = fault.Invalid("no_signature_field", "This document has no signature field of that name")
	// ErrFieldSigned: the field is signed already, with a certificate
	// or by hand.
	ErrFieldSigned = pdfdetect.ErrSigned
	// ErrFieldLocked: signing the field would break an earlier signature
	// that locks it (FieldMDP) or allows no changes (DocMDP).
	ErrFieldLocked = fault.Conflict("field_locked", "An earlier signature allows no other here: signing would break it")
	// ErrPictureBreaks: a picture drawn on a signed document, in a
	// signature field of it or on its page. A certificate signature in an empty field is a change
	// signatures allow (form filling); a new look on a field that takes no
	// value is not, and validators (pyHanko) then judge the earlier
	// signatures modified. The workspace's sign_field refuses it the same
	// way (breaks_signatures).
	ErrPictureBreaks = fault.Conflict("breaks_signatures", "This PDF is signed: a picture on it would make its signatures invalid. Sign with a certificate instead.")
)

// sigField is one signature field as the engine's validator lists it.
type sigField struct {
	// Signed: it holds a certificate signature or a document timestamp.
	Signed bool
	// Picture: signed by hand (a picture drawn in it, the field made
	// read-only): taken as well, though no digital signature.
	Picture bool
	// Modification after signing, for a signed one: none, allowed or
	// disallowed.
	Modification string
	// Status, for a signed one: valid, unknown or invalid.
	Status string
}

// signatureFields lists doc's signature fields by fully qualified name:
// the validator's list, and which hold a picture signed by hand (the
// form's fields).
func (s *Service) signatureFields(ctx context.Context, doc []byte) (map[string]sigField, error) {
	out := map[string]sigField{}
	err := s.run(ctx, map[string][]byte{"in.pdf": doc}, []pdfengine.Step{
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "sign_list", Args: map[string]any{"doc": 1}},
		{Tool: "form_fields", Args: map[string]any{"doc": 1}},
	}, func(_ *pdfengine.Job, rep *pdfengine.Report) error {
		var list struct {
			Signatures []struct {
				Field        string `json:"field"`
				Signed       bool   `json:"signed"`
				Status       string `json:"status"`
				Modification string `json:"modification"`
			} `json:"signatures"`
		}
		if err := rep.First(1, &list); err != nil {
			return err
		}
		for _, sg := range list.Signatures {
			out[sg.Field] = sigField{Signed: sg.Signed, Modification: sg.Modification, Status: sg.Status}
		}
		var form struct {
			Fields []struct {
				Name    string `json:"name"`
				Type    string `json:"type"`
				Picture bool   `json:"picture"`
			} `json:"fields"`
		}
		if err := rep.First(2, &form); err != nil {
			return err
		}
		for _, f := range form.Fields {
			if f.Type != "signature" {
				continue
			}
			// An empty signature field the validator's list leaves out is
			// one all the same.
			sf := out[f.Name]
			sf.Picture = f.Picture
			out[f.Name] = sf
		}
		return nil
	})
	return out, err
}

// unsignedField checks that name is one of before's signature fields and
// not signed yet, with a certificate or by hand.
func unsignedField(before map[string]sigField, name string) error {
	f, ok := before[name]
	switch {
	case !ok:
		return ErrNoSignatureField
	case f.Signed || f.Picture:
		return ErrFieldSigned
	}
	return nil
}

// newFieldName is a name for a signature field added to a document that
// has the signature fields before: the first HearthSignature<n> none has,
// so a document signed in a box can be signed in another.
func newFieldName(before map[string]sigField) string {
	for n := 1; ; n++ {
		name := fmt.Sprintf("HearthSignature%d", n)
		if _, taken := before[name]; !taken {
			return name
		}
	}
}

// signedAlready says whether any of before holds a certificate signature
// or a document timestamp.
func signedAlready(before map[string]sigField) bool {
	for _, f := range before {
		if f.Signed {
			return true
		}
	}
	return false
}

// keptEarlier checks that the signed result after leaves every signature
// before held as it was: none newly disallowed or newly invalid.
func (s *Service) keptEarlier(ctx context.Context, before map[string]sigField, after []byte) error {
	if !signedAlready(before) {
		return nil
	}
	now, err := s.signatureFields(ctx, after)
	if err != nil {
		return err
	}
	return brokenEarlier(before, now)
}

// brokenEarlier compares the signatures before and after: an earlier
// signature that is gone, or whose changes became disallowed, or which
// became invalid, was broken.
func brokenEarlier(before, after map[string]sigField) error {
	for name, was := range before {
		if !was.Signed {
			continue
		}
		is, ok := after[name]
		switch {
		case !ok || !is.Signed:
			return ErrFieldLocked
		case is.Modification == "disallowed" && was.Modification != "disallowed":
			return ErrFieldLocked
		case is.Status == "invalid" && was.Status != "invalid":
			return ErrFieldLocked
		}
	}
	return nil
}

// pictureInField draws a signature's picture in the document's own
// signature field (the engine's form_set_image, as the workspace's
// sign_field): filling the field, appended as an update, with no
// digital signature; the engine makes the field read-only, taken.
func (s *Service) pictureInField(ctx context.Context, doc, png []byte, field string) ([]byte, error) {
	var out []byte
	err := s.run(ctx, map[string][]byte{"in.pdf": doc, "mark.png": png}, []pdfengine.Step{
		{Tool: "doc_open", Args: map[string]any{"path": "in.pdf"}},
		{Tool: "form_set_image", Args: map[string]any{"doc": 1, "field": field, "path": "mark.png"}},
		{Tool: "doc_save", Args: map[string]any{"doc": 1, "path": "out.pdf", "full": false}},
	}, func(j *pdfengine.Job, _ *pdfengine.Report) error {
		var err error
		out, err = j.ReadFile("out.pdf")
		return err
	})
	return out, err
}
