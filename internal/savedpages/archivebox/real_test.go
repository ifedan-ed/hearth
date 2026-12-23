package archivebox

import (
	"bytes"
	"flag"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"hearth/internal/savedpages"
)

// realArchive runs TestReal, which needs Docker and about 1 GB of image:
//
//	the test runner go-test WORKTREE ./internal/savedpages/archivebox -run Real -real-archivebox
//
// Run it for a new version of ArchiveBox before changing realImage.
var realArchive = flag.Bool("real-archivebox", false, "run against a real, empty ArchiveBox in a container")

const realImage = "archivebox/archivebox:0.9.72rc97"

// TestReal holds the client, and what the stand-in claims, to a real
// ArchiveBox of the version Hearth was written against: an empty one of
// this test's own, filled with made-up pages (testdata/seed.py).
func TestReal(t *testing.T) {
	if !*realArchive {
		t.Skip("-real-archivebox not given")
	}
	docker := func(in []byte, args ...string) string {
		t.Helper()
		cmd := exec.Command("docker", args...)
		cmd.Stdin = bytes.NewReader(in)
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		if err := cmd.Run(); err != nil {
			t.Fatalf("docker %s: %v\n%s", args[0], err, errs.String())
		}
		return strings.TrimSpace(out.String())
	}
	// A network with no way out: it asks nobody anything, and its start does
	// not wait on a machine whose traffic goes elsewhere.
	inside := "hearth-real-archivebox-" + uuid.NewString()[:8]
	docker(nil, "network", "create", "--internal", inside)
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", inside).Run() })
	box := docker(nil, "run", "-d", "--rm", "--network", inside, "--shm-size", "256m", "-e", "SEARCH_BACKEND_ENGINE=sonic",
		"-e", "BASE_URL=https://archive.example.org", "-e", "SERVER_SECURITY_MODE=auto", "-e", "PERMISSIONS=private", "-e", "PUBLIC_INDEX=False", realImage)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", box).Run() })
	server := "http://" + docker(nil, "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", box) + ":5797"
	for start := time.Now(); ; time.Sleep(time.Second) {
		res, err := http.Get(server + "/health/")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Since(start) > 5*time.Minute {
			said, _ := exec.Command("docker", "logs", "--tail", "60", box).CombinedOutput()
			t.Fatalf("ArchiveBox did not start (%v):\n%s", err, said)
		}
	}
	seed, err := os.ReadFile("testdata/seed.py")
	if err != nil {
		t.Fatal(err)
	}
	if out := docker(seed, "exec", "-i", "-u", "archivebox", "-w", "/data", box, "archivebox", "manage", "shell"); !strings.Contains(out, "SEEDED") {
		t.Fatalf("not filled: %s", out)
	}
	client := func(key string) *Client {
		c, err := Open("https://archive.example.org", server, strings.Repeat(key, 32), true)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*Client)
	}

	// The keys: one without an end, one that ends soon, one that has.
	c := client("a")
	h, err := c.Check(t.Context())
	if err != nil || !h.Files || h.Pages != 450 || !h.Key.Known || h.Key.At != nil || !strings.HasPrefix(h.Version, "0.9.") {
		t.Fatalf("check: %+v %v", h, err)
	}
	if h, err := client("b").Check(t.Context()); err != nil || h.Key.At == nil || time.Until(*h.Key.At) > 6*24*time.Hour {
		t.Fatalf("a key that ends: %+v %v", h, err)
	}
	if _, err := client("c").Check(t.Context()); code(err) != http.StatusUnauthorized {
		t.Fatalf("a key that has ended: %v", err)
	}

	// The whole list, newest first, through 300 pages of one instant.
	pages := walk(t, c)
	seen := map[uuid.UUID]bool{}
	var page uuid.UUID
	for i, p := range pages {
		seen[p.ID] = true
		if p.URL == "https://example.org/0" {
			page = p.ID
			if len(p.Tags) != 1 || p.Tags[0] != "long reads" || p.Title != "Page 0" || i != 0 {
				t.Fatalf("page %d: %+v", i, p)
			}
		}
		if i > 0 && p.SavedAt.Unix() > pages[i-1].SavedAt.Unix() {
			t.Fatalf("%s out of order", p.Title)
		}
	}
	if len(seen) != 450 || len(pages) != 450 {
		t.Fatalf("%d pages met, %d different", len(pages), len(seen))
	}
	if b, err := c.Find(t.Context(), "Page 44", "", 0); err != nil || b.Total != 11 {
		t.Fatalf("words: %+v %v", b, err)
	}
	if b, err := c.Find(t.Context(), "page", "long reads", 0); err != nil || b.Total != 1 || b.Pages[0].ID != page {
		t.Fatalf("words in a tag: %+v %v", b, err)
	}
	if l, err := c.Tags(t.Context()); err != nil || len(l) != 1 || l[0] != (savedpages.Tag{Name: "long reads", Pages: 1}) {
		t.Fatalf("tags: %+v %v", l, err)
	}
	if p, ok, err := c.ByAddress(t.Context(), "https://example.org/7"); err != nil || !ok || p.Title != "Page 7" {
		t.Fatalf("by address: %+v %v %v", p, ok, err)
	}

	// A page's copies, and its files with a session.
	_, cp, err := c.Page(t.Context(), page)
	if err != nil || cp.All == nil || cp.Page == nil || cp.PDF == nil || cp.Picture == nil || len(cp.Texts) != 1 || len(cp.Media) != 2 {
		t.Fatalf("copies: %+v %v", cp, err)
	}
	for path, want := range map[string]string{cp.Texts[0].HTML.Path: "<p>clean</p>", cp.All.Path: "every word", cp.Page.Path: "<html><p>saved</p></html>", cp.PDF.Path: "%PDF-1.4"} {
		s, err := c.Open(t.Context(), page, path, "")
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		b, _ := io.ReadAll(s.Body)
		s.Body.Close()
		if string(b) != want {
			t.Fatalf("%s: %q", path, b)
		}
	}
	s, err := c.Open(t.Context(), page, cp.Media[0].Path, "bytes=2-4")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(s.Body)
	s.Body.Close()
	if string(b) != "234" || s.Range != "bytes 2-4/10" {
		t.Fatalf("a range of %q: %q %q", cp.Media[0].Path, b, s.Range)
	}
	if _, _, err := c.Page(t.Context(), uuid.New()); code(err) != http.StatusNotFound {
		t.Fatalf("a page that is gone: %v", err)
	}
	if _, err := c.Inside(t.Context(), "Page 7"); err != nil {
		t.Fatalf("inside: %v", err)
	}

	// A new address arrives by itself, on top.
	const added = "https://example.org/new"
	if err := c.Add(t.Context(), added); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); ; time.Sleep(2 * time.Second) {
		p, ok, err := c.ByAddress(t.Context(), added)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if !p.Pending || walk(t, c)[0].URL != added {
				t.Fatalf("the new page: %+v", p)
			}
			break
		}
		if time.Since(start) > 90*time.Second {
			t.Fatal("the new address did not arrive")
		}
	}
}
