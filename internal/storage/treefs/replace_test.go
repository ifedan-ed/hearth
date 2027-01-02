package treefs

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"hearth/internal/storage"
)

// strictOps renames as an SMB server does: never onto a file that is
// there. Its replacing rename is Replace. into is asked before a rename to
// the name "f", and lost after one that was made.
type strictOps struct {
	*memOps
	into, lost error
}

func (o *strictOps) rename(ctx context.Context, from, to string) error {
	if _, err := o.Stat(ctx, from); err != nil {
		return err
	}
	if _, err := o.Stat(ctx, to); err == nil {
		return storage.ErrExists
	}
	if err := o.into; to == "f" && err != nil {
		o.into = nil
		return err
	}
	if err := o.memOps.Rename(ctx, from, to, false); err != nil {
		return err
	}
	if err := o.lost; to == "f" && err != nil {
		o.lost = nil
		return err
	}
	return nil
}

func (o *strictOps) Rename(ctx context.Context, from, to string, replace bool) error {
	if replace {
		return Replace(ctx, from, to, o.rename, o.RemoveFile)
	}
	return o.rename(ctx, from, to)
}

// TestReplaceKeepsAFile: saving over a file leaves the old or the new one
// there, whatever fails, and nothing beside it when it works.
func TestReplaceKeepsAFile(t *testing.T) {
	ctx := context.Background()
	refused := errors.New("refused")
	for _, c := range []struct {
		name       string
		into, lost error
		fails      bool
		want       string
	}{
		{name: "works", want: "new"},
		{name: "the new file cannot take the place", into: refused, fails: true, want: "old"},
		// Done, but the answer never came: a second try finds nothing to
		// rename.
		{name: "the answer is lost", lost: storage.ErrNotFound, fails: true, want: "new"},
	} {
		o := &strictOps{memOps: newMem()}
		b := New(o, storage.Caps{})
		if _, err := b.Write(ctx, "f", strings.NewReader("old"), 3); err != nil {
			t.Fatal(err)
		}
		o.into, o.lost = c.into, c.lost
		if _, err := b.Write(ctx, "f", strings.NewReader("new"), 3); (err != nil) != c.fails {
			t.Errorf("%s: %v", c.name, err)
		}
		r, err := b.Read(ctx, "f", 0, -1)
		if err != nil {
			t.Errorf("%s: no file is left: %v", c.name, err)
			continue
		}
		got, _ := io.ReadAll(r)
		if string(got) != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if !c.fails && len(o.files) != 1 {
			t.Errorf("%s: left beside it: %v", c.name, o.files)
		}
	}
}
