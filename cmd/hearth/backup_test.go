package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hearth/internal/testenv"
)

// A restore never writes where the sync restore guard keeps its lineage:
// restore-server refuses when SYNC_LINEAGE_DIR is inside a folder it
// restores into, and goes on when it is apart.
func TestLineageApart(t *testing.T) {
	dirs := map[string]string{"files": "/data/store", "vaultwarden": ""}
	for _, c := range []struct {
		lineage string
		ok      bool
	}{
		{"/data/lineage", true},
		{"/data/store-lineage", true},
		{"", true},
		{"/data/store", false},
		{"/data/store/.lineage", false},
		{"/data/store/a/b", false},
	} {
		if err := lineageApart(c.lineage, dirs); (err == nil) != c.ok {
			t.Errorf("lineage %q: %v", c.lineage, err)
		}
	}
	if err := lineageApart("/vw/lineage", map[string]string{"vaultwarden": "/vw"}); err == nil {
		t.Error("inside the Vaultwarden folder: not refused")
	}
}

// A command's stdout is its answer alone, with nothing of the log in it, at
// the default log level: `hearth backup kit > kit.json` once saved log
// lines in front of the kit, and the restore refused the file.
func TestCommandAnswerHasNoLog(t *testing.T) {
	_, dbURL := testenv.FreshDatabase(t)
	testenv.Valkey(t)
	dir := t.TempDir()
	key := filepath.Join(dir, "master.key")
	if err := os.WriteFile(key, []byte(strings.Repeat("ab", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &split{t: t, dir: dir, env: []string{
		"DATABASE_URL=" + dbURL, "VALKEY_URL=" + os.Getenv("TEST_VALKEY_URL"), "PUBLIC_URL=http://localhost:1",
		"MASTER_KEY_FILE=" + key, "STORAGE=local", "STORAGE_DIR=" + filepath.Join(dir, "files"),
		"SYNC_LINEAGE_DIR=" + filepath.Join(dir, "lineage"), "LOG_LEVEL=info", "METRICS_LISTEN=", "HEARTH_ROLE=",
	}}
	if err := os.MkdirAll(filepath.Join(dir, "lineage"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := s.command(nil, "backup", "status")
	var out, log bytes.Buffer
	c.Stdout, c.Stderr = &out, &log
	if err := c.Run(); err != nil {
		t.Fatalf("backup status: %v\n%s", err, log.String())
	}
	dec := json.NewDecoder(&out)
	var answer map[string]any
	if err := dec.Decode(&answer); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if _, ok := answer["enabled"]; !ok {
		t.Errorf("stdout starts with something else than the answer: %v", answer)
	}
	if err := dec.Decode(&answer); !errors.Is(err, io.EOF) {
		t.Errorf("more than the answer on stdout: %v %v", answer, err)
	}
	if !strings.Contains(log.String(), `"msg"`) {
		t.Errorf("no log on stderr, so this proves nothing: %q", log.String())
	}
}
