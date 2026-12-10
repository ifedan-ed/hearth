package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Earlier builds' files, kept for pages that are still open.
//
// A page opened before a deploy goes on asking for the files of the build
// it came from: every screen and many of their parts are chunks fetched on
// first use, named after their contents. The binary holds only its own
// build's, so until 2026-12-08 such a request was a 404 after every
// deploy and the page failed where it stood (replying to a mail two
// minutes after a deploy: "Importing a module script failed").
//
// Keep copies this build's files under assets/ into a folder on disk
// (WEB_ASSETS_DIR) at start and once a day after, and the handler serves
// from that folder whatever its own build lacks. A name there never means
// two contents: Vite names a file after its contents, and the folders
// copied beside them carry their version or checksum (vite.config.ts).
// The page itself is never taken from the folder, so a deploy still shows
// at once.
//
// Several instances share the folder (one volume): during a rollout a
// page from the new build is then served its files by an instance still
// on the old build too, and the other way round. Copies are written
// beside their place and renamed into it, so two instances writing the
// same file leave one whole file.

// Keep says where earlier builds' files are kept and for how long.
type Keep struct {
	// Dir is the folder (WEB_ASSETS_DIR), which exists and is writable.
	Dir string
	// MaxAge is how long a file no running build has is kept, counted
	// from the last day a running build had it.
	MaxAge time.Duration
	// MaxBytes bounds the folder: past it the files no longer in this
	// build go, oldest first. This build's own are never removed.
	MaxBytes int64
}

// KeepEvery is how often a running server marks its build's files as in
// use and removes what is past its time (app.Handler's caller runs it).
const KeepEvery = 24 * time.Hour

// partial is how a copy under way is named; one left by a server that was
// killed is removed once it is partialAge old.
const (
	partial    = ".part-"
	partialAge = time.Hour
)

// Sync copies files' assets/ into the folder, marks them as in use at
// now, removes what MaxAge and MaxBytes say, and returns the folder to
// serve from. files is the build being served (Built(), or WEB_DIR's).
func (k Keep) Sync(files fs.FS, now time.Time) (fs.FS, error) {
	root, err := os.OpenRoot(k.Dir)
	if err != nil {
		return nil, fmt.Errorf("web: the kept assets' folder: %w", err)
	}
	defer root.Close()
	current := map[string]bool{}
	err = fs.WalkDir(files, "assets", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(name, "assets/")
		current[rel] = true
		info, err := d.Info()
		if err != nil {
			return err
		}
		if have, err := root.Stat(rel); err != nil || have.Size() != info.Size() || !have.Mode().IsRegular() {
			if err := k.copy(root, files, name, rel); err != nil {
				return err
			}
		}
		return root.Chtimes(rel, now, now)
	})
	// A build with no assets/ at all (the tests' stand-in pages) keeps none.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("web: keeping this build's assets in %s: %w", k.Dir, err)
	}
	if err := k.prune(root, current, now); err != nil {
		return nil, fmt.Errorf("web: removing old assets from %s: %w", k.Dir, err)
	}
	// The folder as a file system that cannot be left through a link or
	// "..": what is served from it is only ever what Sync wrote there.
	serve, err := os.OpenRoot(k.Dir)
	if err != nil {
		return nil, err
	}
	return serve.FS(), nil
}

// copy writes files' name to rel in the folder: to a name of its own
// first, then renamed, so no reader (this server or another sharing the
// folder) ever sees half a file.
func (k Keep) copy(root *os.Root, files fs.FS, name, rel string) error {
	src, err := files.Open(name)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return err
	}
	// The process and the time: two servers copying the same file at once
	// write two partial files and the later rename wins, whole either way.
	tmp := filepath.Join(filepath.Dir(rel), fmt.Sprintf("%s%d-%d-%s", partial, os.Getpid(), time.Now().UnixNano(), filepath.Base(rel)))
	dst, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// prune removes the files no longer in this build that were last in use
// more than MaxAge ago, then, while the folder is over MaxBytes, the
// oldest of the rest; partial copies left behind; and folders left empty.
func (k Keep) prune(root *os.Root, current map[string]bool, now time.Time) error {
	type old struct {
		name string
		size int64
		at   time.Time
	}
	var olds []old
	var total int64
	var dirs []string
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			// Removed meanwhile by another server sharing the folder.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if name != "." {
				dirs = append(dirs, name)
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		switch {
		case strings.HasPrefix(d.Name(), partial):
			if now.Sub(info.ModTime()) > partialAge {
				return remove(root, name)
			}
		case current[name]:
			total += info.Size()
		case now.Sub(info.ModTime()) > k.MaxAge:
			return remove(root, name)
		default:
			total += info.Size()
			olds = append(olds, old{name, info.Size(), info.ModTime()})
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Slice(olds, func(i, j int) bool { return olds[i].at.Before(olds[j].at) })
	for _, o := range olds {
		if total <= k.MaxBytes {
			break
		}
		if err := remove(root, o.name); err != nil {
			return err
		}
		total -= o.size
	}
	// Deepest first; a folder that still holds something stays (the
	// removal fails, which is the check).
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		_ = root.Remove(d)
	}
	return nil
}

// remove deletes one file; gone already (another server's prune) is done.
func remove(root *os.Root, name string) error {
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// buildID names a build of the web app: a checksum of its page and of
// Vite's manifest, which between them name every file of the build, so it
// changes exactly when the app's code does. The page carries it and every
// API answer does (BuildHeader): a page that reads another build's id
// knows a newer app is there (web/src/lib/stale.ts).
func buildID(files fs.FS, index []byte) string {
	h := sha256.New()
	h.Write(index)
	if manifest, err := fs.ReadFile(files, ".vite/manifest.json"); err == nil {
		h.Write(manifest)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// RetiredWorkers are the addresses of service workers that another
// product at this address registered in people's browsers before Hearth
// took its place (Nextcloud's preview worker, with or without index.php
// in front). A browser asks for its worker's script again at every load;
// answered with the app's page (not a script) the update fails, so the
// old worker stays for good. On 2026-12-08 an iPhone was still asking,
// two days after the move.
var RetiredWorkers = []string{
	"/index.php/apps/files/preview-service-worker.js",
	"/apps/files/preview-service-worker.js",
}

// retiredWorker is a worker that takes the old one's place at once,
// deletes every cache it kept and removes its own registration: after
// one load of any page the browser has no worker for this site.
const retiredWorker = `self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (e) => e.waitUntil((async () => {
  for (const k of await caches.keys()) await caches.delete(k)
  await self.registration.unregister()
})()))
`

// ServeRetiredWorker answers one of RetiredWorkers. The old worker was
// registered for the whole site from a script in a folder, which a
// browser accepts only with Service-Worker-Allowed; the update is held
// to the same rule.
func ServeRetiredWorker(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Service-Worker-Allowed", "/")
	_, _ = io.WriteString(w, retiredWorker)
}
