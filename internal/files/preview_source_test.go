package files

import (
	"context"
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
