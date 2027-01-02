package typst

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/confined/jailtest"
	"hearth/internal/fault"
)

// engine is the typst named by TEST_TYPST (scripts/fetch-typst.sh) with
// the bundled fonts, at test limits; mut changes them.
func engine(t *testing.T, mut func(*Config)) *Engine {
	t.Helper()
	p := os.Getenv("TEST_TYPST")
	if p == "" {
		t.Skip("TEST_TYPST not set (scripts/fetch-typst.sh fetches typst/bin/typst)")
	}
	cfg := Config{Path: p, Fonts: os.Getenv("TEST_TYPST_FONTS"), Jail: jailtest.Program(t), Workers: 2, Wait: 5 * time.Second, Threads: 2,
		Timeout: 30 * time.Second, MemoryMB: 1024, MaxInput: 16 << 20, MaxFiles: 50, MaxOutput: 32 << 20, WorkDir: t.TempDir()}
	if mut != nil {
		mut(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// folder is a document's folder in memory, recording every file asked
// for, so a test can see what the engine tried to read.
type folder struct {
	mu    sync.Mutex
	files map[string]string
	asked []string
}

func (f *folder) Open(_ context.Context, rel string) (io.ReadCloser, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, rel)
	s, ok := f.files[rel]
	if !ok {
		return nil, 0, fs.ErrNotExist
	}
	return io.NopCloser(strings.NewReader(s)), int64(len(s)), nil
}

func compile(t *testing.T, e *Engine, files map[string]string) (*Result, error) {
	t.Helper()
	return e.Compile(context.Background(), &folder{files: files}, "main.typ")
}

// png1 is a small PNG.
var png1 = func() string {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 4)))
	return b.String()
}()

func TestCompilesWithIncludesPicturesAndBibliography(t *testing.T) {
	e := engine(t, nil)
	res, err := compile(t, e, map[string]string{
		"main.typ":         "#set text(font: \"Inter\")\n= Title\n#include \"parts/one.typ\"\n#image(\"img/dot.png\", width: 1cm)\n@knuth\n#bibliography(\"refs.bib\")\n",
		"parts/one.typ":    "Part one. #let pic = \"../img/dot.png\"\n#image(pic, width: 5mm)\n#pagebreak()\nPage two.",
		"img/dot.png":      png1,
		"refs.bib":         "@book{knuth, title={The TeXbook}, author={Knuth, Donald}, year={1984}}",
		"unused/big.png":   strings.Repeat("x", 1000),
		"notes/secret.txt": "not named anywhere",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 2 || !bytes.HasPrefix(res.PDF, []byte("%PDF-")) {
		t.Fatalf("pages %d, pdf %q", res.Pages, res.PDF[:8])
	}
	if res.Staged != 4 {
		t.Errorf("staged %d files, want the 4 the document uses", res.Staged)
	}
}

// A name built while the document runs is found by the retry.
func TestNamesBuiltAtRunTimeAreFetched(t *testing.T) {
	e := engine(t, nil)
	res, err := compile(t, e, map[string]string{
		"main.typ": "#for i in (1, 2) { image(\"p\" + str(i) + \".png\", width: 4mm) }",
		"p1.png":   png1, "p2.png": png1,
	})
	if err != nil || res.Staged != 3 {
		t.Fatalf("%v, staged %v", err, res)
	}
}

// Names with spaces and brackets, more of them than there are retries.
func TestNamesWithSpacesAndBrackets(t *testing.T) {
	e := engine(t, nil)
	files := map[string]string{"photo (1).png": png1, "main.typ": "#image(\"photo (\" + str(1) + \").png\", width: 4mm)\n"}
	for i := range 7 {
		name := fmt.Sprintf("Screenshot 2026-12-0%d at 10.15.png", i+1)
		files[name] = png1
		files["main.typ"] += fmt.Sprintf("#image(%q, width: 4mm)\n", name)
	}
	res, err := compile(t, e, files)
	if err != nil || res.Staged != 9 {
		t.Fatalf("%v, staged %+v", err, res)
	}
}

func TestErrorsComeBackAtTheirLine(t *testing.T) {
	e := engine(t, nil)
	_, err := compile(t, e, map[string]string{"main.typ": "Fine.\n\nHello #nosuchthing here\n"})
	var ce *CompileError
	if !errors.As(err, &ce) || len(ce.Diagnostics) != 1 {
		t.Fatalf("err = %v", err)
	}
	d := ce.Diagnostics[0]
	if d.File != "main.typ" || d.Line != 3 || d.Column != 8 || !strings.Contains(d.Message, "unknown variable") {
		t.Fatalf("diagnostic = %+v", d)
	}
	f, ok := fault.As(ce.Fault())
	if !ok || f.Status != 422 || !strings.Contains(f.Message, "line 3") {
		t.Fatalf("fault = %v", f)
	}
}

// The hostile suite: a document is someone else's code. It must not read
// outside its folder (here or anywhere on the machine), reach the
// network, or wear the server down; each refusal is clean and says why.

func TestHostileDocumentsCannotReadOutsideTheirFolder(t *testing.T) {
	e := engine(t, nil)
	secret := t.TempDir() + "/secret.txt"
	if err := os.WriteFile(secret, []byte("SECRET-OF-ANOTHER"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"parent":           `#read("../other/notes.txt")`,
		"deep parent":      `#read("../../../../../../../../etc/passwd")`,
		"absolute":         `#read("/etc/passwd")`,
		"absolute secret":  `#read("` + secret + `")`,
		"root climb":       `#read("/../../etc/hostname")`,
		"proc":             `#read("/proc/self/environ")`,
		"include parent":   `#include "../other/x.typ"`,
		"image absolute":   `#image("/etc/ssl/certs/ca-certificates.crt")`,
		"encoded":          `#read("%2e%2e/other/notes.txt")`,
		"backslash":        `#read("..\\other\\notes.txt")`,
		"nested include":   `#include "sub/a.typ"`,
		"bibliography out": `#bibliography("../../refs.bib")`,
		"data out":         `#csv("../../../x.csv")`,
		"dynamic climb":    `#read(".." + "/" + ".." + "/etc/passwd")`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			f := &folder{files: map[string]string{"main.typ": src, "sub/a.typ": `#read("../../../etc/passwd")`}}
			res, err := e.Compile(context.Background(), f, "main.typ")
			if err == nil && (bytes.Contains(res.PDF, []byte("root:")) || bytes.Contains(res.PDF, []byte("SECRET"))) {
				t.Fatal("the document read a file outside its folder")
			}
			var ce *CompileError
			if !errors.As(err, &ce) {
				t.Fatalf("want a compile error, got %v", err)
			}
			for _, a := range f.asked {
				if strings.HasPrefix(a, "/") || strings.Contains(a, "..") || strings.Contains(a, "\\") {
					t.Fatalf("Files was asked for %q", a)
				}
			}
		})
	}
}

// Any kind of file inside the folder is used (a program listing, data
// with an extension typst does not know), found from a string or built at
// run time; hidden files never are, even when they are there.
func TestAnyFileInsideTheFolderButHiddenOnes(t *testing.T) {
	e := engine(t, nil)
	f := &folder{files: map[string]string{
		"main.typ":     "#raw(read(\"code/main.py\"), lang: \"python\")\n#let n = \"data\" + \".dat\"\n#read(n)\n",
		"code/main.py": "print('LISTED')", "data.dat": "RAWDATA", ".env": "HIDDEN-SECRET",
	}}
	res, err := e.Compile(context.Background(), f, "main.typ")
	if err != nil {
		t.Fatal(err)
	}
	if res.Staged != 3 {
		t.Fatalf("staged %d files, want main.typ, code/main.py and data.dat", res.Staged)
	}
	for _, rel := range []string{".env", "a/.git/config", ".hidden/x.typ"} {
		f := &folder{files: map[string]string{"main.typ": "#read(\"" + rel + "\")", rel: "HIDDEN-SECRET"}}
		if _, err := e.Compile(context.Background(), f, "main.typ"); err == nil {
			t.Fatalf("%s was read", rel)
		}
		for _, a := range f.asked {
			if a == rel {
				t.Fatalf("Files was asked for hidden %q", rel)
			}
		}
	}
}

func TestHostileDocumentsCannotReachTheNetwork(t *testing.T) {
	e := engine(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var hits atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			c.Close()
		}
	}()
	for name, src := range map[string]string{
		"package":   `#import "@preview/cetz:0.3.0": canvas`,
		"local pkg": `#import "@local/mine:0.1.0": *`,
		"url image": `#image("http://` + ln.Addr().String() + `/a.png")`,
		"url read":  `#read("https://example.com/")`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := compile(t, e, map[string]string{"main.typ": src})
			var ce *CompileError
			if !errors.As(err, &ce) {
				t.Fatalf("want a compile error, got %v", err)
			}
			t.Logf("%s: %s", name, ce.Diagnostics[0].Message)
		})
	}
	time.Sleep(100 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("the compiler connected %d times", hits.Load())
	}
}

func TestHostileDocumentsAreStoppedByTheLimits(t *testing.T) {
	t.Run("endless loop", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.Timeout = 2 * time.Second })
		start := time.Now()
		_, err := compile(t, e, map[string]string{"main.typ": "#for i in range(100000) { for j in range(100000) { } }"})
		f, ok := fault.As(err)
		if !ok || f.Code != "typst_timeout" || !strings.Contains(f.Message, "2 s") {
			t.Fatalf("err = %v", err)
		}
		if time.Since(start) > 6*time.Second {
			t.Fatal("not stopped at its limit")
		}
	})
	t.Run("huge allocation", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.MemoryMB = 512 })
		_, err := compile(t, e, map[string]string{"main.typ": "#let x = range(400000000)\n#x.len()"})
		if f, ok := fault.As(err); !ok || f.Code != "typst_memory" || !strings.Contains(f.Message, "512 MB") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("huge string", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.MemoryMB = 512 })
		_, err := compile(t, e, map[string]string{"main.typ": "#let s = \"x\" * 2000000000\n#s.len()"})
		if err == nil {
			t.Fatal("a 2 GB string compiled under 512 MB")
		}
		t.Logf("huge string: %v", err)
	})
	t.Run("output too large", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.MaxOutput = 64 << 10 })
		_, err := compile(t, e, map[string]string{"main.typ": "#for i in range(200) { lorem(100); pagebreak() }"})
		if f, ok := fault.As(err); !ok || f.Code != "typst_output" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("input too large", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.MaxInput = 4096 })
		_, err := compile(t, e, map[string]string{"main.typ": `#read("big.txt")`, "big.txt": strings.Repeat("x", 8192)})
		if f, ok := fault.As(err); !ok || f.Code != "typst_input" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("too many files", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.MaxFiles = 3 })
		files := map[string]string{"main.typ": `#for i in range(10) { read("f" + str(i) + ".txt") }` + "\n" +
			`"f0.txt" "f1.txt" "f2.txt" "f3.txt" "f4.txt"`}
		for i := range 10 {
			files["f"+string(rune('0'+i))+".txt"] = "x"
		}
		_, err := compile(t, e, files)
		if f, ok := fault.As(err); !ok || f.Code != "typst_files" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("slots", func(t *testing.T) {
		e := engine(t, func(c *Config) { c.Workers = 1; c.Wait = 100 * time.Millisecond; c.Timeout = 3 * time.Second })
		slow := map[string]string{"main.typ": "#for i in range(100000) { for j in range(100000) { } }"}
		go func() { _, _ = compile(t, e, slow) }()
		time.Sleep(300 * time.Millisecond)
		if _, err := compile(t, e, map[string]string{"main.typ": "Hi"}); err != ErrBusy {
			t.Fatalf("second compile: %v", err)
		}
	})
}

func TestCleanKeepsPathsInside(t *testing.T) {
	for _, c := range []struct{ from, ref, want string }{
		{"main.typ", "a.png", "a.png"},
		{"sub/x.typ", "a.png", "sub/a.png"},
		{"sub/x.typ", "../a.png", "a.png"},
		{"sub/x.typ", "/a.png", "a.png"},
		{"main.typ", "../a.png", ""},
		{"sub/x.typ", "../../a.png", ""},
		{"main.typ", "/../a.png", ""},
		{"main.typ", `a\b.png`, ""},
		{"main.typ", "a\x00.png", ""},
		{"main.typ", "http://x/a.png", ""},
		{"main.typ", "./img//a.png", "img/a.png"},
	} {
		if got := Clean(c.from, c.ref); got != c.want {
			t.Errorf("Clean(%q, %q) = %q, want %q", c.from, c.ref, got, c.want)
		}
	}
}
