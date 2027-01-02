package storage_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/local"
)

func TestReadOnly(t *testing.T) {
	ctx := context.Background()
	b, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "f", strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	ro := storage.ReadOnly(b)
	r, err := ro.Read(ctx, "f", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "x" {
		t.Fatal(string(got))
	}
	_, werr := ro.Write(ctx, "g", strings.NewReader("y"), 1)
	for name, err := range map[string]error{
		"write": werr, "mkdir": ro.MakeDir(ctx, "d"), "remove": ro.Remove(ctx, "f"),
		"rename": ro.Rename(ctx, "f", "g"), "copy": ro.Copy(ctx, "f", "g"),
	} {
		if !errors.Is(err, storage.ErrReadOnly) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := b.Stat(ctx, "f"); err != nil {
		t.Fatal("the file changed under a read-only mount")
	}
}

// closing is a backend that knows whether it was closed.
type closing struct {
	storage.Backend
	closed bool
}

func (c *closing) Close() error { c.closed = true; return nil }

// TestCloseThroughReadOnly: a read-only storage's connection is closed
// like any other's.
func TestCloseThroughReadOnly(t *testing.T) {
	c := &closing{}
	if err := storage.Close(storage.ReadOnly(c)); err != nil || !c.closed {
		t.Fatalf("closed: %v, %v", c.closed, err)
	}
}
