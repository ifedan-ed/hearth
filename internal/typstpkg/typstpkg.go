// Package typstpkg keeps Hearth's own mirror of Typst Universe, typst's
// package registry (docs/typst-v2.md, step 3), so documents can import
// packages ("#import "@preview/cetz:0.4.2"") while no compile ever
// reaches the network.
//
// What is kept, all in one folder (TYPST_PACKAGES):
//
//   - index/preview.json: the registry's list of every package version,
//     fetched by the "typst.packages_index" job (daily, and when an admin
//     asks). Only versions it lists are ever fetched.
//   - archives/preview/<name>-<version>.tar.gz: each version's archive as
//     the registry serves it, fetched by the server the first time a
//     document imports it (a full mirror is 1.3 GB for 5,297 versions,
//     measured 2026-11-25; most are never used).
//   - unpacked/preview/<name>/<version>/: the same files unpacked, the
//     layout typst's --package-path reads; the jailed compile may read
//     this folder and nothing else of the mirror.
//
// Each archive's SHA-256 is recorded when it is first fetched (the
// registry publishes none) and checked again whenever it is served to a
// browser; a version once mirrored is never fetched again or replaced
// (versions in Typst Universe never change), so a document compiles with
// the same bytes for good. An archive is unpacked only as plain files and
// folders inside its own folder, within size and count limits.
//
// The browser's compiler is given the archive (GET /typst/packages/...)
// and unpacks it itself (typst.ts); the server's compile reads the
// unpacked folder. Both are Hearth's copy: the browser never fetches from
// anywhere else.
package typstpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/singleflight"

	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// Config is the mirror's deploy settings (config.Typst).
type Config struct {
	// Dir is the mirror's folder (TYPST_PACKAGES). Empty: packages off.
	Dir string
	// URL is the registry's address (TYPST_PACKAGES_URL), the one place
	// archives and the index are fetched from.
	URL string
	// MaxArchive is the largest archive fetched, in bytes.
	MaxArchive int64
	// MaxUnpacked is the most one version may hold unpacked, in bytes.
	MaxUnpacked int64
}

// Namespace is the one namespace mirrored: Typst Universe's.
const Namespace = "preview"

// Spec names a package version.
type Spec struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Version   string `json:"version"`
}

func (s Spec) String() string { return "@" + s.Namespace + "/" + s.Name + ":" + s.Version }

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	versionRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
	// specRe finds package imports in Typst source and in typst's messages.
	specRe = regexp.MustCompile(`@([a-z][a-z0-9-]{0,31})/([a-z0-9][a-z0-9_-]{0,63}):([0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6})`)
)

// Valid says whether s is a well-formed name of a mirrorable version.
func (s Spec) Valid() bool {
	return s.Namespace == Namespace && nameRe.MatchString(s.Name) && versionRe.MatchString(s.Version)
}

// SpecsIn finds the package versions named in text (Typst source, or
// typst's own messages), each once.
func SpecsIn(text string) []Spec {
	var out []Spec
	seen := map[Spec]bool{}
	for _, m := range specRe.FindAllStringSubmatch(text, 64) {
		s := Spec{m[1], m[2], m[3]}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Refusals.
var (
	ErrOff         = fault.New(503, "typst_packages_off", "Packages are off on this server")
	ErrUnknown     = fault.New(404, "typst_package_unknown", "That package version is not in Typst Universe")
	ErrNotMirrored = fault.New(404, "typst_package_not_mirrored", "That package is not on this server yet; open the document signed in")
	ErrNoIndex     = fault.New(503, "typst_packages_no_index", "The package list has not been fetched yet")
)

// Service is the mirror. A nil *Service is packages off.
type Service struct {
	cfg  Config
	q    *store.Queries
	http *http.Client

	mu      sync.Mutex
	index   map[string]map[string]bool // name -> versions
	indexAt time.Time
	// lookedAt is when the index file was last checked for a newer copy
	// (fresh).
	lookedAt time.Time
	flight   singleflight.Group
}

// indexLook is how often the index file is checked for a copy written by
// another process: the daily job runs in the jobs process
// (HEARTH_ROLE=jobs), while web compiles and shows the list, and both
// share the folder.
const indexLook = 30 * time.Second

// fresh reads the index file again when another process wrote a newer
// one since this process last read it; at most a stat every indexLook.
func (s *Service) fresh() {
	s.mu.Lock()
	if time.Since(s.lookedAt) < indexLook {
		s.mu.Unlock()
		return
	}
	s.lookedAt = time.Now()
	at := s.indexAt
	s.mu.Unlock()
	if st, err := os.Stat(s.indexPath()); err == nil && st.ModTime().After(at) {
		_ = s.loadIndex()
	}
}

// New returns the mirror, or nil when cfg.Dir is empty.
func New(cfg Config, q *store.Queries) (*Service, error) {
	if cfg.Dir == "" {
		return nil, nil
	}
	if !strings.HasPrefix(cfg.URL, "https://") && !strings.HasPrefix(cfg.URL, "http://") {
		return nil, errors.New("typstpkg: TYPST_PACKAGES_URL must be an http or https address")
	}
	for _, d := range []string{"index", "archives/" + Namespace, "unpacked/" + Namespace, "tmp"} {
		if err := os.MkdirAll(filepath.Join(cfg.Dir, d), 0o755); err != nil {
			return nil, fmt.Errorf("typstpkg: %w", err)
		}
	}
	s := &Service{cfg: cfg, q: q, http: &http.Client{Timeout: 5 * time.Minute}}
	// An index fetched before is used at once; none yet is fine (the job
	// fetches it).
	_ = s.loadIndex()
	return s, nil
}

// Enabled reports whether packages are on.
func (s *Service) Enabled() bool { return s != nil }

// Root is the unpacked tree, as typst's --package-path takes it
// (<root>/<namespace>/<name>/<version>).
func (s *Service) Root() string { return filepath.Join(s.cfg.Dir, "unpacked") }

func (s *Service) indexPath() string { return filepath.Join(s.cfg.Dir, "index", Namespace+".json") }

// indexEntry is the part of a registry entry Hearth reads.
type indexEntry struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (s *Service) loadIndex() error {
	data, err := os.ReadFile(s.indexPath())
	if err != nil {
		return err
	}
	st, _ := os.Stat(s.indexPath())
	idx, err := parseIndex(data)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.index, s.indexAt = idx, st.ModTime()
	s.mu.Unlock()
	return nil
}

func parseIndex(data []byte) (map[string]map[string]bool, error) {
	var es []indexEntry
	if err := json.Unmarshal(data, &es); err != nil {
		return nil, fmt.Errorf("typstpkg: the index is not a package list: %w", err)
	}
	idx := map[string]map[string]bool{}
	for _, e := range es {
		if !(Spec{Namespace, e.Name, e.Version}).Valid() {
			continue
		}
		if idx[e.Name] == nil {
			idx[e.Name] = map[string]bool{}
		}
		idx[e.Name][e.Version] = true
	}
	if len(idx) == 0 {
		return nil, errors.New("typstpkg: the index lists no packages")
	}
	return idx, nil
}

// get fetches url, at most max bytes.
func (s *Service) get(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "hearth-typst-mirror")
	res, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("typstpkg: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, ErrUnknown
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("typstpkg: %s answered %s", url, res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, fmt.Errorf("typstpkg: %w", err)
	}
	if int64(len(data)) > max {
		return nil, fault.New(413, "typst_package_too_large", fmt.Sprintf("The package is over %d MB", max>>20))
	}
	return data, nil
}

// RefreshIndex fetches the registry's package list (the admin job).
func (s *Service) RefreshIndex(ctx context.Context) (int, error) {
	if s == nil {
		return 0, ErrOff
	}
	data, err := s.get(ctx, strings.TrimRight(s.cfg.URL, "/")+"/"+Namespace+"/index.json", 64<<20)
	if err != nil {
		return 0, err
	}
	idx, err := parseIndex(data)
	if err != nil {
		return 0, err
	}
	if err := writeAtomic(s.cfg.Dir, s.indexPath(), data); err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.index, s.indexAt = idx, time.Now()
	s.mu.Unlock()
	n := 0
	for _, vs := range idx {
		n += len(vs)
	}
	return n, nil
}

// IndexInfo is what the admins' screen says about the list.
type IndexInfo struct {
	Fetched  *time.Time `json:"fetched,omitempty"`
	Packages int        `json:"packages"`
	Versions int        `json:"versions"`
}

// Index describes the list held now.
func (s *Service) Index() IndexInfo {
	s.fresh()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out IndexInfo
	if s.index != nil {
		t := s.indexAt
		out.Fetched = &t
	}
	out.Packages = len(s.index)
	for _, vs := range s.index {
		out.Versions += len(vs)
	}
	return out
}

func (s *Service) listed(sp Spec) (bool, error) {
	s.fresh()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index == nil {
		return false, ErrNoIndex
	}
	return s.index[sp.Name][sp.Version], nil
}

// listedFetching is listed, fetching the index first when none is held
// yet (a new server before its first daily job).
func (s *Service) listedFetching(ctx context.Context, sp Spec) (bool, error) {
	ok, err := s.listed(sp)
	if errors.Is(err, ErrNoIndex) {
		if _, err := s.RefreshIndex(ctx); err != nil {
			return false, err
		}
		return s.listed(sp)
	}
	return ok, err
}

func (s *Service) archivePath(sp Spec) string {
	return filepath.Join(s.cfg.Dir, "archives", sp.Namespace, sp.Name+"-"+sp.Version+".tar.gz")
}

func (s *Service) unpackedPath(sp Spec) string {
	return filepath.Join(s.Root(), sp.Namespace, sp.Name, sp.Version)
}

// Mirrored is one version Hearth holds.
type Mirrored struct {
	Spec
	SHA256   string    `json:"sha256"`
	Size     int64     `json:"size" doc:"The archive's bytes"`
	Unpacked int64     `json:"unpacked" doc:"Its files' bytes"`
	Fetched  time.Time `json:"fetched"`
	Used     time.Time `json:"used"`
}

// Has says whether the version is mirrored (a cheap check for a public
// request, which never mirrors).
func (s *Service) Has(ctx context.Context, sp Spec) (bool, error) {
	if s == nil {
		return false, ErrOff
	}
	_, err := s.q.TypstPackage(ctx, store.TypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// maxDeps bounds the packages one Ensure brings in with their own
// imports (a package's dependencies, theirs...).
const maxDeps = 64

// Ensure makes sure the version, and the packages it imports, are
// mirrored and unpacked, fetching what is missing (only versions the
// index lists). Only the version asked for can fail it: the others are
// found by their text (depsIn), a comment or an example too, so one that
// cannot be had may never be needed, and typst names it if it is.
func (s *Service) Ensure(ctx context.Context, sp Spec) error {
	if s == nil {
		return ErrOff
	}
	seen := map[Spec]bool{}
	todo := []Spec{sp}
	for len(todo) > 0 {
		cur := todo[0]
		todo = todo[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		if len(seen) > maxDeps {
			return nil
		}
		deps, err := s.ensureOne(ctx, cur)
		if err != nil && (cur == sp || ctx.Err() != nil) {
			return err
		}
		todo = append(todo, deps...)
	}
	return nil
}

// ensureOne mirrors one version (once at a time per version, across the
// process) and returns the versions its source imports.
func (s *Service) ensureOne(ctx context.Context, sp Spec) ([]Spec, error) {
	if !sp.Valid() {
		return nil, ErrUnknown
	}
	v, err, _ := s.flight.Do(sp.String(), func() (any, error) {
		row, err := s.q.TypstPackage(ctx, store.TypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version})
		if err == nil {
			if _, err := os.Stat(s.unpackedPath(sp)); err == nil {
				_ = s.q.TouchTypstPackage(ctx, store.TouchTypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version})
				return depsIn(s.unpackedPath(sp)), nil
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		var data []byte
		if err == nil {
			// The record is there but not the files (a new instance, a
			// cleared folder): the archive is used if it is still the
			// same bytes, else fetched again and held to the recorded
			// checksum.
			data, _ = os.ReadFile(s.archivePath(sp))
			if sum := sha256.Sum256(data); !bytes.Equal(sum[:], row.Sha256) {
				data = nil
			}
		} else if ok, err := s.listedFetching(ctx, sp); err != nil {
			return nil, err
		} else if !ok {
			return nil, ErrUnknown
		}
		if data == nil {
			data, err = s.get(ctx, fmt.Sprintf("%s/%s/%s-%s.tar.gz", strings.TrimRight(s.cfg.URL, "/"), sp.Namespace, sp.Name, sp.Version), s.cfg.MaxArchive)
			if err != nil {
				return nil, err
			}
		}
		sum := sha256.Sum256(data)
		if row.Sha256 != nil && !bytes.Equal(sum[:], row.Sha256) {
			return nil, fmt.Errorf("typstpkg: %s changed at the registry since it was mirrored; the mirrored version is kept", sp)
		}
		unpacked, err := s.unpack(sp, data)
		if err != nil {
			return nil, err
		}
		if err := writeAtomic(s.cfg.Dir, s.archivePath(sp), data); err != nil {
			return nil, err
		}
		if err := s.q.SaveTypstPackage(ctx, store.SaveTypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version,
			Sha256: sum[:], Size: int64(len(data)), Unpacked: unpacked}); err != nil {
			return nil, err
		}
		return depsIn(s.unpackedPath(sp)), nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]Spec), nil
}

// Archive is the version's archive for a browser, mirrored first when
// mirror is true (a signed-in person), its checksum checked.
func (s *Service) Archive(ctx context.Context, sp Spec, mirror bool) ([]byte, error) {
	if s == nil {
		return nil, ErrOff
	}
	if !sp.Valid() {
		return nil, ErrUnknown
	}
	if mirror {
		if err := s.Ensure(ctx, sp); err != nil {
			return nil, err
		}
	}
	row, err := s.q.TypstPackage(ctx, store.TypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotMirrored
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.archivePath(sp))
	if err != nil {
		return nil, ErrNotMirrored
	}
	if sum := sha256.Sum256(data); !bytes.Equal(sum[:], row.Sha256) {
		return nil, fmt.Errorf("typstpkg: %s on disk is not the archive mirrored (checksum)", sp)
	}
	_ = s.q.TouchTypstPackage(ctx, store.TouchTypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version})
	return data, nil
}

// List is every mirrored version, by name and version.
func (s *Service) List(ctx context.Context) ([]Mirrored, error) {
	if s == nil {
		return nil, ErrOff
	}
	rows, err := s.q.TypstPackages(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Mirrored, len(rows))
	for i, r := range rows {
		out[i] = Mirrored{Spec: Spec{r.Namespace, r.Name, r.Version}, SHA256: fmt.Sprintf("%x", r.Sha256), Size: r.Size,
			Unpacked: r.Unpacked, Fetched: r.FetchedAt, Used: r.UsedAt}
	}
	return out, nil
}

// Remove deletes a mirrored version (a document importing it fetches it
// again, held to nothing: its record goes too).
func (s *Service) Remove(ctx context.Context, sp Spec) error {
	if s == nil {
		return ErrOff
	}
	if !sp.Valid() {
		return ErrUnknown
	}
	if err := os.RemoveAll(s.unpackedPath(sp)); err != nil {
		return err
	}
	if err := os.Remove(s.archivePath(sp)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.q.DeleteTypstPackage(ctx, store.DeleteTypstPackageParams{Namespace: sp.Namespace, Name: sp.Name, Version: sp.Version})
}

// maxEntries bounds the files and folders of one archive.
const maxEntries = 20000

// unpack writes the archive's files into a fresh folder and moves it into
// place: plain files and folders only, each inside the version's folder,
// within the size and count limits. It returns the files' total size.
func (s *Service) unpack(sp Spec, data []byte) (int64, error) {
	tmp, err := os.MkdirTemp(filepath.Join(s.cfg.Dir, "tmp"), "unpack-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return 0, fmt.Errorf("typstpkg: %s is not a gzip archive: %w", sp, err)
	}
	tr := tar.NewReader(zr)
	var total int64
	for n := 0; ; n++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("typstpkg: %s: %w", sp, err)
		}
		if n >= maxEntries {
			return 0, fmt.Errorf("typstpkg: %s holds more than %d files", sp, maxEntries)
		}
		rel, ok := cleanEntry(h.Name)
		if !ok {
			return 0, fmt.Errorf("typstpkg: %s names %q, outside its folder", sp, h.Name)
		}
		if rel == "" {
			continue
		}
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return 0, err
			}
		case tar.TypeReg:
			total += h.Size
			if h.Size < 0 || total > s.cfg.MaxUnpacked {
				return 0, fault.New(413, "typst_package_too_large", fmt.Sprintf("The package is over %d MB unpacked", s.cfg.MaxUnpacked>>20))
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return 0, err
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				return 0, err
			}
			_, err = io.Copy(f, io.LimitReader(tr, h.Size))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return 0, err
			}
		default:
			// Links, devices and the rest are never written: a link could
			// point the compile outside the package.
		}
	}
	final := s.unpackedPath(sp)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return 0, err
	}
	_ = os.RemoveAll(final)
	return total, os.Rename(tmp, final)
}

// cleanEntry is an archive entry's path inside the package ("src/lib.typ";
// "" for the top folder itself), or false when it is absolute, climbs
// with "..", or holds a backslash or NUL.
func cleanEntry(name string) (string, bool) {
	if strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") {
		return "", false
	}
	var parts []string
	for _, seg := range strings.Split(name, "/") {
		switch seg {
		case "", ".":
		case "..":
			return "", false
		default:
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, "/"), true
}

// depsIn are the package versions a mirrored package's source imports.
func depsIn(dir string) []Spec {
	var out []Spec
	seen := map[Spec]bool{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".typ") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, sp := range SpecsIn(string(data)) {
			if sp.Namespace == Namespace && !seen[sp] {
				seen[sp] = true
				out = append(out, sp)
			}
		}
		return nil
	})
	return out
}

// writeAtomic writes a file through a temporary one in the mirror's tmp
// folder, so a reader never sees half of it.
func writeAtomic(dir, dst string, data []byte) error {
	f, err := os.CreateTemp(filepath.Join(dir, "tmp"), "write-")
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}
