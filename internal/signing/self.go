package signing

// Signing a PDF yourself: your signature placed on a page, either as a
// picture only (Fill & Sign: no certificate) or as a certificate
// signature with that picture (PAdES, timestamped, with long-term
// validation data when a timestamp authority is set up), either in a box
// of the person's choosing or in one of the document's own signature
// fields (signfield.go). The result replaces the file (the old one kept
// as a version) or is saved beside it.

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"
	pkcs12 "software.sslmate.com/src/go-pkcs12"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// SelfSign is a request to sign a file yourself.
type SelfSign struct {
	FileID int64 `json:"fileId"`
	// Box is where the signature goes when Field is empty.
	Box PageBox `json:"box"`
	// Field, when set, is the fully qualified name of one of the
	// document's own unsigned signature fields: the signature goes into
	// it (its value and its widget's look, appended as an update), and
	// Box is not used. This is filling the field, which a form that
	// refuses changes to its content still allows; a picture only is
	// drawn in the field without a digital signature. Refused with
	// no_signature_field, field_signed (409) or field_locked (409: an
	// earlier signature locks it).
	Field string `json:"field,omitempty" maxLength:"1000"`
	// MarkID is the signature picture (0: the default one).
	MarkID int64 `json:"markId,omitempty"`
	// Certificate: none (a picture only), hearth (the certificate Hearth
	// issued you) or own (your own, kept with your Office settings).
	Certificate string `json:"certificate" enum:"none,hearth,own"`
	Reason      string `json:"reason,omitempty" maxLength:"200"`
	// HideDetails leaves the name and date ("Digitally signed by …,
	// Date: …") off a certificate signature's box, so only the picture
	// shows; the certificate and signing time stay in the signature.
	// Off (the default): they are shown, as before.
	HideDetails bool `json:"hideDetails,omitempty"`
	// Copy saves "<name> (signed).pdf" beside the file instead of
	// replacing it.
	Copy bool `json:"copy,omitempty"`
}

// SignedFile is a signed file.
type SignedFile struct {
	FileID int64  `json:"fileId"`
	Path   string `json:"path"`
	// Level is the PAdES level reached (B-B, B-T, B-LT), or "picture".
	Level string `json:"level"`
}

// Sign signs a file as u.
func (s *Service) Sign(ctx context.Context, u User, in SelfSign) (SignedFile, error) {
	fu := u.files()
	node, err := s.fileByID(ctx, fu, in.FileID)
	if err != nil {
		return SignedFile{}, err
	}
	if !node.Perm.Has(files.PermRead) || (!in.Copy && !node.Perm.Has(files.PermUpdate)) {
		return SignedFile{}, files.ErrForbidden
	}
	doc, node, err := s.readPDF(ctx, fu, node.Path)
	if err != nil {
		return SignedFile{}, err
	}
	if _, err := s.pageCount(ctx, doc); err != nil {
		return SignedFile{}, err // a dynamic XFA form is refused
	}
	mark, err := s.markFor(ctx, u.ID, in.MarkID, "signature")
	if err != nil {
		return SignedFile{}, err
	}
	// The signatures the document has already, which this one must leave
	// whole; and the field, checked before any work: one of the
	// document's signature fields, not signed yet.
	before, err := s.signatureFields(ctx, doc)
	if err != nil {
		return SignedFile{}, err
	}
	if in.Field != "" {
		if err := unsignedField(before, in.Field); err != nil {
			return SignedFile{}, err
		}
	}
	var out []byte
	level := "picture"
	switch in.Certificate {
	case "none":
		if signedAlready(before) {
			return SignedFile{}, ErrPictureBreaks
		}
		if in.Field != "" {
			out, err = s.pictureInField(ctx, doc, mark, in.Field)
		} else {
			out, err = s.stamp(ctx, doc, mark, in.Box)
		}
		if err != nil {
			return SignedFile{}, err
		}
	case "hearth", "own":
		id, err := s.identityOf(ctx, u, in.Certificate)
		if err != nil {
			return SignedFile{}, err
		}
		sig := signature{field: in.Field, reason: strings.TrimSpace(in.Reason), mark: mark, hideDetails: in.HideDetails}
		if in.Field == "" {
			box := in.Box
			sig.box, sig.field = &box, newFieldName(before)
		}
		if out, _, err = s.certSign(ctx, doc, id, nil, []signature{sig}, true); err != nil {
			return SignedFile{}, err
		}
		level = "B-B"
		if s.d.Engine.TSA() != "" {
			level = "B-LT"
		}
	default:
		return SignedFile{}, fault.Invalid("bad_certificate", "Choose none, hearth or own")
	}
	// Nothing is written that breaks an earlier signature: a document
	// certified against changes takes no signature in a box either.
	if err := s.keptEarlier(ctx, before, out); err != nil {
		return SignedFile{}, err
	}
	target := node.Path
	opt := files.WriteOptions{IfMatch: node.ETag}
	if in.Copy {
		if target, err = s.freeName(ctx, fu, path.Dir(node.Path), strings.TrimSuffix(node.Name, path.Ext(node.Name))+" (signed).pdf"); err != nil {
			return SignedFile{}, err
		}
		opt = files.WriteOptions{IfNoneMatch: "*"}
	}
	n, _, err := s.d.Files.Write(ctx, fu, target, bytes.NewReader(out), int64(len(out)), opt)
	if err != nil {
		return SignedFile{}, err
	}
	return SignedFile{FileID: n.ID, Path: n.Path, Level: level}, nil
}

// freeName is name in folder, or "name 2.pdf", "name 3.pdf"... when taken.
func (s *Service) freeName(ctx context.Context, u files.User, folder, name string) (string, error) {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		cand := name
		if i > 1 {
			cand = fmt.Sprintf("%s %d%s", base, i, ext)
		}
		p := path.Join(folder, cand)
		if _, err := s.d.Files.Stat(ctx, u, p); errors.Is(err, files.ErrNotFound) {
			return p, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fault.Conflict("exists", "Too many files with this name")
}

// identityOf is the certificate u signs with: their own (Office's store)
// or the one Hearth issued them.
func (s *Service) identityOf(ctx context.Context, u User, which string) (identity, error) {
	switch which {
	case "own":
		certPEM, keyPEM, chainPEM, err := s.d.Office.SigningMaterial(ctx, u.ID)
		if err != nil {
			return identity{}, err
		}
		if certPEM == "" {
			return identity{}, ErrNoCert
		}
		return pemIdentity(certPEM, keyPEM, chainPEM)
	case "hearth":
		row, err := s.q.PersonalSigningCert(ctx, &u.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return identity{}, ErrNoCert
		}
		if err != nil {
			return identity{}, err
		}
		is, err := s.open(row)
		if err != nil {
			return identity{}, err
		}
		p12, pw, err := s.p12(ctx, is)
		return identity{p12: p12, password: pw, hearth: true}, err
	}
	return identity{}, ErrNoCert
}

// pemIdentity packs PEM material into PKCS#12 for the engine.
func pemIdentity(certPEM, keyPEM, chainPEM string) (identity, error) {
	bad := fault.Invalid("bad_certificate", "Your stored certificate cannot be read; add it again")
	b, _ := pem.Decode([]byte(certPEM))
	if b == nil {
		return identity{}, bad
	}
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return identity{}, bad
	}
	kb, _ := pem.Decode([]byte(keyPEM))
	if kb == nil {
		return identity{}, bad
	}
	var key any
	if key, err = x509.ParsePKCS8PrivateKey(kb.Bytes); err != nil {
		if key, err = x509.ParsePKCS1PrivateKey(kb.Bytes); err != nil {
			if key, err = x509.ParseECPrivateKey(kb.Bytes); err != nil {
				return identity{}, bad
			}
		}
	}
	var chain []*x509.Certificate
	rest := []byte(chainPEM)
	for {
		var cb *pem.Block
		cb, rest = pem.Decode(rest)
		if cb == nil {
			break
		}
		if c, err := x509.ParseCertificate(cb.Bytes); err == nil {
			chain = append(chain, c)
		}
	}
	pw := hex.EncodeToString(randomSerial().Bytes())
	data, err := pkcs12.Modern.Encode(key, cert, chain, pw)
	if err != nil {
		return identity{}, bad
	}
	return identity{p12: data, password: pw}, nil
}

// FileRef is a PDF as the signing screens open it by id.
type FileRef struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
	Name string `json:"name"`
	// CanUpdate: signing may replace the file (otherwise only a copy).
	CanUpdate bool `json:"canUpdate"`
	// CanCreate: a signed copy may be made next to it.
	CanCreate bool `json:"canCreate"`
	// CanShare: others may be asked to sign it.
	CanShare bool `json:"canShare"`
}

// File finds a PDF of u's by id (the workspace and Files link by id).
func (s *Service) File(ctx context.Context, u User, id int64) (FileRef, error) {
	fu := u.files()
	n, err := s.fileByID(ctx, fu, id)
	if err != nil {
		return FileRef{}, err
	}
	if n.IsDir || !strings.HasSuffix(strings.ToLower(n.Name), ".pdf") {
		return FileRef{}, ErrNotPDF
	}
	return FileRef{ID: n.ID, Path: n.Path, Name: n.Name, CanUpdate: s.d.Files.Changeable(ctx, fu, n) == nil,
		CanCreate: s.d.Files.CanAddBeside(ctx, fu, n), CanShare: !u.Guest && n.Perm.Has(files.PermShare)}, nil
}
