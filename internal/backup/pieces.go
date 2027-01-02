package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/atrest"
	"hearth/internal/backup/restic"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/jobs"
	"hearth/internal/notifications"
	"hearth/internal/storage/local"
)

// Restoring one person or one folder: from a run's file store snapshot,
// into a new folder "Restored <date>" in a person's own files, beside
// everything there and never over it. Files encrypted at rest are opened
// with the keys the server holds now (a person deleted since took theirs
// with them, and their files stay closed); folders encrypted end to end
// are left out (only their owner's keys open them, so a copy in a plain
// folder would be unreadable bytes under sealed names).

// RestoreAsk is what an admin asks to restore.
type RestoreAsk struct {
	// Place is the place to restore from; 0 the first.
	Place int64 `json:"place,omitempty"`
	// Run is the run's id; "" the newest.
	Run string `json:"run" maxLength:"40"`
	// Storage is "home:<id>" (a person's files), "tf:<id>" (a team
	// folder) or "lib:<id>" (a space's library), as the run knew them.
	Storage string `json:"storage" maxLength:"40"`
	// Path is a folder inside it; "" restores all of it.
	Path string `json:"path" maxLength:"4096"`
	// Into is the person whose files get the "Restored" folder.
	Into int64 `json:"into"`
	// What is "files" (the default) or "pim": a person's calendars, task
	// lists and address books (Storage "home:<id>"; Path unused), from the
	// run's database part, as new collections beside Into's own
	// (pimrestore.go).
	What string `json:"what,omitempty" enum:"files,pim"`
}

// whatPIM is RestoreAsk.What for calendars and contacts.
const whatPIM = "pim"

// PiecesReport is what a restore of a person or folder did.
type PiecesReport struct {
	Run      string `json:"run"`
	Into     string `json:"into"`
	Folder   string `json:"folder"`
	Files    int64  `json:"files"`
	Bytes    int64  `json:"bytes"`
	EndToEnd int64  `json:"endToEnd"`
	Closed   int64  `json:"closed"`
	// Collections and Items: what a restore of calendars and contacts
	// made (calendars, task lists and address books; their events, tasks
	// and cards).
	Collections int64 `json:"collections,omitempty"`
	Items       int64 `json:"items,omitempty"`
	// Failed is how many could not be restored; Errors says why for the
	// first twenty.
	Failed  int64    `json:"failed,omitempty"`
	Errors  []string `json:"errors,omitempty"`
	Seconds float64  `json:"seconds"`
}

// QueueRestore checks a request and queues it; the person it goes to is
// told when it is done.
func (s *Service) QueueRestore(ctx context.Context, by int64, req RestoreAsk) error {
	if !s.Enabled() {
		return ErrOff
	}
	if _, ok := files.StoragePrefix(req.Storage); !ok {
		return fault.Invalid("invalid_storage", "Not a person's files or a space's library")
	}
	if req.What == whatPIM && !strings.HasPrefix(req.Storage, "home:") {
		return fault.Invalid("invalid_storage", "Calendars and contacts are a person's")
	}
	if _, err := cleanRel(req.Path); err != nil {
		return fault.Invalid("invalid_path", "Not a folder path")
	}
	if _, err := store.New(s.d.Pool).GetUser(ctx, req.Into); db.NotFound(err) {
		return fault.Invalid("invalid_person", "No such person")
	} else if err != nil {
		return err
	}
	_, err := s.d.Jobs.EnqueueAt(ctx, kindRestore, "", restorePayload{RestoreAsk: req, By: by}, s.d.Now(), jobs.PriorityInteractive)
	return err
}

type restorePayload struct {
	RestoreAsk
	By int64 `json:"by"`
}

func (s *Service) restoreJob(ctx context.Context, raw json.RawMessage) error {
	var p restorePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return jobs.Permanent(err)
	}
	_, err := s.RestorePieces(ctx, &p.By, p.RestoreAsk)
	if err != nil {
		return jobs.Permanent(err)
	}
	return nil
}

// RestorePieces restores one person's files or one folder, or one
// person's calendars and contacts, now.
func (s *Service) RestorePieces(ctx context.Context, by *int64, req RestoreAsk) (PiecesReport, error) {
	started := s.d.Now()
	rep := PiecesReport{Run: req.Run}
	row, err := store.New(s.d.Pool).StartBackupRun(ctx, store.StartBackupRunParams{Kind: "restore", ByUser: by, RunRef: req.Run})
	if err != nil {
		return rep, err
	}
	var runErr error
	if req.What == whatPIM {
		runErr = s.restorePIM(ctx, req, &rep)
	} else {
		runErr = s.restorePieces(ctx, req, &rep)
	}
	rep.Seconds = s.d.Now().Sub(started).Seconds()
	s.finish(ctx, row.ID, rep.Run, rep, runErr)
	who := []int64{req.Into}
	if by != nil && *by != req.Into {
		who = append(who, *by)
	}
	text := rep.told(req.What)
	link := files.WebLink(rep.Folder)
	if req.What == whatPIM {
		link = "/calendar"
	}
	if runErr != nil {
		text, link = "A restore from the backup failed: "+short(runErr), "/admin/backups"
	}
	for _, id := range who {
		if announce, err := s.d.Notes.Notify(context.WithoutCancel(ctx), nil, id, notifications.KindServer, text, link); err == nil {
			announce()
		}
	}
	return rep, runErr
}

func (s *Service) restorePieces(ctx context.Context, req RestoreAsk, rep *PiecesReport) error {
	prefix, ok := files.StoragePrefix(req.Storage)
	if !ok {
		return errors.New("not a storage on the file store")
	}
	rel, err := cleanRel(req.Path)
	if err != nil {
		return err
	}
	u, err := store.New(s.d.Pool).GetUser(ctx, req.Into)
	if err != nil {
		return fmt.Errorf("the person to restore into: %w", err)
	}
	into := files.User{ID: u.ID, Username: u.Username}
	rep.Into = u.Username
	data, err := s.openData(ctx, req.Place)
	if err != nil {
		return err
	}
	defer data.close()
	m, err := findRun(ctx, data.repo, req.Run)
	if err != nil {
		return err
	}
	rep.Run = m.Run
	rec, ok := m.Part("files")
	if !ok {
		return errors.New("this backup holds no file store")
	}
	stage, err := s.stageDir("restore")
	if err != nil {
		return err
	}
	defer removeAll(stage)
	src := storageDir(rec, prefix)
	if rel != "" {
		src = path.Join(src, rel)
	}
	if err := data.repo.Restore(ctx, rec.Snapshot, stage, []string{src}); err != nil {
		return err
	}
	root := filepath.Join(stage, filepath.FromSlash(src))
	// The staged copy holds the bytes as stored: a reader over it with
	// the server's keys opens what is encrypted at rest (and only reads;
	// nothing is sealed there).
	base, err := local.New(stage)
	if err != nil {
		return err
	}
	reader := atrest.Wrap(base, s.d.Keyring, neverSeal{})
	sealedPaths := endToEndUnder(m, req.Storage, rel)

	label := time.Now().In(s.d.Zone).Format("2006-01-02")
	name, err := s.d.Files.FreeName(ctx, into, "/", "Restored "+label+" "+sourceLabel(m, req.Storage, rel))
	if err != nil {
		return err
	}
	rep.Folder = "/" + name
	if _, err := s.d.Files.Mkdir(ctx, into, rep.Folder); err != nil {
		return err
	}
	made := map[string]bool{rep.Folder: true}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) && p == root {
				return errors.New("that folder is not in this backup")
			}
			return werr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		inner, _ := filepath.Rel(root, p)
		inner = filepath.ToSlash(inner)
		if inner == "." {
			return nil
		}
		full := path.Join(rel, inner)
		if sealedPaths(full) {
			if d.IsDir() {
				rep.EndToEnd++
				return filepath.SkipDir
			}
			return nil
		}
		dest := path.Join(rep.Folder, inner)
		if d.IsDir() {
			if !made[dest] {
				if _, err := s.d.Files.Mkdir(ctx, into, dest); err != nil && !errors.Is(err, files.ErrExists) {
					rep.fail(inner, err)
					return filepath.SkipDir
				}
				made[dest] = true
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		stagePath, _ := filepath.Rel(stage, p)
		rc, err := reader.Read(ctx, filepath.ToSlash(stagePath), 0, -1)
		if err != nil {
			rep.Closed++
			rep.fail(inner, err)
			return nil
		}
		info, _ := d.Info()
		n, _, err := s.d.Files.Write(ctx, into, dest, rc, -1, files.WriteOptions{IfNoneMatch: "*", MTime: info.ModTime()})
		rc.Close()
		if err != nil {
			rep.fail(inner, err)
			return nil
		}
		rep.Files++
		rep.Bytes += n.Size
		return nil
	})
}

// neverSeal is the staged copy's policy: a reader, nothing is written.
type neverSeal struct{}

func (neverSeal) SealFor(context.Context, string) (string, bool, error) { return "", false, nil }
func (neverSeal) MaySeal(context.Context, string) (bool, error)         { return true, nil }

// endToEndUnder says whether a path inside a storage is in a folder the
// run knew as encrypted end to end.
func endToEndUnder(m Manifest, storage, _ string) func(string) bool {
	var roots []string
	for _, e := range m.EndToEnd {
		if e.Storage == storage {
			roots = append(roots, e.Path)
		}
	}
	return func(p string) bool {
		for _, r := range roots {
			if p == r || strings.HasPrefix(p, r+"/") {
				return true
			}
		}
		return false
	}
}

// sourceLabel names what was restored ("anna", "Team Projects/Docs").
func sourceLabel(m Manifest, storage, rel string) string {
	name := storage
	kind, idText, _ := strings.Cut(storage, ":")
	id, _ := strconv.ParseInt(idText, 10, 64)
	switch kind {
	case "home":
		for _, h := range m.Homes {
			if h.ID == id {
				name = h.Username
			}
		}
	case "tf":
		for _, t := range m.TeamFolders {
			if t.ID == id {
				name = t.Name
			}
		}
	}
	if rel != "" {
		name += " " + path.Base(rel)
	}
	return strings.ReplaceAll(name, "/", " ")
}

// fail notes something that could not be restored.
func (r *PiecesReport) fail(p string, err error) {
	r.Failed++
	if len(r.Errors) < 20 {
		r.Errors = append(r.Errors, p+": "+err.Error())
	}
}

// told is a finished restore in the words of its notice.
func (r *PiecesReport) told(what string) string {
	text := "Files restored into " + r.Folder
	if what == whatPIM {
		text = fmt.Sprintf("Calendars and contacts restored: %d, with %d items", r.Collections, r.Items)
	}
	if r.Failed > 0 {
		text += fmt.Sprintf(". Could not be restored: %d", r.Failed)
	}
	return text
}

// SnapshotEntry is one item of a run's file store, for choosing what to restore.
type SnapshotEntry struct {
	Name  string    `json:"name"`
	IsDir bool      `json:"isDir"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
}

// Browse lists a folder of a storage in a run at a place, folders first.
func (s *Service) Browse(ctx context.Context, place int64, run, storage, folder string) ([]SnapshotEntry, error) {
	prefix, ok := files.StoragePrefix(storage)
	if !ok {
		return nil, fault.Invalid("invalid_storage", "Not a person's files or a space's library")
	}
	rel, err := cleanRel(folder)
	if err != nil {
		return nil, fault.Invalid("invalid_path", "Not a folder path")
	}
	data, err := s.openData(ctx, place)
	if err != nil {
		return nil, err
	}
	defer data.close()
	m, err := findRun(ctx, data.repo, run)
	if err != nil {
		return nil, err
	}
	rec, ok := m.Part("files")
	if !ok {
		return []SnapshotEntry{}, nil
	}
	dir := storageDir(rec, prefix)
	if rel != "" {
		dir = path.Join(dir, rel)
	}
	nodes, err := data.repo.List(ctx, rec.Snapshot, dir)
	if err != nil {
		return nil, err
	}
	sealedPaths := endToEndUnder(m, storage, rel)
	out := []SnapshotEntry{}
	for _, n := range nodes {
		if sealedPaths(path.Join(rel, n.Name)) {
			continue
		}
		out = append(out, SnapshotEntry{Name: n.Name, IsDir: n.Type == "dir", Size: n.Size, MTime: n.MTime})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// RunDetail is a finished run as the restore screen shows it: when, and
// whose files it holds.
type RunDetail struct {
	Run         string             `json:"run"`
	Started     time.Time          `json:"started"`
	Homes       []Account          `json:"homes"`
	TeamFolders []TeamFolderRecord `json:"teamFolders"`
	Parts       []RunPart          `json:"parts"`
	KeyCopy     bool               `json:"keyCopy"`
}

// Runs lists the finished runs at a place, newest first.
func (s *Service) Runs(ctx context.Context, place int64) ([]restic.Snapshot, error) {
	data, err := s.openData(ctx, place)
	if err != nil {
		return nil, err
	}
	defer data.close()
	return runs(ctx, data.repo)
}

// RunInfo reads one run's manifest at a place.
func (s *Service) RunInfo(ctx context.Context, place int64, run string) (RunDetail, error) {
	data, err := s.openData(ctx, place)
	if err != nil {
		return RunDetail{}, err
	}
	defer data.close()
	m, err := findRun(ctx, data.repo, run)
	if errors.Is(err, ErrNoRun) {
		return RunDetail{}, fault.New(404, "not_found", "No such backup")
	}
	if err != nil {
		return RunDetail{}, err
	}
	return RunDetail{Run: m.Run, Started: m.Started, Homes: m.Homes, TeamFolders: m.TeamFolders, Parts: m.Parts, KeyCopy: m.KeyCopy}, nil
}
