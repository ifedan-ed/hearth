package signing

// Archive timestamps (PAdES B-LTA) and their renewal.
//
// A signature checked years later stands on its timestamp and on the
// validation data inside the file; an archive timestamp (a document
// timestamp over everything) proves those existed at its time, before any
// certificate expired or any algorithm weakened. It lasts as long as its
// own authority's certificate and algorithms do, so before then a new one
// goes over it, with the validation data for the old one: a chain of
// timestamps that can be renewed for as long as the document is kept.
//
// When: a fixed rule, written here and in docs/features.md ("Signing"), not a setting. The
// newest archive timestamp is renewed a year before the earlier of its
// authority's certificate ending and the end of its key size or hash
// algorithm's sound life (ETSI TS 119 312's horizons, below). A daily job
// renews what is due, the request's document and its record together,
// and updates the sender's copies in Files when they are still the files
// Hearth wrote.

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"

	"github.com/digitorus/timestamp"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

const (
	jobArchive  = "signing.archive_renew"
	renewMargin = 365 * 24 * time.Hour
	// weakRetry is when to look again at a timestamp that was already
	// weak when it was made (renewing with the same authority would not
	// help: the admin must choose a stronger one).
	weakRetry = 30 * 24 * time.Hour
)

// algorithmEnd is the last day an archive timestamp's key and hash are
// counted on, after ETSI TS 119 312 V2.1.1 (2026-06), table 6 and clause
// 9.2: SHA-1 and MD5 are out, and RSA under 1900 bits; RSA of 1900 to
// 2999 bits is legacy to 2028-12-31 (no certificate on such a key may run
// past it); RSA of 3000 bits or more is not to be relied on alone beyond
// 2030; everything else recommended (SHA-256 and longer, ECDSA on 256-bit
// or larger curves) is counted on to 2034-12-31, the standard's end date
// for legacy algorithms ahead of the move to post-quantum ones. A newer
// Hearth may carry a newer table; every renewal reads the one it has.
func algorithmEnd(cert *x509.Certificate, h crypto.Hash) time.Time {
	day := func(y int) time.Time { return time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC) }
	if h == crypto.SHA1 || h == crypto.MD5 || cert.SignatureAlgorithm == x509.SHA1WithRSA || cert.SignatureAlgorithm == x509.ECDSAWithSHA1 {
		return time.Time{}
	}
	switch k := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		switch n := k.N.BitLen(); {
		case n < 1900:
			return time.Time{}
		case n < 3000:
			return day(2028)
		default:
			return day(2030)
		}
	case *ecdsa.PublicKey:
		if k.Curve.Params().BitSize < 256 {
			return time.Time{}
		}
	}
	return day(2034)
}

// byteRange finds a signature's signed ranges; PdfCraft pads the numbers
// with spaces to the placeholder's width.
var byteRange = regexp.MustCompile(`/ByteRange\s*\[\s*(\d+)\s+(\d+)\s+(\d+)\s+(\d+)\s*\]`)

// lastTimestamp reads the newest signature in a PDF (the one whose signed
// byte range reaches furthest) as an RFC 3161 timestamp token: a document
// timestamp if it is one, an error otherwise.
func lastTimestamp(pdf []byte) (*timestamp.Timestamp, error) {
	var best [4]int
	for _, m := range byteRange.FindAllSubmatch(pdf, -1) {
		var r [4]int
		for i := range r {
			r[i], _ = strconv.Atoi(string(m[i+1]))
		}
		if r[2] > best[2] {
			best = r
		}
	}
	start, end := best[0]+best[1], best[2]
	// (Written so that numbers past an int's, added up, are refused too.)
	if start < 0 || start >= end-2 || end > len(pdf) || pdf[start] != '<' || pdf[end-1] != '>' {
		return nil, errors.New("the document has no signature")
	}
	raw, err := hex.DecodeString(string(pdf[start+1 : end-1]))
	if err != nil {
		return nil, err
	}
	// The space reserved for the signature is padded with zeros after the
	// token.
	ts, err := timestamp.Parse(trimDER(raw))
	if err != nil {
		return nil, errors.New("the document's last signature is not an archive timestamp")
	}
	return ts, nil
}

// trimDER cuts a DER value from the padding after it.
func trimDER(b []byte) []byte {
	if len(b) < 2 || b[1] < 0x80 {
		if len(b) >= 2 && int(b[1])+2 <= len(b) {
			return b[:int(b[1])+2]
		}
		return b
	}
	n := int(b[1] & 0x7f)
	if n == 0 || n > 4 || len(b) < 2+n {
		return b
	}
	l := 0
	for _, c := range b[2 : 2+n] {
		l = l<<8 | int(c)
	}
	if 2+n+l > len(b) {
		return b
	}
	return b[:2+n+l]
}

// renewalOf is when the newest archive timestamp in pdf must be renewed.
func (s *Service) renewalOf(pdf []byte) (time.Time, error) {
	ts, err := lastTimestamp(pdf)
	if err != nil {
		return time.Time{}, err
	}
	var cert *x509.Certificate
	for _, c := range ts.Certificates {
		for _, u := range c.ExtKeyUsage {
			if u == x509.ExtKeyUsageTimeStamping {
				cert = c
			}
		}
	}
	if cert == nil {
		return time.Time{}, errors.New("the archive timestamp does not carry its authority's certificate")
	}
	end := cert.NotAfter
	if a := algorithmEnd(cert, ts.HashAlgorithm); a.Before(end) {
		end = a
	}
	due := end.Add(-renewMargin)
	if now := s.now(); !due.After(now) {
		s.d.Log.Warn("signing: the timestamp authority's certificate or algorithms are too weak or too near their end to archive with; choose another timestamp authority",
			"authority", cert.Subject.String(), "ends", end)
		due = now.Add(weakRetry)
	}
	return due, nil
}

// nextRenewal is the earlier renewal of a request's document and record.
func (s *Service) nextRenewal(doc, record []byte) (time.Time, error) {
	a, err := s.renewalOf(doc)
	if err != nil {
		return time.Time{}, fmt.Errorf("document: %w", err)
	}
	b, err := s.renewalOf(record)
	if err != nil {
		return time.Time{}, fmt.Errorf("record: %w", err)
	}
	if b.Before(a) {
		return b, nil
	}
	return a, nil
}

// RenewArchives renews every archive timestamp that is due (the daily
// job). One request failing does not stop the others; the first error is
// returned so the job is marked failed and admins see it.
func (s *Service) RenewArchives(ctx context.Context) error {
	ids, err := s.q.DueArchives(ctx, ptr(s.now()))
	if err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		if err := s.renewArchive(ctx, id); err != nil {
			s.d.Log.ErrorContext(ctx, "signing: an archive timestamp was not renewed", "request", id, "err", err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// renewArchive puts a new archive timestamp over request id's document
// and record.
func (s *Service) renewArchive(ctx context.Context, id int64) error {
	if s.d.Engine.TSA() == "" {
		return errors.New("no timestamp authority is set up")
	}
	r, err := s.q.GetSignRequest(ctx, id)
	if err != nil {
		return err
	}
	d, err := s.q.SignRequestDoc(ctx, id)
	if err != nil {
		return err
	}
	rec, err := s.q.SignRequestRecord(ctx, id)
	if err != nil {
		return err
	}
	doc, err := s.addLTV(ctx, d.Doc, nil, true)
	if err != nil {
		return err
	}
	record, err := s.addLTV(ctx, rec.Record, nil, true)
	if err != nil {
		return err
	}
	due, err := s.nextRenewal(doc, record)
	if err != nil {
		return err
	}
	docSum, recSum := sha256Hex(doc), sha256Hex(record)
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	if err := q.SetSignRequestDoc(ctx, store.SetSignRequestDocParams{ID: id, Doc: doc, DocSha256: docSum, Certs: [][]byte{}}); err != nil {
		return err
	}
	if err := q.SetSignRequestRecord(ctx, store.SetSignRequestRecordParams{ID: id, Record: record, RecordSha256: recSum, TrailHead: r.TrailHead}); err != nil {
		return err
	}
	if err := q.SetSignRequestArchive(ctx, store.SetSignRequestArchiveParams{ID: id, Archive: true, ArchiveDue: &due}); err != nil {
		return err
	}
	if err := s.appendEvent(ctx, q, id, entry{kind: evArchiveRenewed, actor: "Hearth", before: d.DocSha256, after: docSum,
		detail: "Archive timestamp renewed on the document and the record (record SHA-256 " + recSum + "); next by " + due.UTC().Format("2006-01-02")}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// The sender's copies, where they are still exactly what Hearth wrote.
	owner, err := s.userByID(ctx, r.OwnerID)
	if err != nil {
		return nil
	}
	s.refreshCopy(ctx, owner.files(), r.ResultPath, d.DocSha256, doc)
	s.refreshCopy(ctx, owner.files(), r.CertificatePath, rec.RecordSha256, record)
	return nil
}

// refreshCopy replaces the file at p with data when it still holds the
// content whose hash is was (the person has not changed or replaced it);
// the old content stays as a version.
func (s *Service) refreshCopy(ctx context.Context, u files.User, p, was string, data []byte) {
	if p == "" {
		return
	}
	rd, n, err := s.d.Files.Read(ctx, u, p, 0, -1)
	if err != nil {
		return
	}
	cur, err := io.ReadAll(io.LimitReader(rd, MaxPDF+1))
	rd.Close()
	if err != nil || sha256Hex(cur) != was {
		return
	}
	if _, _, err := s.d.Files.Write(ctx, u, p, bytes.NewReader(data), int64(len(data)), files.WriteOptions{IfMatch: n.ETag}); err != nil {
		s.d.Log.WarnContext(ctx, "signing: a renewed copy was not saved", "path", p, "err", err)
	}
}

func ptr[T any](v T) *T { return &v }
