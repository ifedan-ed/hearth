package signing

// Signing a PDF yourself: your signature placed on a page, either as a
// picture only (Fill & Sign: no certificate) or as a certificate
// signature with that picture (PAdES, timestamped, with long-term
// validation data when a timestamp authority is set up). The result
// replaces the file (the old one kept as a version) or is saved beside it.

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
	FileID int64   `json:"fileId"`
	Box    PageBox `json:"box"`
	// MarkID is the signature picture (0: the default one).
	MarkID int64 `json:"markId,omitempty"`
	// Certificate: none (a picture only), hearth (the certificate Hearth
	// issued you) or own (your own, kept with your Office settings).
	Certificate string `json:"certificate" enum:"none,hearth,own"`
	Reason      string `json:"reason,omitempty" maxLength:"200"`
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
	var out []byte
	level := "picture"
	switch in.Certificate {
	case "none":
		if out, err = s.stamp(ctx, doc, mark, in.Box); err != nil {
			return SignedFile{}, err
		}
	case "hearth", "own":
		id, err := s.identityOf(ctx, u, in.Certificate)
		if err != nil {
			return SignedFile{}, err
		}
		box := in.Box
		reason := strings.TrimSpace(in.Reason)
		if out, _, err = s.certSign(ctx, doc, id, nil, []signature{{box: &box, reason: reason, mark: mark}}, true); err != nil {
			return SignedFile{}, err
		}
		level = "B-B"
		if s.d.Engine.TSA() != "" {
			level = "B-LT"
		}
	default:
		return SignedFile{}, fault.Invalid("bad_certificate", "Choose none, hearth or own")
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
}

// File finds a PDF of u's by id (the workspace and Files link by id).
func (s *Service) File(ctx context.Context, u User, id int64) (FileRef, error) {
	n, err := s.fileByID(ctx, u.files(), id)
	if err != nil {
		return FileRef{}, err
	}
	if n.IsDir || !strings.HasSuffix(strings.ToLower(n.Name), ".pdf") {
		return FileRef{}, ErrNotPDF
	}
	return FileRef{ID: n.ID, Path: n.Path, Name: n.Name, CanUpdate: n.Perm.Has(files.PermUpdate)}, nil
}
