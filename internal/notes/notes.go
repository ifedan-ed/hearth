// Package notes is Hearth's Notes, as OneNote has them: notebooks, then
// sections, then pages; a page holds typed text, pictures and files,
// stylus ink and a freeform sketch; a page can be filed in several
// sections and links to other pages, which show their backlinks.
//
// Notes keeps no content of its own. Every page is a Markdown file in its
// owner's Files, at /Notebooks/<notebook>/<section>/<page>.md, with the
// pictures, ink, sketches and attachments in the notebook's _resources
// folder beside it (as Joplin keeps notes), so the desktop and phone
// sync apps sync them and any editor opens them. Every read and write
// goes through internal/files as the person asking, so its permissions,
// versions, trash, quota, virus scan, locks and activity apply unchanged,
// and sharing a notebook is sharing its folder. What a file tree cannot
// hold sits in the index (migration 25): words for search, links for
// backlinks, extra placements, colours, and the co-editing state.
//
// The index follows the files: listing a section reconciles it with the
// folder, and an observer on home storages reindexes a page whenever its
// file changes, whoever changed it (the web app, WebDAV, a sync client).
// A page changed outside the editor resets its co-editing state, so the
// file always wins.
package notes

import (
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"hearth/internal/db/store"
	"hearth/internal/events"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/linkfetch"
)

// Root is the folder, in each person's Files, that holds their notebooks.
// Not "Notes": other notes apps keep their own (flat) notes in a folder
// of that name, which Notes imports from (ImportFolder) and leaves alone.
const Root = files.NotesRoot

// Holds says whether an entry of a storage is in the Notes area: a
// person's notebooks folder itself or anything under it (notebooks,
// sections, pages, and the pictures and files pasted into pages, which
// sit beside them in _resources). It is the place, not the kind: a
// notebook shared with someone lies in its owner's storage and is in
// the area for both. What the Copilot leaves alone while a person keeps
// it out of their notes (internal/copilot, keepOut).
func Holds(storageKey, inner string) bool {
	return strings.HasPrefix(storageKey, "home:") && (inner == Root || strings.HasPrefix(inner, Root+"/"))
}

// The refusals Notes gives besides the files system's own.
var (
	ErrNotFound    = fault.NotFound
	ErrNotNotebook = fault.Invalid("not_notebook", "That is not a notebook")
	ErrNotSection  = fault.Invalid("not_section", "That is not a section")
	ErrReadOnly    = fault.New(403, "read_only", "You can only read this page")
	ErrChanged     = fault.Conflict("changed", "The page was changed elsewhere; it has been reloaded")
	// ErrNotExact: the save could not write the change exactly
	// (doc.ErrNotExact); nothing was written.
	ErrNotExact = fault.New(422, "not_exact", "This change could not be saved exactly, so the page was left as it was. Undo it and try another way.")
	ErrBadName  = fault.Invalid("bad_name", "Give it a name without / or \\")
	ErrTooLarge = fault.New(413, "too_large", "Too large")
)

// Service is Notes.
type Service struct {
	pool  *pgxpool.Pool
	files *files.Service
	hub   *events.Hub
	kv    valkey.Client
	log   *slog.Logger
	// web fetches clipped pages' pictures (netguard keeps it off private
	// addresses unless the tests allow them).
	web *http.Client
	// links fetches a page a person named (Save a web page).
	links *linkfetch.Fetcher
	// cache keeps page files parsed by etag (cache.go).
	cache *fileCache
}

// Deps is what Notes is built on.
type Deps struct {
	Pool  *pgxpool.Pool
	Files *files.Service
	Hub   *events.Hub
	KV    valkey.Client
	Log   *slog.Logger
	// ClipAllowPrivate lets the clipper fetch pictures, and Save a web page
	// its page, from private and loopback addresses (tests on one machine
	// only).
	ClipAllowPrivate bool
}

// New makes the service and hooks it into the files system, so a page
// changed through any door is reindexed and the default folder is kept
// whichever door asks to delete or rename it (keeps).
func New(d Deps) *Service {
	s := &Service{pool: d.Pool, files: d.Files, hub: d.Hub, kv: d.KV, log: d.Log, web: clipClient(d.ClipAllowPrivate), links: linkfetch.New(d.ClipAllowPrivate), cache: newFileCache(cacheBudget)}
	if d.Files != nil {
		d.Files.SetHooks("home", nil, observer{s}, nil)
		d.Files.AddKeeper(Root, s.keeps)
	}
	return s
}

func (s *Service) q() *store.Queries { return store.New(s.pool) }

// NoteRef names a notebook or section.
type NoteRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// place is where a page's file is, in storage terms: which notebook and
// section folder (by name) of which storage. sub is the subpage folders
// between the section and the file ("Asthma" for
// Protocols/Asthma/Acute attack.md), empty for a page at the section's top.
type place struct {
	key      string
	notebook string
	section  string
	sub      string
	file     string // the .md file's name
}

// storagePlace reads a storage path ("Notebooks/Work/Meetings/Standup.md",
// or deeper for a subpage) as a page's place; ok is false for anything
// that is not a page.
func storagePlace(key, p string) (place, bool) {
	parts := strings.Split(p, "/")
	if len(parts) < 4 || parts[0] != Root || !strings.HasPrefix(key, "home:") {
		return place{}, false
	}
	last := parts[len(parts)-1]
	if !strings.HasSuffix(strings.ToLower(last), ".md") {
		return place{}, false
	}
	for _, part := range parts[1:] {
		if part == "" || strings.HasPrefix(part, ".") {
			return place{}, false
		}
	}
	if parts[2] == resourceDir {
		return place{}, false
	}
	return place{key: key, notebook: parts[1], section: parts[2], sub: strings.Join(parts[3:len(parts)-1], "/"), file: last}, true
}

// kindOf says what a folder of the storage is: "notebook", "section" or "".
func kindOf(key, p string, isDir bool) string {
	if !isDir || !strings.HasPrefix(key, "home:") {
		return ""
	}
	parts := strings.Split(p, "/")
	switch {
	case len(parts) == 2 && parts[0] == Root && parts[1] != "":
		return "notebook"
	case len(parts) == 3 && parts[0] == Root && parts[2] != resourceDir && !strings.HasPrefix(parts[2], "."):
		return "section"
	}
	return ""
}

const resourceDir = "_resources"

// FolderKind is kindOf for other packages: what a folder entry is, by its
// storage and its path there ("notebook", "section" or ""). Sharing asks
// it to hold links to a notebook or a section to viewing (a visitor's
// page cannot edit notes, and an upload through it would be a loose
// file that Notes does not show).
func FolderKind(storageKey, p string, isDir bool) string { return kindOf(storageKey, p, isDir) }

// IsNotebook says whether a node, as its owner sees it, is a notebook: a
// folder of their own straight under /Notebooks (kindOf's rule). Shares
// use it to open a shared notebook in Notes from the bell.
func IsNotebook(n files.Node) bool {
	return n.IsDir && n.Mount == "" && !n.Foreign && kindOf("home:", strings.TrimPrefix(n.Path, "/"), true) == "notebook"
}

var badName = regexp.MustCompile(`[/\\\x00-\x1f]`)

// cleanName makes a page title, notebook or section name into a file
// name: no slashes or control characters, not empty, not too long.
func cleanName(name string) (string, error) {
	name = strings.TrimSpace(badName.ReplaceAllString(name, " "))
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "", ErrBadName
	}
	if r := []rune(name); len(r) > 120 {
		name = strings.TrimSpace(string(r[:120]))
	}
	// Files takes names of 250 bytes: room for " (2).md" after it.
	if len(name) > 240 {
		name = strings.TrimSpace(strings.ToValidUTF8(name[:240], ""))
	}
	return name, nil
}

// pageFileName is the file name for a page title.
func pageFileName(title string) string {
	n, err := cleanName(title)
	if err != nil {
		n = "Untitled page"
	}
	return n + ".md"
}

// titleOf is a page's title from its file name.
func titleOf(name string) string {
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext)
}

// freePath finds a name in dir that is not taken: "name.md", then
// "name (2).md"... taken reports whether a name is in use.
func freePath(dir, name string, taken func(string) bool) string {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	cand := name
	for i := 2; taken(strings.ToLower(cand)); i++ {
		cand = base + " (" + strconv.Itoa(i) + ")" + ext
	}
	return path.Join(dir, cand)
}
