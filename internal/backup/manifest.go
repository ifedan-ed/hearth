package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/backup/dbcopy"
	"hearth/internal/backup/restic"
	"hearth/internal/db/store"
)

// ManifestFormat names the manifest's layout.
const ManifestFormat = "hearth-backup/1"

// manifestFile is the manifest's stream name in its snapshot.
const manifestFile = "/manifest.json"

// Manifest says what one run holds; written last, so a run with one is
// whole.
type Manifest struct {
	Format   string    `json:"format"`
	Run      string    `json:"run"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Release  string    `json:"release"`
	// Parts in the order they were taken.
	Parts []RunPart `json:"parts"`
	// Database is the database part's tables (rows and checksums), for
	// the restore test's comparison.
	Database *dbcopy.Summary `json:"database,omitempty"`
	// Homes, TeamFolders and EndToEnd: who and what the file store's
	// folders were when it was copied (users/<id>, teamfolders/<id>), for
	// restoring one person or folder after accounts changed.
	Homes       []Account          `json:"homes"`
	TeamFolders []TeamFolderRecord `json:"teamFolders"`
	EndToEnd    []StorageFolder    `json:"endToEnd"`
	// KeyCopy: the master key's encrypted copy was kept with this run.
	KeyCopy bool `json:"keyCopy"`
}

// RunPart is one part of a run.
type RunPart struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Snapshot string `json:"snapshot"`
	// Dir is a folder part's folder as it was read (restore takes the
	// snapshot's copy of this folder).
	Dir string `json:"dir,omitempty"`
	// Files and Bytes are what the part held; Added what this run
	// uploaded of it (after deduplication and compression).
	Files   int64           `json:"files"`
	Bytes   int64           `json:"bytes"`
	Added   int64           `json:"added"`
	Seconds float64         `json:"seconds"`
	Summary json.RawMessage `json:"summary,omitempty"`
}

// Account is an account when the run was taken.
type Account struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

// TeamFolderRecord is a team folder when the run was taken.
type TeamFolderRecord struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// StorageFolder is a folder of a storage ("home:5", "Private").
type StorageFolder struct {
	Storage string `json:"storage"`
	Path    string `json:"path"`
}

// Part finds a part's record.
func (m Manifest) Part(name string) (RunPart, bool) {
	for _, p := range m.Parts {
		if p.Name == name {
			return p, true
		}
	}
	return RunPart{}, false
}

// people fills the manifest's accounts, team folders and end-to-end
// folders.
func (s *Service) people(ctx context.Context, m *Manifest) error {
	q := store.New(s.d.Pool)
	homes, err := q.BackupHomes(ctx)
	if err != nil {
		return err
	}
	for _, h := range homes {
		m.Homes = append(m.Homes, Account{ID: h.ID, Username: h.Username, DisplayName: h.DisplayName})
	}
	tfs, err := q.BackupTeamFolders(ctx)
	if err != nil {
		return err
	}
	for _, t := range tfs {
		m.TeamFolders = append(m.TeamFolders, TeamFolderRecord{ID: t.ID, Name: t.Name})
	}
	e2ee, err := q.BackupEndToEndFolders(ctx)
	if err != nil {
		return err
	}
	for _, e := range e2ee {
		m.EndToEnd = append(m.EndToEnd, StorageFolder{Storage: e.StorageKey, Path: e.Path})
	}
	return nil
}

// Run is a finished run as the page and the restore screens list it.
type Run struct {
	ID       string    `json:"id"`
	Snapshot string    `json:"snapshot"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Bytes    int64     `json:"bytes"`
	Files    int64     `json:"files"`
}

// runs lists the finished runs in repo, newest first, from their
// manifests' snapshots (without reading the manifests).
func runs(ctx context.Context, repo restic.Repo) ([]restic.Snapshot, error) {
	return tagged(ctx, repo, "part=manifest")
}

// tagged lists the snapshots with a tag, newest first.
func tagged(ctx context.Context, repo restic.Repo, tag string) ([]restic.Snapshot, error) {
	snaps, err := repo.Snapshots(ctx, tag)
	if err != nil {
		return nil, err
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Time.After(snaps[j].Time) })
	return snaps, nil
}

// readManifest reads one run's manifest.
func readManifest(ctx context.Context, repo restic.Repo, snapshot string) (Manifest, error) {
	var buf bytes.Buffer
	if err := repo.Dump(ctx, snapshot, manifestFile, &buf); err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		return m, fmt.Errorf("backup: manifest: %w", err)
	}
	if m.Format != ManifestFormat {
		return m, fmt.Errorf("backup: manifest format %q", m.Format)
	}
	return m, nil
}

// ErrNoRun: no finished run (with that id).
var ErrNoRun = errors.New("backup: no finished backup to restore from")

// findRun reads the manifest of run id, or of the newest run for "" or
// "latest". The beginning of an id is enough (a run is named by its start,
// so 20261212 is the newest run of that day), and an id that is none names
// the ones there are: someone restoring has no page to look them up in.
func findRun(ctx context.Context, repo restic.Repo, id string) (Manifest, error) {
	return findTagged(ctx, repo, "part=manifest", id)
}

// findTagged is findRun among the manifests with a tag (the mail's runs
// have one of their own, mail.go).
func findTagged(ctx context.Context, repo restic.Repo, tag, id string) (Manifest, error) {
	snaps, err := tagged(ctx, repo, tag)
	if err != nil {
		return Manifest{}, err
	}
	var have []string
	for _, sn := range snaps {
		if id == "" || id == "latest" || strings.HasPrefix(sn.Tag("run"), id) {
			return readManifest(ctx, repo, sn.ID)
		}
		have = append(have, sn.Tag("run"))
	}
	if len(have) == 0 {
		return Manifest{}, ErrNoRun
	}
	return Manifest{}, fmt.Errorf("%w: no run %s; there are %s", ErrNoRun, id, strings.Join(have, ", "))
}

// newRunID names a run by its start, to the second, in UTC.
func newRunID(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
