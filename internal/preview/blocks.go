package preview

import (
	"context"
	"errors"
	"io"
)

// Blocks is src read a block at a time and kept: what PDFium needs to read
// a long PDF that lives in object storage. PDFium jumps about a file (the
// cross-reference table at the end, then each object where it is), and a
// Source from storage turns every jump into a new ranged read; a book of
// 2,000 pages took thousands of them. Through Blocks each block of
// blockSize bytes is read once, by one ranged read, and the most recent
// maxBlocks are kept, so memory stays bounded however large the file is.
// A read spanning several missing blocks fetches them in one ranged read.
func Blocks(src Source, blockSize, maxBlocks int) Source {
	return &blockSource{src: src, size: int64(blockSize), max: maxBlocks}
}

type blockSource struct {
	src  Source
	size int64
	max  int
}

func (b *blockSource) Size() int64 { return b.src.Size() }

func (b *blockSource) Open(ctx context.Context) (io.ReadSeekCloser, error) {
	r, err := b.src.Open(ctx)
	if err != nil {
		return nil, err
	}
	return &blockReader{src: r, total: b.src.Size(), size: b.size, max: b.max, kept: map[int64][]byte{}}, nil
}

// blockReader serves reads from the blocks it has. What is missing of a
// read is fetched in one Seek and ReadFull of the source, however many
// blocks it spans: PDFium reads a page's picture as one long read and an
// object's dictionary as a short one, so small blocks keep the short
// reads small without turning a long read into many.
type blockReader struct {
	src         io.ReadSeekCloser
	total, size int64
	max         int
	off         int64
	kept        map[int64][]byte
	// order is the blocks kept, oldest first (the first to go).
	order []int64
}

// fetch reads blocks first to last (all missing) in one read of the
// source and keeps them.
func (r *blockReader) fetch(first, last int64) error {
	start := first * r.size
	end := min((last+1)*r.size, r.total)
	if _, err := r.src.Seek(start, io.SeekStart); err != nil {
		return err
	}
	d := make([]byte, end-start)
	if _, err := io.ReadFull(r.src, d); err != nil {
		return err
	}
	for i := first; i <= last; i++ {
		if len(r.order) >= r.max {
			delete(r.kept, r.order[0])
			r.order = r.order[1:]
		}
		lo := (i - first) * r.size
		r.kept[i], r.order = d[lo:min(lo+r.size, int64(len(d))):min(lo+r.size, int64(len(d)))], append(r.order, i)
	}
	return nil
}

func (r *blockReader) Read(p []byte) (int, error) {
	if r.off >= r.total {
		return 0, io.EOF
	}
	done := 0
	for done < len(p) && r.off < r.total {
		i := r.off / r.size
		d, ok := r.kept[i]
		if !ok {
			// The run of missing blocks this read needs, at most as many
			// as are kept.
			last := (min(r.off+int64(len(p)-done), r.total) - 1) / r.size
			end := i
			for end < last && end-i+1 < int64(r.max) {
				if _, have := r.kept[end+1]; have {
					break
				}
				end++
			}
			if err := r.fetch(i, end); err != nil {
				if done > 0 {
					return done, nil
				}
				return 0, err
			}
			d = r.kept[i]
		}
		n := copy(p[done:], d[r.off%r.size:])
		done += n
		r.off += int64(n)
	}
	return done, nil
}

func (r *blockReader) Seek(offset int64, whence int) (int64, error) {
	to := offset
	switch whence {
	case io.SeekCurrent:
		to += r.off
	case io.SeekEnd:
		to += r.total
	}
	if to < 0 {
		return 0, errors.New("preview: seek before start")
	}
	r.off = to
	return to, nil
}

func (r *blockReader) Close() error { return r.src.Close() }
