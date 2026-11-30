// Package fidelity is the PDF editing fidelity harness's toolkit: the
// corpus of public PDFs, two independent renderers (PDFium in process,
// poppler in a container), an independent structural reader (qpdf through
// pikepdf, in the same container), the comparison of a file before and
// after an operation, and the report.
//
// The guarantee it checks (docs/decisions.md, "PDF editing fidelity"): an
// edit changes what it was asked to change and nothing else. Everything
// outside the operation's own region stays pixel-identical; untouched
// pages keep their content streams byte for byte; fonts are neither
// substituted nor re-subset behind the person's back; links, bookmarks,
// tags, layers, attachments, metadata and existing signatures survive.
//
// The operations themselves live in internal/pdfops (fidelity_test.go),
// so the harness drives exactly the engine steps Hearth sends. Nothing
// here grades the engine with the engine: renders come from PDFium and
// poppler, structure from qpdf, never from PdfCraft.
package fidelity

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Entry is one corpus file: where it comes from, under what licence, and
// what it exercises. A file is either committed (testdata/, small and
// with a licence that allows it) or downloaded by its pinned URL and
// checked against its digest.
type Entry struct {
	Name string `json:"name"`
	// URL pins the exact bytes (a commit, a dated release); "" for a
	// committed file.
	URL    string `json:"url,omitempty"`
	SHA256 string `json:"sha256"`
	// Source and Licence say where the file is from and why Hearth may use
	// it.
	Source  string `json:"source"`
	Licence string `json:"licence"`
	// Features are what the file exercises (forms, rtl, cjk, type3, ...).
	Features []string `json:"features"`
	// Password opens an encrypted file ("" none).
	Password string `json:"password,omitempty"`
	// Quick files are the small subset the ordinary test run uses.
	Quick bool `json:"quick,omitempty"`
}

// Has says whether the file exercises feature f.
func (e Entry) Has(f string) bool {
	for _, x := range e.Features {
		if x == f {
			return true
		}
	}
	return false
}

//go:embed corpus.json
var corpusJSON []byte

// Corpus is the whole list (corpus.json).
func Corpus() ([]Entry, error) {
	var c []Entry
	if err := json.Unmarshal(corpusJSON, &c); err != nil {
		return nil, fmt.Errorf("fidelity: corpus.json: %w", err)
	}
	return c, nil
}

// maxDownload bounds one corpus download: the list holds nothing larger.
const maxDownload = 64 << 20

// Fetch makes sure every entry is in dir with the right digest: committed
// files are copied from testdata, the others downloaded once by their
// pinned URL. A file whose digest does not match is never used (each
// download is treated as untrusted until its digest says otherwise).
func Fetch(ctx context.Context, dir, testdata string, entries []Entry) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	for _, e := range entries {
		dst := filepath.Join(dir, e.Name)
		if ok, _ := hasDigest(dst, e.SHA256); ok {
			continue
		}
		var err error
		if e.URL == "" {
			err = copyFile(filepath.Join(testdata, e.Name), dst)
		} else {
			err = download(ctx, client, e.URL, dst)
		}
		if err != nil {
			return fmt.Errorf("fidelity: %s: %w", e.Name, err)
		}
		if ok, got := hasDigest(dst, e.SHA256); !ok {
			_ = os.Remove(dst)
			return fmt.Errorf("fidelity: %s: digest %s, want %s", e.Name, got, e.SHA256)
		}
	}
	return nil
}

// Local copies a local PDF (a person's own file, for a check) into dir as
// a corpus entry of its own: run like the others, never committed, never
// downloaded, its source named only as local.
func Local(dir, path string) (Entry, error) {
	name := "local-" + filepath.Base(path)
	if err := copyFile(path, filepath.Join(dir, name)); err != nil {
		return Entry{}, fmt.Errorf("fidelity: %s: %w", path, err)
	}
	_, sum := hasDigest(filepath.Join(dir, name), "")
	return Entry{Name: name, SHA256: sum, Source: "a local file", Licence: "not distributed", Features: []string{"local"}}, nil
}

func hasDigest(path, want string) (bool, string) {
	f, err := os.Open(path)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, ""
	}
	got := hex.EncodeToString(h.Sum(nil))
	return got == want, got
}

func download(ctx context.Context, client *http.Client, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "pdf-fidelity-harness")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, res.Status)
	}
	return writeFile(dst, io.LimitReader(res.Body, maxDownload+1))
}

func copyFile(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFile(dst, f)
}

// writeFile writes r to dst through a temporary name, so a broken
// transfer never leaves a file that looks complete.
func writeFile(dst string, r io.Reader) error {
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxDownload {
		err = fmt.Errorf("larger than %d bytes", maxDownload)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
