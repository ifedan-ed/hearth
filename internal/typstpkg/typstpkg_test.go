package typstpkg_test

import (
	"archive/tar"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/testenv"
	"hearth/internal/typstpkg"
	"hearth/internal/typstpkg/typstpkgtest"
)

type E = typstpkgtest.Entry

func mirror(t *testing.T, reg *typstpkgtest.Registry) *typstpkg.Service {
	t.Helper()
	s, err := typstpkg.New(typstpkg.Config{Dir: t.TempDir(), URL: reg.URL, MaxArchive: 1 << 20, MaxUnpacked: 4 << 20}, store.New(testenv.Postgres(t)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func spec(name, version string) typstpkg.Spec {
	return typstpkg.Spec{Namespace: "preview", Name: name, Version: version}
}

// A version is fetched once, with what it imports, unpacked where typst
// reads packages, and served with its checksum checked; a version the
// index does not list is never fetched.
func TestMirrorFetchesOnceWithDependencies(t *testing.T) {
	ctx := context.Background()
	reg := typstpkgtest.New(t)
	reg.Add("base", "1.0.0", typstpkgtest.Manifest("base", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "#let hello = [Hello]"})
	reg.Add("top", "0.2.0", typstpkgtest.Manifest("top", "0.2.0", "src/lib.typ"),
		E{Name: "src", Type: tar.TypeDir}, E{Name: "src/lib.typ", Body: "#import \"@preview/base:1.0.0\": hello\n#let greet = hello"})
	m := mirror(t, reg)
	if m.Index().Fetched != nil {
		t.Fatal("an index before any was fetched")
	}
	// No index yet: the first use fetches it.
	if err := m.Ensure(ctx, spec("top", "0.2.0")); err != nil || m.Index().Versions != 2 {
		t.Fatalf("first use: %v %+v", err, m.Index())
	}
	for range 3 {
		if err := m.Ensure(ctx, spec("top", "0.2.0")); err != nil {
			t.Fatal(err)
		}
	}
	if reg.Asked["/preview/top-0.2.0.tar.gz"] != 1 || reg.Asked["/preview/base-1.0.0.tar.gz"] != 1 {
		t.Fatalf("fetched %v", reg.Asked)
	}
	if _, err := os.Stat(filepath.Join(m.Root(), "preview", "base", "1.0.0", "lib.typ")); err != nil {
		t.Fatal("the dependency is not unpacked:", err)
	}
	if _, err := m.Archive(ctx, spec("base", "1.0.0"), false); err != nil {
		t.Fatal(err)
	}
	if err := m.Ensure(ctx, spec("nope", "1.0.0")); !errors.Is(err, typstpkg.ErrUnknown) || reg.Asked["/preview/nope-1.0.0.tar.gz"] != 0 {
		t.Fatalf("unlisted: %v %v", err, reg.Asked)
	}
	// A visitor's request never mirrors.
	reg.Add("later", "1.0.0", typstpkgtest.Manifest("later", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "x"})
	_, _ = m.RefreshIndex(ctx)
	if _, err := m.Archive(ctx, spec("later", "1.0.0"), false); !errors.Is(err, typstpkg.ErrNotMirrored) {
		t.Fatalf("visitor: %v", err)
	}
	list, _ := m.List(ctx)
	if len(list) != 2 {
		t.Fatalf("list %v", list)
	}
}

// A version a package only mentions, or one that cannot be fetched, does
// not keep the package itself, or its other imports, from being used.
func TestMirrorWithoutEveryDependency(t *testing.T) {
	ctx := context.Background()
	reg := typstpkgtest.New(t)
	reg.Add("base", "1.0.0", typstpkgtest.Manifest("base", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "x"})
	reg.Add("broken", "1.0.0", E{Name: "../out.typ", Body: "x"})
	reg.Add("top", "1.0.0", typstpkgtest.Manifest("top", "1.0.0", "lib.typ"),
		E{Name: "lib.typ", Body: "// like @preview/nowhere:9.9.9\n#import \"@preview/broken:1.0.0\"\n#import \"@preview/base:1.0.0\""})
	m := mirror(t, reg)
	if _, err := m.Archive(ctx, spec("top", "1.0.0"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Archive(ctx, spec("base", "1.0.0"), false); err != nil {
		t.Fatal("the import after the missing ones:", err)
	}
	if err := m.Ensure(ctx, spec("broken", "1.0.0")); err == nil {
		t.Fatal("the version asked for is broken, and was taken")
	}
}

// The checksum pins a version: bytes changed on disk are refused, and a
// registry that changed a published version is not followed.
func TestMirrorPinsTheBytes(t *testing.T) {
	ctx := context.Background()
	reg := typstpkgtest.New(t)
	reg.Add("pin", "1.0.0", typstpkgtest.Manifest("pin", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "first"})
	m := mirror(t, reg)
	_, _ = m.RefreshIndex(ctx)
	if err := m.Ensure(ctx, spec("pin", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(filepath.Dir(m.Root()), "archives", "preview", "pin-1.0.0.tar.gz")
	good, _ := os.ReadFile(archive)
	if err := os.WriteFile(archive, append(good, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Archive(ctx, spec("pin", "1.0.0"), false); err == nil {
		t.Fatal("served an archive that is not the one mirrored")
	}
	// Files gone and the registry's bytes changed: refused, kept pinned.
	_ = os.RemoveAll(filepath.Join(m.Root(), "preview", "pin"))
	reg.Replace("pin", "1.0.0", typstpkgtest.Manifest("pin", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "second"})
	if err := m.Ensure(ctx, spec("pin", "1.0.0")); err == nil {
		t.Fatal("followed a changed version")
	}
	// The mirrored bytes back: unpacked again from them, no fetch.
	_ = os.WriteFile(archive, good, 0o644)
	before := reg.Asked["/preview/pin-1.0.0.tar.gz"]
	if err := m.Ensure(ctx, spec("pin", "1.0.0")); err != nil || reg.Asked["/preview/pin-1.0.0.tar.gz"] != before {
		t.Fatalf("restore from the archive: %v, asked %d", err, reg.Asked["/preview/pin-1.0.0.tar.gz"]-before)
	}
}

// Hostile archives: nothing is written outside the version's folder, no
// link is made, and the size limits hold.
func TestMirrorRefusesHostileArchives(t *testing.T) {
	ctx := context.Background()
	reg := typstpkgtest.New(t)
	big := make([]byte, 5<<20)
	cases := map[string][]E{
		"climb":     {{Name: "../../escape.typ", Body: "x"}},
		"absolute":  {{Name: "/etc/escape.typ", Body: "x"}},
		"nested":    {{Name: "a/../../escape.typ", Body: "x"}},
		"backslash": {{Name: "..\\escape.typ", Body: "x"}},
		"unpacked":  {{Name: "big.bin", Body: string(big)}},
	}
	for name, es := range cases {
		reg.Add("h-"+name, "1.0.0", es...)
	}
	reg.Add("h-link", "1.0.0", E{Name: "lib.typ", Type: tar.TypeSymlink, Link: "/etc/passwd"}, E{Name: "hard", Type: tar.TypeLink, Link: "/etc/passwd"})
	m := mirror(t, reg)
	_, _ = m.RefreshIndex(ctx)
	for name := range cases {
		if err := m.Ensure(ctx, spec("h-"+name, "1.0.0")); err == nil {
			t.Errorf("%s: mirrored", name)
		}
	}
	var f *fault.Error
	if err := m.Ensure(ctx, spec("h-unpacked", "1.0.0")); !errors.As(err, &f) || f.Status != 413 {
		t.Errorf("unpacked size: %v", err)
	}
	// Links are skipped, not followed or made.
	if err := m.Ensure(ctx, spec("h-link", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(m.Root(), "preview", "h-link", "1.0.0", "lib.typ")); !os.IsNotExist(err) {
		t.Fatal("a link was written")
	}
	root := filepath.Dir(m.Root())
	_ = filepath.Walk(filepath.Dir(root), func(p string, _ os.FileInfo, _ error) error {
		if filepath.Base(p) == "escape.typ" {
			t.Errorf("written outside: %s", p)
		}
		return nil
	})
}

// Two processes on one folder (web and jobs apart, HEARTH_ROLE): the
// daily job refreshes the list in one, and the other uses the new list
// without a restart.
func TestIndexWrittenByAnotherProcess(t *testing.T) {
	ctx := context.Background()
	reg := typstpkgtest.New(t)
	reg.Add("base", "1.0.0", typstpkgtest.Manifest("base", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "x"})
	dir := t.TempDir()
	open := func() *typstpkg.Service {
		s, err := typstpkg.New(typstpkg.Config{Dir: dir, URL: reg.URL, MaxArchive: 1 << 20, MaxUnpacked: 4 << 20}, store.New(testenv.Postgres(t)))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	jobs := open()
	if _, err := jobs.RefreshIndex(ctx); err != nil {
		t.Fatal(err)
	}
	web := open()
	if web.Index().Versions != 1 {
		t.Fatalf("web at start: %+v", web.Index())
	}
	reg.Add("later", "1.0.0", typstpkgtest.Manifest("later", "1.0.0", "lib.typ"), E{Name: "lib.typ", Body: "y"})
	if _, err := jobs.RefreshIndex(ctx); err != nil {
		t.Fatal(err)
	}
	web.LookNowForTest()
	if err := web.Ensure(ctx, spec("later", "1.0.0")); err != nil || web.Index().Versions != 2 {
		t.Fatalf("web after the jobs process refreshed: %v %+v", err, web.Index())
	}
}
