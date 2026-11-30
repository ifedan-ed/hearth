package files

// Findings: the virus scan warns, it does not hold, hide or move a file
// (Maintainer, 2026-11-24: "Just background. If virus detected then warn.
// That's all."; docs/decisions.md, "The virus scan warns"). A finding is a
// row (scan_findings); the file stays where it is and readable by everyone
// who could read it. The owner and the admins are told, the file carries a
// mark ("Virus found") in Files for everyone who sees it, and the finding
// is listed in Administration, Virus scan with two actions:
//
//   - Delete: the file goes to the trash, as any delete (Maintainer,
//     2026-11-24): restorable under the trash's rules, gone for good when
//     the trash is emptied or expires. Its finding leaves the admins' list
//     while it is there and comes back with it if it is restored (still
//     the same bytes, still marked). Where a storage has no trash (an
//     external storage), Delete removes the file there, as any delete
//     there does. The admins may; so may whoever may delete the file where
//     it is, from its details.
//   - Ignore (admins only: whether a finding is a false alarm is theirs to
//     judge): the mark goes, and the content's verdict remembers the
//     signature dismissed, so a rescan that finds the same signature in the
//     same bytes does not warn again; a different signature does.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
)

// VirusMark is a file's open finding, on its Node.
type VirusMark struct {
	// FindingID names the finding (Delete, Ignore).
	FindingID int64 `json:"findingId"`
	// Signature is what the scan found.
	Signature string `json:"signature"`
}

// Detection is a new finding, for the owner's and admins' notifications
// (internal/app).
type Detection struct {
	FindingID int64
	Name      string
	// OwnerID is whose home the file is in, else nil (a team folder, a
	// library): then the admins alone are told.
	OwnerID   *int64
	Signature string
	// FoundBy: "upload" (the check after a write) or "rescan".
	FoundBy string
}

// Finding is an open finding as admins see it.
type Finding struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Storage   string    `json:"storage"`
	Owner     string    `json:"owner,omitempty"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	Signature string    `json:"signature"`
	FoundBy   string    `json:"foundBy" enum:"upload,rescan"`
	FoundAt   time.Time `json:"foundAt"`
	// Version: an old version of the file, not its current content.
	Version bool `json:"version,omitempty"`
}

// ErrFinding refuses an action on a finding that is gone or not one's own.
var ErrFinding = ErrNotFound

// recordFinding records what the scan found in a content and tells the
// owner and the admins, once per content and signature. A signature an
// admin dismissed for these bytes is not warned of again.
func (s *Service) recordFinding(ctx context.Context, e store.FsEntry, versionID int64, sum []byte, sig, foundBy string) {
	ctx = context.WithoutCancel(ctx)
	q := store.New(s.pool)
	if v, err := q.Verdict(ctx, sum); err == nil && v.DismissedSignature == sig {
		return
	}
	dbv, _ := s.scanner.DBVersion(ctx)
	f, err := q.AddFinding(ctx, store.AddFindingParams{FileID: e.ID, VersionID: versionID, Sha256: sum, Signature: sig,
		DbVersion: int32(dbv), FoundBy: foundBy})
	if db.NotFound(err) {
		return // already warned of
	}
	if err != nil {
		s.log.ErrorContext(ctx, "virus found but not recorded", "file", e.ID, "err", err)
		return
	}
	s.log.WarnContext(ctx, "virus found; owner and admins told", "finding", f.ID, "storage", e.StorageKey, "path", e.Path,
		"sha256", shaText(sum), "virus", sig, "found_by", foundBy)
	if err := audit.Record(ctx, q, audit.Actor{Name: "virus scan"}, audit.VirusFound, audit.Target{Type: "file", Name: "/" + e.Path},
		map[string]any{"virus": sig, "found_by": foundBy}); err != nil {
		s.log.ErrorContext(ctx, "virus finding not audited", "err", err)
	}
	if versionID == 0 && !strings.HasPrefix(e.StorageKey, "trash:") {
		// Open lists show the mark.
		s.announce(ctx, e, "virus_found")
	}
	if s.detected != nil {
		var owner *int64
		if id, ok := homeOwner(e.StorageKey); ok {
			owner = &id
		}
		s.detected(ctx, Detection{FindingID: f.ID, Name: e.Name, OwnerID: owner, Signature: sig, FoundBy: foundBy})
	}
}

// markFindings puts the open findings on nodes (files' current contents).
func (s *Service) markFindings(ctx context.Context, nodes []Node) error {
	ids := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		if !n.IsDir {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := store.New(s.pool).FindingsOf(ctx, ids)
	if err != nil || len(rows) == 0 {
		return err
	}
	by := make(map[int64]*VirusMark, len(rows))
	for _, r := range rows {
		by[r.FileID] = &VirusMark{FindingID: r.ID, Signature: r.Signature}
	}
	for i := range nodes {
		if m, ok := by[nodes[i].ID]; ok && !nodes[i].IsDir {
			nodes[i].Virus = m
		}
	}
	return nil
}

// markFinding is markFindings for one node.
func (s *Service) markFinding(ctx context.Context, n Node) (Node, error) {
	nodes := []Node{n}
	err := s.markFindings(ctx, nodes)
	return nodes[0], err
}

// Findings lists the open findings, newest first.
func (s *Service) Findings(ctx context.Context) ([]Finding, error) {
	rows, err := store.New(s.pool).ListFindings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Finding, 0, len(rows))
	for _, r := range rows {
		f := Finding{ID: r.ID, Name: r.Name, Path: "/" + r.Path, Storage: r.StorageKey, Size: r.Size, SHA256: shaText(r.Sha256),
			Signature: r.Signature, FoundBy: r.FoundBy, FoundAt: r.FoundAt, Version: r.VersionID != 0}
		if u := s.ownerUser(ctx, r.StorageKey); u.Username != "" {
			f.Owner = u.Username
		}
		out = append(out, f)
	}
	return out, nil
}

// IgnoreFinding dismisses a finding as a false alarm (admins): the mark
// goes and the content's verdict remembers the signature dismissed.
func (s *Service) IgnoreFinding(ctx context.Context, actor audit.Actor, id int64) error {
	q := store.New(s.pool)
	f, err := q.FindingByID(ctx, id)
	if err != nil {
		return ErrFinding
	}
	n, err := q.DismissFinding(ctx, store.DismissFindingParams{ID: id, DismissedBy: actorID(actor)})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrFinding
	}
	if err := q.DismissVerdict(ctx, store.DismissVerdictParams{Sha256: f.Sha256, DismissedSignature: f.Signature}); err != nil {
		return err
	}
	if e, err := q.GetEntryByID(ctx, f.FileID); err == nil {
		s.announce(ctx, e, "virus_ignored")
	}
	return audit.Record(ctx, q, actor, audit.VirusIgnored, audit.Target{Type: "file", Name: strconv.FormatInt(f.FileID, 10)},
		map[string]any{"virus": f.Signature})
}

// DeleteFinding deletes the file of a finding (admins; see the file's
// comment): a current content's file goes to the trash by the ordinary
// delete, without a person's tree, guard or lock in the way (an admin's
// action on a file they may not see). An old version found infected
// leaves the version list, as versions have no trash.
func (s *Service) DeleteFinding(ctx context.Context, actor audit.Actor, id int64) error {
	q := store.New(s.pool)
	f, err := q.FindingByID(ctx, id)
	if err != nil {
		return ErrFinding
	}
	if f.VersionID != 0 {
		if err := s.primary.Remove(ctx, versionPath(f.FileID, f.VersionID)); err != nil && mapStorageErr(err) != ErrNotFound {
			return err
		}
		if err := q.DeleteVersion(ctx, store.DeleteVersionParams{FileID: f.FileID, VersionID: f.VersionID}); err != nil {
			return err
		}
		_, _ = q.DismissFinding(ctx, store.DismissFindingParams{ID: id, DismissedBy: actorID(actor)})
	} else if err := s.trashFindingFile(ctx, actor, f.FileID); err != nil {
		return err
	}
	return audit.Record(ctx, q, actor, audit.VirusDeleted, audit.Target{Type: "file", Name: strconv.FormatInt(f.FileID, 10)},
		map[string]any{"virus": f.Signature})
}

// trashFindingFile deletes file id wherever it is now, by the ordinary
// delete under a hold of its place, judged on the entry's id: a file moved
// between the lookup and the hold is looked up again rather than another
// file at its old name deleted.
func (s *Service) trashFindingFile(ctx context.Context, actor audit.Actor, id int64) error {
	q := store.New(s.pool)
	for range 3 {
		e, err := q.GetEntryByID(ctx, id)
		if err != nil || strings.HasPrefix(e.StorageKey, "trash:") {
			return ErrFinding // gone, or in the trash already
		}
		b, versioned, err := s.backendFor(ctx, e.StorageKey)
		if err != nil {
			return err
		}
		l := loc{m: &mount{key: e.StorageKey, backend: b, versioned: versioned}, inner: e.Path, user: "/" + e.Path}
		_, err = s.remove(ctx, User{ID: actor.ID, Username: actor.Name}, l, DeleteOptions{Cond: Cond{ID: e.ID}}, false)
		if !errors.Is(err, errElsewhere) {
			return err
		}
	}
	return errElsewhere
}

// DeleteOwnFinding is Delete from the file's details: the ordinary delete
// of the file at p (permissions, guards, locks, to the trash), after
// checking the file carries the finding.
func (s *Service) DeleteOwnFinding(ctx context.Context, u User, p string, id int64) error {
	n, err := s.Stat(ctx, u, p)
	if err != nil {
		return err
	}
	f, err := store.New(s.pool).FindingByID(ctx, id)
	if err != nil || f.FileID != n.ID || f.VersionID != 0 || f.DismissedAt != nil {
		return ErrFinding
	}
	if err := s.Delete(ctx, u, p, nil); err != nil {
		return err
	}
	return audit.Record(ctx, store.New(s.pool), audit.Actor{ID: u.ID, Name: u.Username}, audit.VirusDeleted,
		audit.Target{Type: "file", Name: p}, map[string]any{"virus": f.Signature})
}

// trashedPath is where an entry of trash item id is in the primary store
// (inner "" is the item itself).
func trashedPath(id int64, inner string) string {
	if inner == "" {
		return trashPath(id)
	}
	return trashPath(id) + "/" + inner
}

// actorID is an actor's account, nil for the command line or a test.
func actorID(a audit.Actor) *int64 {
	if a.ID == 0 {
		return nil
	}
	id := a.ID
	return &id
}
