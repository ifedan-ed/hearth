package signing

// Completing a request once its last signer has signed: the validation
// data every signature needs to be checked for years (PAdES B-LT), an
// archive timestamp over it all when the instance archives (B-LTA), the
// sealed signing record, and a copy of both for every party: saved in the
// sender's folder and in signers' Hearth files, mailed to every signer
// and the sender (notify.go), each copy recorded in the trail.

import (
	"context"
	"strings"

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
	if r.Status == "completed" && r.RecordSha256 != "" && r.ResultPath != "" {
		return nil
	}
	d, err := s.q.SignRequestDoc(ctx, id)
	if err != nil {
		return err
	}
	archive := s.archiving(ctx)
	final := d.Doc
	if r.Status != "completed" {
		if final, err = s.markCompleted(ctx, id, d, archive); err != nil {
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
	} else {
		if record, err = s.sealRecord(ctx, id); err != nil {
			return err
		}
		if archive {
			due, err := s.nextRenewal(final, record)
			if err != nil {
				return err
			}
			if err := s.q.SetSignRequestArchive(ctx, store.SetSignRequestArchiveParams{ID: id, Archive: true, ArchiveDue: &due}); err != nil {
				return err
			}
		}
	}
	if r.ResultPath != "" {
		// Copies saved and everyone told on an earlier run.
		return nil
	}
	return s.deliver(ctx, r, final, record)
}

// markCompleted adds the validation data (and an archive timestamp when
// archiving) and marks the request completed, in one transaction with
// its trail event; it returns the completed document.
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

// deliver saves the copies for the sender and the signers with Hearth
// accounts and tells everyone (notify.go).
func (s *Service) deliver(ctx context.Context, r store.GetSignRequestRow, final, record []byte) error {
	id := r.ID
	// The sender's copies, beside the document they sent (or at the top of
	// their files when that folder is gone or read-only).
	owner, err := s.userByID(ctx, r.OwnerID)
	if err != nil {
		return err
	}
	fu := owner.files()
	folder := r.Folder
	if n, err := s.d.Files.Stat(ctx, fu, folder); err != nil || !n.Perm.Has(files.PermCreate) {
		folder = "/"
	}
	resultPath, err := s.writeNew(ctx, fu, folder, r.Name+" (signed).pdf", final)
	if err != nil {
		return err
	}
	certPath, err := s.writeNew(ctx, fu, folder, r.Name+" (signing certificate).pdf", record)
	if err != nil {
		return err
	}
	if err := s.q.SetSignRequestResult(ctx, store.SetSignRequestResultParams{ID: id, ResultPath: resultPath, CertificatePath: certPath}); err != nil {
		return err
	}
	if err := s.recordEvent(ctx, id, entry{kind: evCopySaved, actor: "Hearth", detail: "Saved for " + owner.name() + ": " + resultPath + ", " + certPath}); err != nil {
		return err
	}
	signers, err := s.q.ListSigners(ctx, id)
	if err != nil {
		return err
	}
	for _, sg := range signers {
		if sg.UserID != nil && *sg.UserID != r.OwnerID {
			if u, err := s.userByID(ctx, *sg.UserID); err == nil {
				p1, err1 := s.writeNew(ctx, u.files(), "/", r.Name+" (signed).pdf", final)
				p2, err2 := s.writeNew(ctx, u.files(), "/", r.Name+" (signing certificate).pdf", record)
				if err1 != nil || err2 != nil {
					s.d.Log.WarnContext(ctx, "signing: copy for a signer not saved", "request", id, "err", err1, "err2", err2)
				} else {
					sid := sg.ID
					_ = s.recordEvent(ctx, id, entry{signer: &sid, kind: evCopySaved, actor: "Hearth", detail: "Saved in " + u.Username + "'s files: " + p1 + ", " + p2})
				}
			}
		}
		s.tellSigner(ctx, id, sg, "completed")
	}
	s.mailOwner(ctx, id, "completed", 0)
	s.tellOwner(ctx, id, "completed", "")
	return nil
}

// writeNew saves data as a new file named name in folder (a free name).
func (s *Service) writeNew(ctx context.Context, u files.User, folder, name string, data []byte) (string, error) {
	p, err := s.freeName(ctx, u, folder, name)
	if err != nil {
		return "", err
	}
	n, _, err := s.d.Files.Write(ctx, u, p, strings.NewReader(string(data)), int64(len(data)), files.WriteOptions{IfNoneMatch: "*"})
	return n.Path, err
}
