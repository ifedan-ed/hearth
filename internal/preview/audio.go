package preview

import (
	"bytes"
	"context"
	"image"
	"io"
	"time"

	"github.com/dhowden/tag"

	"hearth/internal/audiometa"
)

// fromAudio uses the cover picture embedded in an audio file's tags (ID3,
// MP4, FLAC, Ogg); a file without one has no thumbnail.
func (g *Generator) fromAudio(ctx context.Context, src Source, maxW, maxH int) ([]byte, string, error) {
	r, err := src.Open(ctx)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	data, err := audioCover(ctx, r, src.Size())
	if err != nil {
		return nil, "", err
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

// audioCover is the cover's bytes. An MP4's boxes are read by audiometa: the
// tag library calls itself for every box inside a box, and a file of nothing
// else used up the stack, which ends the whole program. In an ID3 tag it
// looks through all frames of a name for each further one, without end for a
// tag of a million, so its reading ends after a while.
func audioCover(ctx context.Context, r io.ReadSeeker, size int64) ([]byte, error) {
	at := &readerAt{r: r}
	head := make([]byte, 8)
	if _, err := at.ReadAt(head, 0); err != nil {
		return nil, ErrUnsupported
	}
	if string(head[4:]) == "ftyp" {
		info, err := audiometa.Read(at, size)
		if err != nil || info.Cover == nil {
			return nil, ErrUnsupported
		}
		return io.ReadAll(io.NewSectionReader(at, info.Cover.Offset, info.Cover.Length))
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	m, err := tag.ReadFrom(untilDone{r, ctx})
	if err != nil {
		return nil, ErrUnsupported
	}
	pic := m.Picture()
	if pic == nil || len(pic.Data) == 0 {
		return nil, ErrUnsupported
	}
	return pic.Data, nil
}

// untilDone reads until its context ends.
type untilDone struct {
	io.ReadSeeker
	ctx context.Context
}

func (u untilDone) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.ReadSeeker.Read(p)
}
