package preview

import (
	"bytes"
	"context"
	"image"

	"github.com/dhowden/tag"
)

// fromAudio uses the cover picture embedded in an audio file's tags (ID3,
// MP4, FLAC, Ogg); a file without one has no thumbnail.
func (g *Generator) fromAudio(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	m, err := tag.ReadFrom(r)
	if err != nil {
		return nil, "", ErrUnsupported
	}
	pic := m.Picture()
	if pic == nil || len(pic.Data) == 0 {
		return nil, "", ErrUnsupported
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(pic.Data))
	if err != nil {
		return nil, "", ErrUnsupported
	}
	if cfg.Width*cfg.Height > g.cfg.MaxPixels {
		return nil, "", ErrTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(pic.Data))
	if err != nil {
		return nil, "", ErrUnsupported
	}
	return g.encode(scale(img, maxW, maxH))
}
