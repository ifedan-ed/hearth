package linkupload

// A download's bytes on disk while it runs. linkfetch.Saver writes the
// file's parts where they belong in a file of the upload's own
// (<id>-<created>.part: the row's id and when it was made, so two
// databases' uploads of the same id, tests' in one process, never share
// a file), several connections at once; when it is whole it is
// written into the person's files through files.Service (quota, virus
// scan, versions) and removed. Every few seconds the download's state
// (its parts and how far each got, the file's validator) is kept beside
// it (.json), after the bytes it counts are synced to disk, so a run
// stopped by a deploy goes on from those bytes on the next instance
// instead of byte zero.
//
// The folder is the process's scratch folder's "link-downloads"
// (SCRATCH_DIR, a volume that outlives the container in the Compose
// deployment). serve's sweep of scratch removes only "hearth-*" entries,
// so this folder stays across restarts; SweepJob removes what an
// upload that ended oddly left behind.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"hearth/internal/db/store"
	"hearth/internal/linkfetch"
)

// stagingName is the folder in the scratch folder.
const stagingName = "link-downloads"

// staleAfter: staged files not touched this long belong to no running
// download (a running one keeps its state every few seconds).
const staleAfter = 24 * time.Hour

// kept is the state file's content: the address it is for, so a state
// is never applied to another upload's bytes.
type kept struct {
	URL   string          `json:"url"`
	State linkfetch.State `json:"state"`
}

// staging is one upload's files.
type staging struct {
	part, state string
	url         string
	file        *os.File
}

func (s *Service) stagingDir() string {
	if s.d.Staging != "" {
		return s.d.Staging
	}
	return filepath.Join(os.TempDir(), stagingName)
}

// stagedBase is upload r's files' path without the extension.
func (s *Service) stagedBase(r store.LinkUpload) string {
	return filepath.Join(s.stagingDir(), strconv.FormatInt(r.ID, 10)+"-"+strconv.FormatInt(r.CreatedAt.UnixMicro(), 10))
}

// stage opens upload r's file, and the state kept of an earlier run
// when it is of the same address and its bytes are all in the file (nil
// otherwise: the download starts from zero).
func (s *Service) stage(r store.LinkUpload) (*staging, *linkfetch.State, error) {
	if err := os.MkdirAll(s.stagingDir(), 0o700); err != nil {
		return nil, nil, err
	}
	base, url := s.stagedBase(r), r.Url
	st := &staging{part: base + ".part", state: base + ".json", url: url}
	f, err := os.OpenFile(st.part, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	st.file = f
	raw, err := os.ReadFile(st.state)
	if err != nil {
		return st, nil, nil
	}
	var k kept
	info, serr := f.Stat()
	if json.Unmarshal(raw, &k) != nil || k.URL != url || serr != nil {
		return st, nil, nil
	}
	for _, p := range k.State.Parts {
		if p.Start+p.Done > info.Size() {
			return st, nil, nil
		}
	}
	return st, &k.State, nil
}

// keep records how far the download got: the state is taken first, the
// file synced (so every byte it counts is on disk), then the state
// written whole under its name (a crash leaves the old one or the new).
func (st *staging) keep(state func() linkfetch.State) error {
	k := kept{URL: st.url, State: state()}
	if err := st.file.Sync(); err != nil {
		return err
	}
	raw, err := json.Marshal(k)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(st.state), filepath.Base(st.state)+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), st.state)
}

// drop removes the upload's files (it ended: done, failed or cancelled).
func (st *staging) drop() {
	st.file.Close()
	os.Remove(st.state)
	os.Remove(st.part)
}

// unstage removes upload r's files when no run has them open (its job
// gave up).
func (s *Service) unstage(r store.LinkUpload) {
	base := s.stagedBase(r)
	os.Remove(base + ".json")
	os.Remove(base + ".part")
}

// sweepStaging removes staged files no running download has touched for
// staleAfter (an upload whose job gave up while the process was down).
func sweepStaging(dir string, now time.Time) error {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		info, err := e.Info()
		if err == nil && now.Sub(info.ModTime()) > staleAfter {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return nil
}
