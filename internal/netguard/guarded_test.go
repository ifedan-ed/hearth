package netguard_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/netguard"
)

// ways are the calls that open a connection past the guard, by package:
// each has a guarded way (netguard.Dialer, netguard.Guarded).
var ways = map[string][]string{
	"net":      {"Dial", "DialTimeout", "DialTCP", "DialUDP", "DialIP", "DialUnix", "ListenPacket", "ListenUDP"},
	"tls":      {"Dial"},
	"smtp":     {"Dial", "SendMail"},
	"ssh":      {"Dial"},
	"exec":     {"Command", "CommandContext"},
	"syscall":  {"Connect", "ForkExec", "StartProcess"},
	"unix":     {"Connect"},
	"httputil": {"NewSingleHostReverseProxy"},
}

// allowedWays are the files that may, each with why nothing leaves a copy
// for looking back through it.
var allowedWays = map[string]string{
	"internal/netguard/closed.go":            "the guard itself",
	"internal/netguard/netguard.go":          "the guard itself",
	"internal/confined/confined.go":          "the engines (PDF, pictures, Typst, ffmpeg), which work on the files they are given",
	"internal/backup/restic/restic.go":       "asks netguard.Closed before it starts restic",
	"internal/slides/layoutcheck/check.go":   "a developers' check, not in the server",
	"internal/slides/layoutcheck/convert.go": "a developers' check, not in the server",
}

// testHelpers are folders of code only tests import.
func testHelper(dir string) bool {
	for _, p := range strings.Split(filepath.ToSlash(dir), "/") {
		if strings.HasSuffix(p, "test") || p == "testdata" || p == "testenv" || p == "standin" || p == "fakecloud" || p == "fidelity" {
			return true
		}
	}
	return false
}

// TestEveryWayOutIsGuarded reads Hearth's source: every connection is
// dialled through the guard, so a copy for looking back can close them all
// (docs/look-back.md). It fails for a net.Dialer not given to
// netguard.Guarded, a transport or TLS dialer without a dialer of its own
// named, a direct Dial, and a program started anywhere new.
func TestEveryWayOutIsGuarded(t *testing.T) {
	files := 0
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := strings.TrimPrefix(filepath.ToSlash(path), "../../")
			if d.IsDir() {
				if testHelper(name) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || allowedWays[name] != "" {
				return nil
			}
			files++
			src, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, f := range faults(src) {
				t.Errorf("%s: %s: dial through internal/netguard, or name the file in allowedWays with why nothing leaves a copy through it", name, f)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 500 {
		t.Fatalf("only %d files read", files)
	}
}

// faults are a file's unguarded ways out.
func faults(src *ast.File) []string {
	// The local names of the packages looked at.
	names := map[string]string{}
	for _, im := range src.Imports {
		path := strings.Trim(im.Path.Value, `"`)
		base := path[strings.LastIndex(path, "/")+1:]
		if im.Name != nil {
			names[im.Name.Name] = base
		} else {
			names[base] = base
		}
	}
	is := func(e ast.Expr, pkg, name string) bool {
		s, ok := e.(*ast.SelectorExpr)
		if !ok || s.Sel.Name != name {
			return false
		}
		x, ok := s.X.(*ast.Ident)
		return ok && names[x.Name] == pkg
	}
	has := func(c *ast.CompositeLit, fields ...string) bool {
		for _, el := range c.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				for _, f := range fields {
					if id, ok := kv.Key.(*ast.Ident); ok && id.Name == f {
						return true
					}
				}
			}
		}
		return false
	}
	guarded := map[ast.Node]bool{}
	var out []string
	ast.Inspect(src, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if is(n.Fun, "netguard", "Guarded") && len(n.Args) == 1 {
				if u, ok := n.Args[0].(*ast.UnaryExpr); ok {
					guarded[u.X] = true
				}
			}
			if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "new" && len(n.Args) == 1 &&
				(is(n.Args[0], "net", "Dialer") || is(n.Args[0], "http", "Transport") || is(n.Args[0], "tls", "Dialer")) {
				out = append(out, "a dialer or transport made with new")
			}
		case *ast.ValueSpec:
			if is(n.Type, "net", "Dialer") || is(n.Type, "http", "Transport") || is(n.Type, "tls", "Dialer") {
				out = append(out, "a dialer or transport declared by value")
			}
		case *ast.CompositeLit:
			switch {
			case is(n.Type, "net", "Dialer") && !guarded[n]:
				out = append(out, "a net.Dialer without the guard")
			case is(n.Type, "http", "Transport") && !has(n, "DialContext"):
				out = append(out, "an http.Transport without DialContext")
			case is(n.Type, "tls", "Dialer") && !has(n, "NetDialer"):
				out = append(out, "a tls.Dialer without NetDialer")
			}
		case *ast.SelectorExpr:
			for pkg, fns := range ways {
				for _, f := range fns {
					if is(n, pkg, f) {
						out = append(out, pkg+"."+f)
					}
				}
			}
		}
		return true
	})
	return out
}

// TestFaultsAreSeen: the reading above finds each kind of unguarded way,
// and leaves the guarded ones alone.
func TestFaultsAreSeen(t *testing.T) {
	const head = "package x\nimport (\"net\"; \"net/http\"; \"crypto/tls\"; \"os/exec\"; \"hearth/internal/netguard\")\n"
	for body, want := range map[string]int{
		`var a = &net.Dialer{}`:                                                1,
		`var a net.Dialer`:                                                     1,
		`var a = new(net.Dialer)`:                                              1,
		`var a = &http.Transport{MaxIdleConns: 1}`:                             1,
		`var a = tls.Dialer{}`:                                                 1,
		`func f() { net.Dial("tcp", "x:1") }`:                                  1,
		`func f() { exec.Command("curl", "x").Run() }`:                         1,
		`var a = netguard.Guarded(&net.Dialer{Timeout: 1})`:                    0,
		`var a = &http.Transport{DialContext: netguard.Dialer(1).DialContext}`: 0,
		`func f(d *net.Dialer) {}`:                                             0,
	} {
		src, err := parser.ParseFile(token.NewFileSet(), "x.go", head+body, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if got := faults(src); len(got) != want {
			t.Errorf("%s: %v, want %d", body, got, want)
		}
	}
}

// TestClosed: once closed, nothing reaches a listener on this machine:
// not the standard client, not a dialer of the guard, not a name lookup;
// opened again, they do.
func TestClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	tries := map[string]func() error{
		"the standard client": func() error {
			c := &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
			res, err := c.Get(srv.URL)
			if err == nil {
				res.Body.Close()
			}
			return err
		},
		"Dialer":         func() error { return dial(netguard.Dialer(time.Second), addr) },
		"InternetDialer": func() error { return dial(netguard.InternetDialer(time.Second, true), addr) },
		"Guarded":        func() error { return dial(netguard.Guarded(&net.Dialer{}), addr) },
	}
	reopen := netguard.Close()
	defer reopen()
	for name, try := range tries {
		if err := try(); !errors.Is(err, netguard.ErrClosed) {
			t.Errorf("%s while closed: %v", name, err)
		}
	}
	if _, err := net.DefaultResolver.LookupHost(context.Background(), "example.com"); err == nil {
		t.Error("a name was looked up while closed")
	}
	reopen()
	for name, try := range tries {
		if err := try(); err != nil {
			t.Errorf("%s opened again: %v", name, err)
		}
	}
}

func dial(d *net.Dialer, addr string) error {
	c, err := d.Dial("tcp", addr)
	if err == nil {
		c.Close()
	}
	return err
}
