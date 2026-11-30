// Package jailtest builds the jail program (cmd/hearth-jail) for tests
// that run jailed jobs: the typst engine's, the signing records' and the
// API's. The image ships it beside /hearth; a test builds it from the
// source it is testing, so the jail under test is never a stale one.
package jailtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	once sync.Once
	path string
	err  error
)

// Program returns the path of a freshly built hearth-jail, built once
// per test process into the module's .work/bin (git ignores .work). The
// build goes to a temporary name first and is renamed into place, so test
// packages building it at the same time never run a half-written file.
func Program(tb testing.TB) string {
	tb.Helper()
	once.Do(func() { path, err = build() })
	if err != nil {
		tb.Fatal(err)
	}
	return path
}

func build() (string, error) {
	mod, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		return "", fmt.Errorf("jailtest: go env GOMOD: %w", err)
	}
	bin := filepath.Join(filepath.Dir(strings.TrimSpace(string(mod))), ".work", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(bin, ".hearth-jail-*")
	if err != nil {
		return "", err
	}
	tmp.Close()
	cmd := exec.Command("go", "build", "-o", tmp.Name(), "hearth/cmd/hearth-jail")
	// Static: the jail is started before anything else, with no loader.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		os.Remove(tmp.Name())
		return "", fmt.Errorf("jailtest: build hearth-jail: %v\n%s", err, out)
	}
	dst := filepath.Join(bin, "hearth-jail")
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return dst, nil
}
