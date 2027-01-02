package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"

	"hearth/internal/audit"
	"hearth/internal/backup/restic"
)

// ServerReport is what a whole-server restore put back.
type ServerReport struct {
	Run string `json:"run"`
	// Taken is when the run began.
	Taken time.Time     `json:"taken"`
	Parts []PartOutcome `json:"parts"`
}

// PartOutcome is one part's outcome in a restore or a test.
type PartOutcome struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	OK      bool   `json:"ok"`
	Detail  string `json:"detail,omitempty"`
	Summary any    `json:"summary,omitempty"`
}

// RestoreServer puts a whole run back into a new server: the database
// into an empty database, the folders into empty folders, the rest
// through their parts' Load. run "" or "latest" is the newest finished
// run. skip names parts to leave out (a part this build does not know
// must be named there, so nothing is left out unnoticed). The caller then
// starts new sync epochs (cmd/hearth does).
func (s *Service) RestoreServer(ctx context.Context, k KitPlace, run string, to Destination, skip []string, say func(string)) (ServerReport, error) {
	data, err := s.open(k.Target, repoData, k.DataPassword)
	if err != nil {
		return ServerReport{}, err
	}
	defer data.close()
	m, err := findRun(ctx, data.repo, run)
	if err != nil {
		return ServerReport{}, err
	}
	rep := ServerReport{Run: m.Run, Taken: m.Started}
	skipped := map[string]bool{}
	for _, n := range skip {
		skipped[n] = true
	}
	known := map[string]Part{}
	for _, p := range s.parts {
		known[p.Name] = p
	}
	var unknown []string
	for _, rec := range m.Parts {
		if _, ok := known[rec.Name]; !ok && rec.Dir == "" && !skipped[rec.Name] {
			unknown = append(unknown, rec.Name)
		}
	}
	if len(unknown) > 0 {
		return rep, fmt.Errorf("backup: this build cannot restore %s (restore with the release %s, or skip them)", strings.Join(unknown, ", "), m.Release)
	}
	// Every folder is looked at before the first part goes in: the database
	// takes the longest, and would have to be emptied for another try.
	for _, rec := range m.Parts {
		if skipped[rec.Name] {
			continue
		}
		var err error
		if rec.Dir != "" {
			err = emptyDir(to.Dirs[rec.Name])
		} else if ready := known[rec.Name].Ready; ready != nil {
			err = ready(to)
		}
		if err != nil {
			return rep, fmt.Errorf("%s: %w", rec.Title, err)
		}
	}
	for _, rec := range m.Parts {
		if skipped[rec.Name] {
			rep.Parts = append(rep.Parts, PartOutcome{Name: rec.Name, Title: rec.Title, OK: true, Detail: "skipped"})
			continue
		}
		say(rec.Title + "…")
		res := PartOutcome{Name: rec.Name, Title: rec.Title}
		if rec.Dir != "" {
			if err := data.repo.Restore(ctx, rec.Snapshot+":"+rec.Dir, to.Dirs[rec.Name], nil); err != nil {
				return rep, fmt.Errorf("%s: %w", rec.Title, err)
			}
			res.Summary = map[string]int64{"files": rec.Files, "bytes": rec.Bytes}
		} else {
			v, err := s.loadPart(ctx, data.repo, rec, known[rec.Name], to)
			if err != nil {
				return rep, fmt.Errorf("%s: %w", rec.Title, err)
			}
			res.Summary = v
		}
		res.OK = true
		rep.Parts = append(rep.Parts, res)
	}
	return rep, nil
}

// loadPart streams one part's snapshot into its Load.
func (s *Service) loadPart(ctx context.Context, repo restic.Repo, rec RunPart, p Part, to Destination) (any, error) {
	return s.streamPart(ctx, repo, rec, func(r io.Reader) (any, error) { return p.Load(ctx, r, to) })
}

// streamPart runs consume on a stream part's bytes as restic reads them.
func (s *Service) streamPart(ctx context.Context, repo restic.Repo, rec RunPart, consume func(io.Reader) (any, error)) (any, error) {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := repo.Dump(ctx, rec.Snapshot, "/"+rec.Name, pw)
		pw.CloseWithError(err)
		done <- err
	}()
	v, err := consume(pr)
	// Whatever consume left unread (a stream it stopped early) is read
	// out, so restic finishes.
	_, _ = io.Copy(io.Discard, pr)
	if derr := <-done; derr != nil {
		return v, derr
	}
	return v, err
}

// emptyDir makes dir if it is missing and refuses one that holds
// anything: a restore never mixes with files already there.
func emptyDir(dir string) error {
	if dir == "" {
		return errors.New("no folder given to restore into")
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dir, 0o750)
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		// What a new store makes for itself is not someone's data.
		if e.Name() == "lost+found" {
			continue
		}
		return fmt.Errorf("%s is not empty", dir)
	}
	return nil
}

// RestoreKey reads the master key's copy kept with run (or the newest)
// and opens it with the admin's age identity: the hex line
// MASTER_KEY_FILE takes.
func (s *Service) RestoreKey(ctx context.Context, k KitPlace, run string, identity io.Reader) ([]byte, error) {
	ids, err := age.ParseIdentities(identity)
	if err != nil {
		return nil, fmt.Errorf("backup: the age identity: %w", err)
	}
	keys, err := s.open(k.Target, repoKeys, k.KeysPassword)
	if err != nil {
		return nil, err
	}
	defer keys.close()
	snaps, err := keys.repo.Snapshots(ctx, "part=masterkey")
	if err != nil {
		return nil, err
	}
	pick := pickRun(snaps, run)
	if pick == nil {
		return nil, errors.New("backup: no copy of the master key in this backup")
	}
	var buf bytes.Buffer
	if err := keys.repo.Dump(ctx, pick.ID, keyFile, &buf); err != nil {
		return nil, err
	}
	r, err := age.Decrypt(&buf, ids...)
	if err != nil {
		return nil, fmt.Errorf("backup: the key copy does not open with this identity: %w", err)
	}
	return io.ReadAll(io.LimitReader(r, 4096))
}

// RestoreAnchors reads the audit log's day anchors copied with a run
// ("latest": the newest copy), for comparing with the database's
// (`hearth audit verify`). Needs only the kit.
func (s *Service) RestoreAnchors(ctx context.Context, k KitPlace, run string) ([]audit.Anchor, error) {
	keys, err := s.open(k.Target, repoKeys, k.KeysPassword)
	if err != nil {
		return nil, err
	}
	defer keys.close()
	snaps, err := keys.repo.Snapshots(ctx, "part=auditanchors")
	if err != nil {
		return nil, err
	}
	pick := pickRun(snaps, run)
	if pick == nil {
		return nil, errors.New("backup: no copy of the audit anchors in this backup")
	}
	var buf bytes.Buffer
	if err := keys.repo.Dump(ctx, pick.ID, anchorsFile, &buf); err != nil {
		return nil, err
	}
	var out []audit.Anchor
	return out, json.Unmarshal(buf.Bytes(), &out)
}

// pickRun is a run's snapshot among snaps ("latest" or "": the newest;
// the beginning of an id, such as a date, will do, as in findRun), nil
// when there is none.
func pickRun(snaps []restic.Snapshot, run string) *restic.Snapshot {
	var pick *restic.Snapshot
	for i := range snaps {
		sn := &snaps[i]
		if run != "" && run != "latest" && !strings.HasPrefix(sn.Tag("run"), run) {
			continue
		}
		if pick == nil || sn.Time.After(pick.Time) {
			pick = sn
		}
	}
	return pick
}

// storageDir is where a storage's files are inside a files snapshot.
func storageDir(rec RunPart, prefix string) string { return path.Join(rec.Dir, prefix) }

// cleanRel checks a folder path inside a storage ("" or "Docs/2024").
func cleanRel(p string) (string, error) {
	p = strings.Trim(p, "/")
	if p == "" {
		return "", nil
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") || strings.Contains(p, "\x00") {
		return "", errors.New("not a folder path")
	}
	return c, nil
}

// stageDir is a folder on disk for one restore's or test's files. What one
// that was killed left there goes first: the lane runs one at a time.
func (s *Service) stageDir(name string) (string, error) {
	dir := filepath.Join(s.d.Config.WorkDir, "stage")
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, name+"-")
}
