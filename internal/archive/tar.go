package archive

import (
	"archive/tar"
	"bufio"
	"compress/bzip2"
	"errors"
	"io"

	kgzip "github.com/klauspost/compress/gzip"
)

// Tar, alone or inside gzip, bzip2 or xz: a stream, read once from the
// front. Go's archive/tar bounds what a header may hold (long names and
// PAX records at 1 MB), and gzip and bzip2 decode in fixed memory; xz's
// dictionary is capped (xz.go).

type tarReader struct {
	tr *tar.Reader
	// body is the unpacked stream of a compressed tar.
	body io.Reader
}

func openTar(kind Kind, r io.Reader, opt Options) (Reader, error) {
	br := bufio.NewReaderSize(opt.watched(r), 64<<10)
	var body io.Reader = br
	switch kind {
	case KindTarGz:
		gz, err := kgzip.NewReader(br)
		if err != nil {
			return nil, ErrDamaged
		}
		body = gz
	case KindTarBz2:
		body = bzip2.NewReader(br)
	case KindTarXz:
		xr, err := newXZReader(br, opt)
		if err != nil {
			return nil, err
		}
		body = xr
	}
	// The unpacked stream is watched too: 64 KB of bzip2 can be 75 GB.
	body = opt.watched(body)
	t := &tarReader{tr: tar.NewReader(body)}
	if kind != KindTar {
		t.body = body
	}
	return t, nil
}

func (t *tarReader) Next() (Entry, error) {
	for {
		h, err := t.tr.Next()
		if errors.Is(err, io.EOF) {
			return Entry{}, t.tail()
		}
		if err != nil {
			return Entry{}, damaged(err)
		}
		if h.Name == "./" || h.Name == "." {
			continue // the packed folder itself: what it is extracted to
		}
		e := Entry{Name: h.Name, MTime: h.ModTime, Size: h.Size, Packed: -1}
		switch h.Typeflag {
		case tar.TypeReg: // (Next turns the old TypeRegA into TypeReg)
		case tar.TypeDir:
			e.Dir, e.Size = true, 0
		case tar.TypeXGlobalHeader:
			continue // settings for the entries after it, not an entry
		default:
			// Links, devices, pipes: listed, never made.
			e.Link, e.Size = true, 0
		}
		return entryOf(e), nil
	}
}

// tailMax is how far past a tar's end its compressed stream is read: tar
// pads to 10 KB or so, and what follows that is no part of the archive.
const tailMax = 16 << 20

// tail reads a compressed tar to the stream's end, where gzip, bzip2 and
// xz keep the checksum of the last bytes unpacked: io.EOF when it is
// right. Something else put after the stream is passed over, as gzip and
// bzip2 themselves do.
func (t *tarReader) tail() error {
	if t.body == nil {
		return io.EOF
	}
	_, err := io.CopyN(io.Discard, t.body, tailMax)
	if err == nil || errors.Is(err, kgzip.ErrHeader) || errors.Is(err, bzip2.StructuralError("bad magic value in continuation file")) {
		return io.EOF
	}
	return damaged(err)
}

func (t *tarReader) Open() (io.Reader, error) { return checkedErrors{t.tr}, nil }

func (t *tarReader) Close() error { return nil }
