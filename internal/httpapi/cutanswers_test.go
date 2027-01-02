package httpapi_test

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// broken fails the test unless the answer to path breaks off: a browser
// then says the download failed.
func (c *client) broken(path string) {
	c.e.t.Helper()
	res, err := c.hc.Get(c.e.base + path)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if b, err := io.ReadAll(res.Body); err == nil {
		c.e.t.Errorf("%s ended in order: %d, %d bytes", path, res.StatusCode, len(b))
	}
}

// TestCutZipIsBroken: a zip that stops at a file it cannot read is a
// failed download, of one's own files and from a link, not a finished one
// that does not open.
func TestCutZipIsBroken(t *testing.T) {
	e := newEnv(t)
	e.user("dan", false, "user")
	c := e.client()
	must(t, c.signin("dan", pw), 200)
	must(t, c.do("POST", "/api/v1/files/folder", map[string]string{"path": "/Kept"}), 201)
	// Encrypted at rest, so that a changed byte on the disk is an error.
	must(t, c.do("PUT", "/api/v1/crypt/folder", map[string]any{"path": "/Kept", "mode": "rest"}), 200)
	words := []byte("what the file says")
	must(t, c.put("/Kept/note.txt", string(words)), 200)
	link := must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/Kept", "type": "link"}), 201).body["token"].(string)
	mine, theirs := "/api/v1/files/zip?path="+url.QueryEscape("/Kept"), "/api/v1/public/"+link+"/zip?path=/"
	must(t, c.do("GET", mine, nil), 200)

	changed := 0
	err := filepath.WalkDir(e.cfg.Storage.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "note.txt" {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if bytes.Contains(b, words) {
			t.Fatal("the file is not encrypted on the disk")
		}
		b[len(b)-1] ^= 1
		changed++
		return os.WriteFile(p, b, 0o600)
	})
	if err != nil || changed != 1 {
		t.Fatalf("%d files changed on the disk: %v", changed, err)
	}
	c.broken(mine)
	e.client().broken(theirs)
}

// TestCutExportIsBroken: an export the database fails under is a failed
// download, not a shorter file: the audit's, and an import's left-out
// rows.
func TestCutExportIsBroken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.user("boss", true, "")
	c := e.client()
	must(t, c.signin("boss", pw), 200)
	id := num(t, must(t, c.do("POST", "/api/v1/table-imports?name=Shop.csv", []byte("Name;Count\nKettle;3\nLamp;1\n")), 201).body, "id")
	day := time.Now().UTC().Format(time.DateOnly)
	audit, left := "/api/v1/admin/audit/export?what=reads&format=csv&from="+day+"&to="+day, "/api/v1/table-imports/"+itoa(id)+"/left-out"
	must(t, c.do("GET", audit, nil), 200)
	must(t, c.do("GET", left, nil), 200)
	for table, path := range map[string]string{"audit_reads": audit, "tbl_import_rows": left} {
		if _, err := e.app.Pool.Exec(ctx, "ALTER TABLE "+table+" RENAME TO "+table+"_away"); err != nil {
			t.Fatal(err)
		}
		c.broken(path)
		if _, err := e.app.Pool.Exec(ctx, "ALTER TABLE "+table+"_away RENAME TO "+table); err != nil {
			t.Fatal(err)
		}
	}
}
