package typst

import (
	"archive/tar"
	"context"
	"strings"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/testenv"
	"hearth/internal/typstpkg"
	"hearth/internal/typstpkg/typstpkgtest"
)

// Packages through the jail (docs/typst-v2.md, step 3): an import is
// mirrored by the server before the compile, the compile reads the mirror
// (its dependency too, and one named only at run time) and nothing else;
// a version not in the index and a package with a hostile entry are
// refused with a plain message; a package cannot read the document's
// folder's neighbours or the machine.
func TestPackagesAreMirroredAndReadOnly(t *testing.T) {
	reg := typstpkgtest.New(t)
	reg.Add("base", "1.0.0", typstpkgtest.Manifest("base", "1.0.0", "lib.typ"), typstpkgtest.Entry{Name: "lib.typ", Body: "#let hello(who) = [Hello, #who!]"})
	reg.Add("top", "0.2.0", typstpkgtest.Manifest("top", "0.2.0", "src/lib.typ"), typstpkgtest.Entry{Name: "src", Type: tar.TypeDir},
		typstpkgtest.Entry{Name: "src/lib.typ", Body: "#import \"@preview/base:1.0.0\": hello\n#let greet = hello"})
	reg.Add("dyn", "1.0.0", typstpkgtest.Manifest("dyn", "1.0.0", "lib.typ"), typstpkgtest.Entry{Name: "lib.typ", Body: "#let v = [dynamic]"})
	reg.Add("snoop", "1.0.0", typstpkgtest.Manifest("snoop", "1.0.0", "lib.typ"),
		typstpkgtest.Entry{Name: "lib.typ", Body: "#let a = read(\"/../../../../etc/passwd\")\n#let b = read(\"../../../../../../etc/hostname\")"})
	m, err := typstpkg.New(typstpkg.Config{Dir: t.TempDir(), URL: reg.URL, MaxArchive: 1 << 20, MaxUnpacked: 4 << 20}, store.New(testenv.Postgres(t)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.RefreshIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	e := engine(t, func(c *Config) { c.Packages = m })

	res, err := compile(t, e, map[string]string{"main.typ": "#import \"@preview/top:0.2.0\": greet\n#greet[Hearth]\n#let n = \"dyn\"\n#import \"@preview/\" + n + \":1.0.0\": v\n#v"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 1 {
		t.Fatalf("pages %d", res.Pages)
	}
	_, err = compile(t, e, map[string]string{"main.typ": "#import \"@preview/absent:9.9.9\": x"})
	var ce *CompileError
	if !asCompileError(err, &ce) || !strings.Contains(ce.Error(), "not in Typst Universe") {
		t.Fatalf("absent: %v", err)
	}
	_, err = compile(t, e, map[string]string{"main.typ": "#import \"@preview/snoop:1.0.0\": a\n#a"})
	if err == nil {
		t.Fatal("a package read outside its own folder")
	}

	// With packages off, an import says so.
	off := engine(t, nil)
	_, err = compile(t, off, map[string]string{"main.typ": "#import \"@preview/top:0.2.0\": greet"})
	if !asCompileError(err, &ce) || !strings.Contains(ce.Error(), "packages are off") {
		t.Fatalf("off: %v", err)
	}
}

func asCompileError(err error, ce **CompileError) bool {
	e, ok := err.(*CompileError)
	*ce = e
	return ok
}
