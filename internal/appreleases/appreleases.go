// Package appreleases serves Hearth's own native app builds from a folder
// a release script on the host fills (APP_RELEASES_DIR, mounted read-only).
// Hearth only reads it: the script writes the builds, index.json and the
// in-app updater's signed manifests, and the signing key never reaches
// this server (docs/decisions.md, "Hearth serves its own app builds").
//
// The folder's contract, shared with the release script and the apps'
// updaters:
//
//	index.json                    every release of both apps, newest first
//	update-<platform>.json        Hearth's updater manifest, exact bytes
//	update-<platform>.json.sig    its Ed25519 signature, base64, one line
//	android/..., ios/...          the builds index.json names, each under
//	windows/..., macos/...        its platform's folder
//	linux/...
//
// The manifests are passed on byte for byte and never parsed: the apps
// check the signature over exactly those bytes. A build is handed out only
// by a path index.json lists, opened through os.Root, so neither a path
// with ".." nor a link out of the folder reaches anything else.
package appreleases

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// Platforms are the platforms a release is built for, as index.json and
// the manifests' names spell them: the phones, and the desktop app's
// three systems.
const (
	Android = "android"
	IOS     = "ios"
	Windows = "windows"
	MacOS   = "macos"
	Linux   = "linux"
)

// platforms is every platform the folder may hold, true for a desktop
// one. A desktop app updates through its sync service, which holds a
// sync device's token and no session, so those platforms' manifests and
// builds are also open to that token (Desktop, DesktopFile).
var platforms = map[string]bool{Android: false, IOS: false, Windows: true, MacOS: true, Linux: true}

// Known is a platform the folder may hold.
func Known(platform string) bool {
	_, ok := platforms[platform]
	return ok
}

// Desktop is one of the desktop app's platforms.
func Desktop(platform string) bool { return platforms[platform] }

// DesktopFile is a safe path inside a desktop platform's folder (the
// only kind of file a sync token may download). Whether the index lists
// it is still Find's question.
func DesktopFile(file string) bool {
	platform, rest, ok := strings.Cut(file, "/")
	return ok && rest != "" && Desktop(platform) && SafePath(file)
}

// Apps are the native apps the folder holds: Hearth, and Hearth Talk (an
// app of its own, docs/plans in hearth-native). An entry of index.json
// with no app is Hearth's: the folder held only Hearth before Talk, and
// those entries stay as they were written. Only Hearth has an in-app
// updater, so the update-<platform>.json manifests are Hearth's alone and
// a Talk build can never be offered to Hearth as an update.
const (
	AppHearth = "hearth"
	AppTalk   = "talk"
)

// appTitles are the names iOS's installer shows while it installs.
var appTitles = map[string]string{AppHearth: "Hearth", AppTalk: "Hearth Talk"}

// Title is the name of an app as people see it ("Hearth", "Hearth Talk").
func Title(app string) string { return appTitles[app] }

// Release is one build in index.json.
type Release struct {
	App      string    `json:"app" enum:"hearth,talk" doc:"Which app: Hearth or Hearth Talk (an entry written without it is Hearth's)"`
	Platform string    `json:"platform" enum:"android,ios,windows,macos,linux"`
	Version  string    `json:"version" doc:"The version people see, e.g. 1.3.0"`
	Build    int       `json:"build" doc:"The build number, rising with every release of a platform"`
	Commit   string    `json:"commit" doc:"The apps' commit it was built from (short)"`
	Date     time.Time `json:"date"`
	File     string    `json:"file" doc:"Its path in the releases folder, e.g. android/hearth-1.3.0-9.apk; the download's {path}"`
	SHA256   string    `json:"sha256" doc:"The file's SHA-256, hex"`
	Size     int64     `json:"size" doc:"The file's size in bytes"`
	Signer   string    `json:"signer,omitempty" doc:"The signing certificate's SHA-256, colon hex"`
	BundleID string    `json:"bundleId,omitempty" doc:"The bundle identifier (iOS) or package (Android)"`
}

// ErrNone is a platform with no manifest, or a file index.json does not
// list: the API answers 404 for either.
var ErrNone = errors.New("appreleases: no such release")

// Store reads one releases folder. It is safe for concurrent use; the
// index is parsed again only when the file changes (the script replaces it
// by a rename), so a request costs one stat.
type Store struct {
	dir string

	mu   sync.Mutex
	seen fs.FileInfo // the index.json last parsed; nil: none yet
	list []Release
	// dropped counts entries of that index left out as invalid.
	dropped int
}

// New is the store over dir; "" is a Hearth with no releases folder, which
// lists nothing and has no manifest.
func New(dir string) *Store { return &Store{dir: dir} }

// Releases is index.json's valid releases, in its order (newest first). A
// folder or index that is missing is no releases, not an error; one that
// cannot be read or is not the contract's schema is an error.
func (s *Store) Releases() ([]Release, error) {
	if s.dir == "" {
		return nil, nil
	}
	fi, err := os.Stat(path.Join(s.dir, "index.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen != nil && os.SameFile(s.seen, fi) && s.seen.ModTime().Equal(fi.ModTime()) && s.seen.Size() == fi.Size() {
		return s.list, nil
	}
	raw, err := os.ReadFile(path.Join(s.dir, "index.json"))
	if err != nil {
		return nil, err
	}
	list, dropped, err := ParseIndex(raw)
	if err != nil {
		return nil, err
	}
	s.seen, s.list, s.dropped = fi, list, dropped
	return list, nil
}

// Dropped is how many entries of the last index read were left out as
// invalid (for a log line; the rest are served).
func (s *Store) Dropped() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// ParseIndex reads index.json: schema 1 and a list of releases. Entries
// that break the contract (an unknown platform, a path outside the
// platform's folder, a bad hash) are left out and counted, so one bad
// line never hides the good builds.
func ParseIndex(raw []byte) ([]Release, int, error) {
	var doc struct {
		Schema   int       `json:"schema"`
		Releases []Release `json:"releases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, fmt.Errorf("appreleases: index.json: %w", err)
	}
	if doc.Schema != 1 {
		return nil, 0, fmt.Errorf("appreleases: index.json: schema %d, want 1", doc.Schema)
	}
	out := make([]Release, 0, len(doc.Releases))
	dropped := 0
	for _, r := range doc.Releases {
		if r.App == "" {
			r.App = AppHearth // written before Talk had builds of its own
		}
		if valid(r) {
			out = append(out, r)
		} else {
			dropped++
		}
	}
	return out, dropped, nil
}

// valid is one entry within the contract.
func valid(r Release) bool {
	if _, ok := appTitles[r.App]; !ok {
		return false
	}
	if !Known(r.Platform) {
		return false
	}
	if !SafePath(r.File) || !strings.HasPrefix(r.File, r.Platform+"/") {
		return false
	}
	if r.Platform == IOS && r.BundleID == "" {
		return false // the install manifest needs it
	}
	sum, err := hex.DecodeString(r.SHA256)
	return err == nil && len(sum) == 32 && r.Size > 0 && r.Build > 0 && r.Version != ""
}

// SafePath is a relative, clean, forward-slash path with no ".." part:
// the only kind index.json may name. (os.Root refuses escapes again when
// the file is opened; this keeps a bad index from being listed at all.)
func SafePath(p string) bool {
	return p != "" && !strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "\\\x00") &&
		path.Clean(p) == p && p != "." && !strings.HasPrefix(p, "../") && p != ".."
}

// Find is the release index.json lists at file; ErrNone when it lists
// none (any other path, a traversal included, is never looked up on disk).
func (s *Store) Find(file string) (Release, error) {
	list, err := s.Releases()
	if err != nil {
		return Release{}, err
	}
	for _, r := range list {
		if r.File == file {
			return r, nil
		}
	}
	return Release{}, ErrNone
}

// FindHash is the release whose file has this SHA-256 (an install
// token's binding); ErrNone when none has.
func (s *Store) FindHash(sum []byte) (Release, error) {
	list, err := s.Releases()
	if err != nil {
		return Release{}, err
	}
	for _, r := range list {
		if h, _ := hex.DecodeString(r.SHA256); bytes.Equal(h, sum) {
			return r, nil
		}
	}
	return Release{}, ErrNone
}

// Latest is an app's newest release for a platform in index.json (its
// first); ErrNone when it has none. Each app numbers its builds on its
// own, so the app is always part of the question.
func (s *Store) Latest(app, platform string) (Release, error) {
	return s.pick(app, platform, 0)
}

// Build is an app's release for a platform with this build number; 0 is
// the latest.
func (s *Store) Build(app, platform string, build int) (Release, error) {
	return s.pick(app, platform, build)
}

func (s *Store) pick(app, platform string, build int) (Release, error) {
	list, err := s.Releases()
	if err != nil {
		return Release{}, err
	}
	for _, r := range list {
		if r.App == app && r.Platform == platform && (build == 0 || r.Build == build) {
			return r, nil
		}
	}
	return Release{}, ErrNone
}

// Open opens a release's file inside the folder. The file's size must be
// the index's: a build still being copied in is not handed out.
func (s *Store) Open(r Release) (*os.File, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(r.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNone
	}
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != r.Size {
		f.Close()
		if err == nil {
			err = fmt.Errorf("appreleases: %s is not the indexed file (size %d, want %d)", r.File, fi.Size(), r.Size)
		}
		return nil, err
	}
	return f, nil
}

// Manifest is a platform's updater manifest (Hearth's: Talk has no
// in-app updater) and its signature: the
// manifest's exact bytes, and the signature as the file has it (base64 of
// 64 bytes) with its line end taken off. ErrNone when the platform has no
// manifest; an error when the signature is missing or not 64 bytes, since
// an app would refuse it anyway.
func (s *Store) Manifest(platform string) (manifest []byte, signature string, err error) {
	if !Known(platform) || s.dir == "" {
		return nil, "", ErrNone
	}
	name := "update-" + platform + ".json"
	manifest, err = os.ReadFile(path.Join(s.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", ErrNone
	}
	if err != nil {
		return nil, "", err
	}
	sig, err := os.ReadFile(path.Join(s.dir, name+".sig"))
	if err != nil {
		return nil, "", fmt.Errorf("appreleases: %s.sig: %w", name, err)
	}
	signature = strings.TrimSpace(string(sig))
	if b, err := base64.StdEncoding.DecodeString(signature); err != nil || len(b) != 64 {
		return nil, "", fmt.Errorf("appreleases: %s.sig is not a base64 Ed25519 signature", name)
	}
	return manifest, signature, nil
}

// ContentType is what a build is served as: Android's installer wants
// its own type for an APK; an IPA, and a desktop build, is plain bytes.
func ContentType(file string) string {
	if strings.HasSuffix(file, ".apk") {
		return "application/vnd.android.package-archive"
	}
	return "application/octet-stream"
}
