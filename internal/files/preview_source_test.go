package files

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"hearth/internal/storage"
	"hearth/internal/storage/local"
)

// otherStore reads like a remote store: never an open local file.
type otherStore struct{ storage.Backend }

func (o otherStore) Read(ctx context.Context, p string, off, n int64) (io.ReadCloser, error) {
	rc, err := o.Backend.Read(ctx, p, off, n)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(rc), nil
}

// TestPreviewSourceOpenFile: a file on local disk is handed over open
// (what ffmpeg in its jail reads, preview.VideoFile); any other store
// says it has none, so the previewer copies the bytes instead.
func TestPreviewSourceOpenFile(t *testing.T) {
	ctx := context.Background()
	b, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(ctx, "clip.mp4", strings.NewReader("video bytes"), 11); err != nil {
		t.Fatal(err)
	}
	f, err := (&backendSource{b: b, path: "clip.mp4", size: 11}).OpenFile(ctx)
	if err != nil || f == nil {
		t.Fatalf("local: %v %v", f, err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if string(got) != "video bytes" {
		t.Fatalf("read %q", got)
	}
	var none *os.File
	if none, err = (&backendSource{b: otherStore{b}, path: "clip.mp4", size: 11}).OpenFile(ctx); none != nil || err != nil {
		t.Fatalf("another store: %v %v", none, err)
	}
}

// A descriptor given to a video renderer must start at zero even after
// the held read peeked ahead. A rename must not redirect that descriptor.
func TestSelectedPreviewOpenFile(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/clip.mp4"
	if err := os.WriteFile(path, []byte("original video"), 0600); err != nil {
		t.Fatal(err)
	}
	src := selectedPreview{size: 14, open: func(_ context.Context, offset int64) (io.ReadCloser, error) {
		if offset != 0 {
			t.Fatalf("offset: %d", offset)
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		br := bufio.NewReader(f)
		if _, err := br.Peek(1); err != nil {
			f.Close()
			return nil, err
		}
		return heldFile{Reader: br, Closer: f}, nil
	}}
	f, err := src.OpenFile(ctx)
	if err != nil || f == nil {
		t.Fatalf("descriptor: %v %v", f, err)
	}
	defer f.Close()
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("different file"), 0600); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(f)
	if err != nil || string(body) != "original video" {
		t.Fatalf("read: %q %v", body, err)
	}
	src.open = func(context.Context, int64) (io.ReadCloser, error) { return nil, ErrNotFound }
	if f, err := src.OpenFile(ctx); f != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("lost selection: %v %v", f, err)
	}
}
