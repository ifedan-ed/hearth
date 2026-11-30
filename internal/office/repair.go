package office

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/officerepair"
)

// Repairing a damaged document (docs/decisions.md, "Repairing office
// files"): "Repair a copy" on a file that does not open, or from the
// file's menu. The repair itself is internal/officerepair (pure Go, over
// memory, with hard limits); here it is given the person's file, read
// as they may read it, and its result is written beside the original as
// "name (repaired).docx" through files.Write, so the quota, the virus
// scan, the activity feed and the sync clients see an ordinary new file.
// The original is read only, never written.
//
// Repairs run a few at a time (repairSlots), on the request: a typical
// document takes milliseconds and the largest the limits allow a few
// seconds (docs/performance.md), so a job lane would only add a wait.

// repairWorkers is how many repairs run at once on one instance; more
// wait up to repairWait, then are told the server is busy.
const (
	repairWorkers = 2
	repairWait    = 20 * time.Second
)

// RepairResult is what a repair made.
type RepairResult struct {
	// File is the copy (none when Intact).
	File files.Node
	// Lost lists, in plain words, what the copy does not have.
	Lost []string `json:"lost"`
	// Intact: nothing was wrong with the file; no copy was made.
	Intact bool `json:"intact"`
}

// Refusals of a repair.
var (
	ErrRepairTooLarge  = fault.New(413, "repair_too_large", "This file is too large to repair")
	ErrRepairNothing   = fault.Invalid("repair_nothing", "Nothing of this file could be recovered")
	ErrRepairProtected = fault.Invalid("repair_protected", "This file is protected by a password")
	ErrRepairFileType  = fault.Invalid("repair_file_type", "Only Word, Excel, PowerPoint and OpenDocument files can be repaired")
	ErrRepairBusy      = fault.New(503, "repair_busy", "The server is busy; try again in a moment")
)

// Repair makes a repaired copy of the file id beside it.
func (s *Service) Repair(ctx context.Context, person store.User, id int64) (RepairResult, error) {
	set, err := s.current(ctx)
	if err != nil {
		return RepairResult{}, err
	}
	if !set.Enabled {
		return RepairResult{}, ErrOff
	}
	if ok, err := s.mayUse(ctx, set, person.ID); err != nil || !ok {
		if err == nil {
			err = ErrNotAllowed
		}
		return RepairResult{}, err
	}
	u := files.User{ID: person.ID, Username: person.Username, Guest: person.Kind == "guest"}
	nodes, err := s.files.ByIDs(ctx, u, []int64{id})
	if err != nil {
		return RepairResult{}, err
	}
	if len(nodes) == 0 {
		return RepairResult{}, files.ErrNotFound
	}
	n := nodes[0]
	if n.IsDir || !officerepair.Repairable(n.Name) {
		return RepairResult{}, ErrRepairFileType
	}
	if n.Size > officerepair.DefaultLimits.MaxInput {
		return RepairResult{}, ErrRepairTooLarge
	}

	select {
	case s.repairSlots <- struct{}{}:
		defer func() { <-s.repairSlots }()
	case <-time.After(repairWait):
		return RepairResult{}, ErrRepairBusy
	case <-ctx.Done():
		return RepairResult{}, ctx.Err()
	}

	r, _, err := s.files.Read(ctx, u, n.Path, 0, -1)
	if err != nil {
		return RepairResult{}, err
	}
	src, err := io.ReadAll(io.LimitReader(r, officerepair.DefaultLimits.MaxInput+1))
	r.Close()
	if err != nil {
		return RepairResult{}, err
	}
	if int64(len(src)) > officerepair.DefaultLimits.MaxInput {
		return RepairResult{}, ErrRepairTooLarge
	}
	started := time.Now()
	out, rep, err := officerepair.Repair(ctx, src, officerepair.Options{Name: n.Name})
	s.log.Info("office repair", "file", id, "bytes", len(src), "took", time.Since(started), "steps", rep.Steps, "lost", len(rep.Lost), "err", err)
	switch {
	case errors.Is(err, officerepair.ErrTooLarge), errors.Is(err, officerepair.ErrTooDeep):
		return RepairResult{}, ErrRepairTooLarge
	case errors.Is(err, officerepair.ErrEncrypted):
		return RepairResult{}, ErrRepairProtected
	case errors.Is(err, officerepair.ErrNotOffice), errors.Is(err, officerepair.ErrNoContent):
		return RepairResult{}, ErrRepairNothing
	case err != nil:
		return RepairResult{}, err
	}
	if rep.Intact {
		// Nothing was wrong: no copy is made, as it would be the same
		// document again.
		return RepairResult{Intact: true, Lost: []string{}}, nil
	}
	dir := path.Dir(n.Path)
	name, err := s.files.FreeName(ctx, u, dir, officerepair.RepairedName(n.Name))
	if err != nil {
		return RepairResult{}, err
	}
	copyNode, _, err := s.files.Write(ctx, u, path.Join(dir, name), bytes.NewReader(out), int64(len(out)), files.WriteOptions{IfNoneMatch: "*"})
	if err != nil {
		return RepairResult{}, err
	}
	lost := rep.Lost
	if lost == nil {
		lost = []string{}
	}
	return RepairResult{File: copyNode, Lost: lost, Intact: rep.Intact}, nil
}
