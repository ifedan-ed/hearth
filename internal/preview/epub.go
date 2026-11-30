package preview

import (
	"bytes"
	"context"
	"image"
	"io"
	"sync"

	"hearth/internal/reader"
)

// fromEPUB uses an EPUB book's cover (internal/reader CoverOf: the
// picture its package names as the cover); a book without one has no
// thumbnail. Only the zip's directory, the package document and the
// cover are read, not the whole book.
func (g *Generator) fromEPUB(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	data, _, err := reader.CoverOf(&readerAt{r: r}, src.Size())
	if err != nil || len(data) == 0 {
		return nil, "", ErrUnsupported
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrUnsupported
	}
	if cfg.Width*cfg.Height > g.cfg.MaxPixels {
		return nil, "", ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrUnsupported
	}
	return g.encode(scale(img, maxW, maxH))
}

// readerAt reads at offsets from a stream that seeks (zip needs it).
type readerAt struct {
	mu sync.Mutex
	r  io.ReadSeeker
}

func (a *readerAt) ReadAt(p []byte, off int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.r.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	return io.ReadFull(a.r, p)
}
