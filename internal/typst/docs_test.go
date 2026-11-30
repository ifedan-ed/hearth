package typst

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDocsExamples is the server's leg of the documentation suite
// (scripts/test-typst-docs.sh, docs/typst-v2.md step 1): every example of
// typst's documentation, compiled by Engine.Compile exactly as an export
// is (the jail, the bundled fonts, only the files the example uses copied
// in). It writes each PDF, or the diagnostics, to $TEST_TYPST_DOCS/server
// for the script to compare with typst's own output and the browser's.
// It fails only when the engine itself fails (not a document's errors):
// which examples must compile is the script's known list.
func TestDocsExamples(t *testing.T) {
	dir := os.Getenv("TEST_TYPST_DOCS")
	if dir == "" {
		t.Skip("TEST_TYPST_DOCS not set (scripts/test-typst-docs.sh)")
	}
	e := engine(t, func(c *Config) {
		c.Workers, c.Threads, c.Timeout = 4, 1, 60*time.Second
	})
	out := filepath.Join(dir, "server")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	names, _ := filepath.Glob(filepath.Join(dir, "cases", "*.typ"))
	sort.Strings(names)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, name := range names {
		id := strings.TrimSuffix(filepath.Base(name), ".typ")
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			src := docsFolder{main: name, files: filepath.Join(dir, "files")}
			res, err := e.Compile(context.Background(), src, "main.typ")
			if err != nil {
				if _, ok := err.(*CompileError); !ok && !strings.Contains(err.Error(), "typst_") {
					t.Errorf("%s: %v", id, err)
				}
				_ = os.WriteFile(filepath.Join(out, id+".err"), []byte(err.Error()), 0o644)
				return
			}
			_ = os.WriteFile(filepath.Join(out, id+".pdf"), res.PDF, 0o644)
			// The fonts chosen for the document (docfonts.go) give the
			// very PDF all of them give.
			whole, err := e.CompileWith(context.Background(), src, "main.typ", Options{Fonts: e.FontOrder()})
			if err != nil {
				t.Errorf("%s with all fonts: %v", id, err)
				return
			}
			if !bytes.Equal(Timeless(res.PDF), Timeless(whole.PDF)) {
				t.Errorf("%s: the chosen fonts (%d of %d) give another PDF than all of them", id, len(e.FontsForDocument(src.texts(t))), len(e.FontOrder()))
			}
		}()
	}
	wg.Wait()
}

// docsFolder is one example's folder: main.typ is the example, every other
// name one of the documentation's files (typst-dev-assets, flattened as
// the documentation's world finds them by name).
type docsFolder struct{ main, files string }

// texts is the example's own text (for the failure message).
func (d docsFolder) texts(t *testing.T) []string {
	b, err := os.ReadFile(d.main)
	if err != nil {
		t.Fatal(err)
	}
	return []string{string(b)}
}

func (d docsFolder) Open(_ context.Context, rel string) (io.ReadCloser, int64, error) {
	p := filepath.Join(d.files, filepath.FromSlash(rel))
	if rel == "main.typ" {
		p = d.main
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, fs.ErrNotExist
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		f.Close()
		return nil, 0, fs.ErrNotExist
	}
	return f, st.Size(), nil
}
