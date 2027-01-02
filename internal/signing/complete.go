package signing

// Completing a request once its last signer has signed: the validation
// data every signature needs to be checked for years (PAdES B-LT), an
// archive timestamp over it all when the instance archives (B-LTA), the
// sealed signing record, and a copy of both for every party: saved in the
// sender's folder and in signers' Hearth files, mailed to every signer
// and the sender (notify.go), each copy recorded in the trail.

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"golang.org/x/text/unicode/norm"

	"hearth/internal/db/store"
	"hearth/internal/files"
)

// complete finishes request id. It resumes: run again after a failure
// (finish.go), it skips what is done (the completion, the record, the
// copies) and does the rest.
func (s *Service) complete(ctx context.Context, id int64) error {
	r, err := s.q.GetSignRequest(ctx, id)
	if err != nil {
		return err
	}
	if r.Status == "completed" && r.RecordSha256 != "" && r.CertificatePath != "" {
		return nil
	}
	d, err := s.q.SignRequestDoc(ctx, id)
	if err != nil {
		return err
	}
	archive := s.archiving(ctx)
	final := d.Doc
	if r.Status != "completed" {
		if final, err = s.markCompleted(ctx, id, d, archive); err != nil || final == nil {
			return err
		}
	}
	var record []byte
	if r.RecordSha256 != "" {
		rec, err := s.q.SignRequestRecord(ctx, id)
		if err != nil {
			return err
		}
		record = rec.Record
	} else if record, err = s.sealRecord(ctx, id); err != nil {
		return err
	}
	// When to renew the archive timestamps; none on a document completed
	// before the instance archived.
	if _, unstamped := lastTimestamp(final); archive && r.ArchiveDue == nil && unstamped == nil {
		due, err := s.nextRenewal(final, record)
		if err != nil {
			return err
		}
		if err := s.q.SetSignRequestArchive(ctx, store.SetSignRequestArchiveParams{ID: id, Archive: true, ArchiveDue: &due}); err != nil {
			return err
		}
	}
	if r.CertificatePath != "" {
		// Everyone told and the sender's copies saved on an earlier run.
		return nil
	}
	return s.deliver(ctx, r, final, record)
}

// markCompleted adds the validation data (and an archive timestamp when
// archiving) and marks the request completed, in one transaction with
// its trail event; it returns the completed document, or none when the
// request changed meanwhile (cancelled, or a signer added): what changed
// it finishes it in its turn.
func (s *Service) markCompleted(ctx context.Context, id int64, d store.SignRequestDocRow, archive bool) ([]byte, error) {
	certs, err := s.q.SignRequestEvidence(ctx, id)
	if err != nil {
		return nil, err
	}
	final, detail := d.Doc, "No timestamp authority is set up: no validation data added"
	if s.d.Engine.TSA() != "" {
		if final, err = s.addLTV(ctx, d.Doc, certs, archive); err != nil {
			return nil, err
		}
		detail = "Validation data added (PAdES B-LT)"
		if archive {
			detail = "Validation data and an archive timestamp added (PAdES B-LTA)"
		}
	}
	finalSum := sha256Hex(final)
	tx, err := s.d.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)
	now, err := q.GetSignRequestForUpdate(ctx, id)
	if err != nil {
		return nil, err
	}
	signers, err := q.ListSigners(ctx, id)
	if err != nil {
		return nil, err
	}
	if now.Status != "active" || now.DocSha256 != d.DocSha256 || !everyoneSigned(signers) {
		return nil, nil
	}
	if err := q.SetSignRequestDoc(ctx, store.SetSignRequestDocParams{ID: id, Doc: final, DocSha256: finalSum, Certs: [][]byte{}}); err != nil {
		return nil, err
	}
	if err := q.SetSignRequestStatus(ctx, store.SetSignRequestStatusParams{ID: id, Status: "completed"}); err != nil {
		return nil, err
	}
	if err := s.appendEvent(ctx, q, id, entry{kind: evCompleted, actor: "Hearth", before: d.DocSha256, after: finalSum, detail: detail}); err != nil {
		return nil, err
	}
	return final, tx.Commit(ctx)
}

// deliver tells the signers and the sender (notify.go) and saves their
// copies in their Hearth files. The signers come first: theirs do not wait
// for room in the sender's files. Run again, it goes on with whoever the
// trail names no copy for, and with the sender's copy still missing.
func (s *Service) deliver(ctx context.Context, r store.GetSignRequestRow, final, record []byte) error {
	id := r.ID
	signers, err := s.q.ListSigners(ctx, id)
	if err != nil {
		return err
	}
	events, err := s.q.ListSignEvents(ctx, id)
	if err != nil {
		return err
	}
	// partly: a signer's files took the document and not the certificate.
	const partly = "; the signing certificate is not saved yet"
	has, half := map[int64]bool{}, map[int64]bool{}
	for _, e := range events {
		if e.SignerID != nil && (e.Kind == evCopySaved || e.Kind == evCopySent) {
			if strings.HasSuffix(e.Detail, partly) {
				half[*e.SignerID] = true
			} else {
				has[*e.SignerID] = true
			}
		}
	}
	signed, certificate := copyName(r.Name, " (signed).pdf"), copyName(r.Name, " (signing certificate).pdf")
	for _, sg := range signers {
		if has[sg.ID] {
			continue
		}
		s.tellSigner(ctx, id, sg, "completed")
		if sg.UserID == nil || *sg.UserID == r.OwnerID {
			continue
		}
		u, err := s.userByID(ctx, *sg.UserID)
		if err != nil {
			continue
		}
		var saved []string
		if !half[sg.ID] {
			p, err := s.writeNew(ctx, u.files(), "/", signed, final)
			if err != nil {
				s.d.Log.WarnContext(ctx, "signing: copy for a signer not saved", "request", id, "err", err)
				continue
			}
			saved = append(saved, p)
		}
		more := ""
		if p, err := s.writeNew(ctx, u.files(), "/", certificate, record); err == nil {
			saved = append(saved, p)
		} else {
			s.d.Log.WarnContext(ctx, "signing: certificate for a signer not saved", "request", id, "err", err)
			more = partly
		}
		if len(saved) > 0 {
			sid := sg.ID
			_ = s.recordEvent(ctx, id, entry{signer: &sid, kind: evCopySaved, actor: "Hearth", detail: "Saved in " + u.Username + "'s files: " + strings.Join(saved, ", ") + more})
		}
	}
	// The sender's copies, beside the document they sent (or at the top of
	// their files when that folder is gone or read-only), each kept as
	// saved at once: run again, only the other is made.
	owner, err := s.userByID(ctx, r.OwnerID)
	if err != nil {
		return err
	}
	fu := owner.files()
	folder := r.Folder
	if n, err := s.d.Files.Stat(ctx, fu, folder); err != nil || !n.Perm.Has(files.PermCreate) {
		folder = "/"
	}
	at := store.SetSignRequestResultParams{ID: id, ResultPath: r.ResultPath}
	if at.ResultPath == "" {
		if at.ResultPath, err = s.writeNew(ctx, fu, folder, signed, final); err != nil {
			return err
		}
		if err := s.q.SetSignRequestResult(ctx, at); err != nil {
			return err
		}
	}
	if at.CertificatePath, err = s.writeNew(ctx, fu, folder, certificate, record); err != nil {
		return err
	}
	if err := s.q.SetSignRequestResult(ctx, at); err != nil {
		return err
	}
	if err := s.recordEvent(ctx, id, entry{kind: evCopySaved, actor: "Hearth", detail: "Saved for " + owner.name() + ": " + at.ResultPath + ", " + at.CertificatePath}); err != nil {
		return err
	}
	s.mailOwner(ctx, id, "completed", 0)
	s.tellOwner(ctx, id, "completed", "")
	return nil
}

// copyName is the file name of a request's copy: the request's name, what
// no file name may have replaced, and cut so that the whole, with a number
// writeNew may add, is a name Files takes (250 bytes).
func copyName(request, suffix string) string {
	request = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return '-'
		}
		return r
	}, norm.NFC.String(request))
	return truncate(request, 250-len(" 999")-len(suffix)) + suffix
}

// writeNew saves data as a new file named name in folder (a free name;
// the next one when another request took it meanwhile).
func (s *Service) writeNew(ctx context.Context, u files.User, folder, name string, data []byte) (string, error) {
	for try := 1; ; try++ {
		p, err := s.freeName(ctx, u, folder, name)
		if err != nil {
			return "", err
		}
		n, _, err := s.d.Files.Write(ctx, u, p, bytes.NewReader(data), int64(len(data)), files.WriteOptions{IfNoneMatch: "*"})
		if !errors.Is(err, files.ErrPrecondition) || try == 50 {
			return n.Path, err
		}
	}
}
