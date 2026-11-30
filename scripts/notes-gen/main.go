// Command notes-gen makes notebooks for Notes' tests (package gen says
// what is in them), the same bytes every time for the same seed and
// preset:
//
//	go run ./scripts/notes-gen hash  -preset standard -seed 1
//	go run ./scripts/notes-gen files -preset all -seed 1 -out DIR
//	go run ./scripts/notes-gen load  -preset long -seed 1 -url http://localhost:18980 -user nina < password
//
// hash prints the world's digest (two runs agree; so does a later run of
// the same generator Version). files writes the page files and resources
// under DIR/Notebooks, as they would sit in a person's Files, and
// DIR/notes-gen.json: the Spec, the Version, the hash, and every page's
// id, order, placements, level and traits, which are not all in the
// files today (order, placements and colours live in Notes' database).
// load puts the world into a running Hearth through its API as the
// person named, the password read from standard input, and prints where
// each notebook and section went (JSON); it refuses any address but
// localhost, because generated notebooks go into test servers only.
//
// The preset's numbers can be changed: -long 50,300,5000 (pages of that
// many blocks), -pages 10000 and -sections 6 (the big notebook); -salt
// changes the pages' ids only (Hearth's page ids are unique per server).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hearth/scripts/copilot-eval/load"
	"hearth/scripts/notes-gen/gen"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	preset := fs.String("preset", "standard", "standard, long, big or all")
	seed := fs.Int64("seed", 1, "the seed: the same seed makes the same notebooks")
	long := fs.String("long", "", "block counts of the long pages, comma-separated (overrides the preset's)")
	pages := fs.Int("pages", -1, "pages in the big notebook (overrides the preset's; 0 for none)")
	sections := fs.Int("sections", -1, "sections in the big notebook (overrides the preset's)")
	out := fs.String("out", "", "files: the folder to write into (must be empty or new)")
	base := fs.String("url", "", "load: the Hearth under test, http://localhost:PORT")
	user := fs.String("user", "", "load: the person who will own the notebooks")
	parallel := fs.Int("parallel", 8, "load: file writes at once")
	salt := fs.String("salt", "", "changes the pages' ids only (one per account when a world goes into several accounts of one server)")
	_ = fs.Parse(os.Args[2:])

	spec, ok := gen.Presets[*preset]
	if !ok {
		fail("no preset %q", *preset)
	}
	spec.Seed, spec.IDSalt = *seed, *salt
	if *long != "" {
		spec.LongBlocks = nil
		for _, f := range strings.Split(*long, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil || n < 1 {
				fail("-long: %q is not a block count", f)
			}
			spec.LongBlocks = append(spec.LongBlocks, n)
		}
	}
	if *pages >= 0 {
		spec.BigPages = *pages
	}
	if *sections > 0 {
		spec.BigSections = *sections
	}
	if spec.BigPages > 0 && spec.BigSections == 0 {
		spec.BigSections = 1
	}

	w := gen.Generate(spec)
	switch cmd {
	case "hash":
		n, r := w.Count()
		fmt.Printf("%s  (%d pages, %d resources, generator version %d)\n", w.Hash(), n, r, w.Version)
	case "files":
		if *out == "" {
			fail("files: give -out")
		}
		if err := writeFiles(w, *out); err != nil {
			fail("%v", err)
		}
	case "load":
		u, err := url.Parse(*base)
		if err != nil || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
			fail("load: %q is not localhost; generated notebooks go into test servers only", *base)
		}
		if *user == "" {
			fail("load: give -user")
		}
		pw, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && pw == "" {
			fail("load: the password is read from standard input")
		}
		c, err := load.SignIn(strings.TrimRight(*base, "/"), *user, strings.TrimRight(pw, "\r\n"))
		if err != nil {
			fail("%v", err)
		}
		t0 := time.Now()
		got, err := gen.Apply(context.Background(), w, httpTarget{c}, *parallel)
		if err != nil {
			fail("%v", err)
		}
		n, r := w.Count()
		fmt.Fprintf(os.Stderr, "notes-gen: %d pages and %d resources loaded in %v (world %s)\n", n, r, time.Since(t0).Round(time.Millisecond), w.Hash()[:12])
		_ = json.NewEncoder(os.Stdout).Encode(got)
	default:
		usage()
	}
}

// writeFiles writes the world as files under dir, and its manifest.
func writeFiles(w gen.World, dir string) error {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	put := func(p string, data []byte) error {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		return os.WriteFile(full, data, 0o644)
	}
	for _, nb := range w.Notebooks {
		for _, r := range nb.Resources {
			if err := put("Notebooks/"+nb.Name+"/_resources/"+r.Name, r.Data); err != nil {
				return err
			}
		}
		for _, s := range nb.Sections {
			if err := os.MkdirAll(filepath.Join(dir, "Notebooks", nb.Name, s.Name), 0o755); err != nil {
				return err
			}
			for _, p := range s.Pages {
				if err := put(strings.TrimPrefix(gen.PagePath(nb.Name, s.Name, p), "/"), p.Content); err != nil {
					return err
				}
			}
		}
	}
	manifest := struct {
		gen.World
		Hash string `json:"hash"`
		// Again says how to make exactly these files again.
		Again string `json:"again"`
	}{w, w.Hash(), fmt.Sprintf("go run ./scripts/notes-gen files -seed %d (with this spec) at generator version %d", w.Spec.Seed, w.Version)}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "notes-gen.json"), append(raw, '\n'), 0o644)
}

// httpTarget puts a world into a Hearth through its API, as the signed-in
// person.
type httpTarget struct{ c *load.Client }

func (h httpTarget) CreateNotebook(_ context.Context, name string) (int64, int64, error) {
	var nb struct {
		ID       int64 `json:"id"`
		Sections []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"sections"`
	}
	if err := h.c.JSON("POST", "/api/v1/notes/notebooks", map[string]string{"name": name}, &nb); err != nil {
		return 0, 0, err
	}
	if len(nb.Sections) == 0 {
		return 0, 0, fmt.Errorf("notebook %q came without its first section", name)
	}
	return nb.ID, nb.Sections[0].ID, nil
}

func (h httpTarget) CreateSection(_ context.Context, notebook int64, name string) (int64, error) {
	var s struct {
		ID int64 `json:"id"`
	}
	err := h.c.JSON("POST", fmt.Sprintf("/api/v1/notes/notebooks/%d/sections", notebook), map[string]string{"name": name}, &s)
	return s.ID, err
}

func (h httpTarget) SetColor(_ context.Context, kind string, id int64, color string) error {
	p := fmt.Sprintf("/api/v1/notes/sections/%d", id)
	if kind == "notebook" {
		p = fmt.Sprintf("/api/v1/notes/notebooks/%d", id)
	}
	return h.c.JSON("PATCH", p, map[string]string{"color": color}, nil)
}

func (h httpTarget) Mkdir(_ context.Context, p string) error {
	err := h.c.JSON("POST", "/api/v1/files/folder", map[string]string{"path": p}, nil)
	if e, ok := err.(*load.Error); ok && e.Status == 409 {
		return nil // already there
	}
	return err
}

func (h httpTarget) WriteFile(_ context.Context, p string, data []byte) error {
	_, err := h.c.Do("PUT", "/api/v1/files/content?overwrite=false&path="+url.QueryEscape(p), "application/octet-stream", bytes.NewReader(data))
	return err
}

// Order puts the pages in order one after the other (Notes writes each
// page's order key into its front matter).
func (h httpTarget) Order(_ context.Context, pages []string, _ []float64) error {
	prev := ""
	for _, id := range pages {
		if err := h.c.JSON("PATCH", "/api/v1/notes/pages/"+id, map[string]string{"after": prev}, nil); err != nil {
			return err
		}
		prev = id
	}
	return nil
}

func (h httpTarget) Place(_ context.Context, page string, section int64) error {
	return h.c.JSON("POST", "/api/v1/notes/pages/"+page+"/placements", map[string]int64{"sectionId": section}, nil)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: notes-gen hash|files|load [-preset standard|long|big|all] [-seed N] [-long 50,300,5000] [-pages N] [-sections N] [-out DIR] [-url URL -user NAME < password]")
	os.Exit(2)
}

func fail(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "notes-gen: "+f+"\n", a...)
	os.Exit(1)
}
