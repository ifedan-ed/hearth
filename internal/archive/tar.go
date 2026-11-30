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
}

func openTar(kind Kind, r io.Reader, opt Options) (Reader, error) {
	br := bufio.NewReaderSize(r, 64<<10)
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
		xr, err := newXZReader(br, opt.maxDictionary())
		if err != nil {
			return nil, err
		}
		body = xr
	}
	return &tarReader{tr: tar.NewReader(body)}, nil
}

func (t *tarReader) Next() (Entry, error) {
	for {
		h, err := t.tr.Next()
		if errors.Is(err, io.EOF) {
			return Entry{}, io.EOF
		}
		if err != nil {
			return Entry{}, damaged(err)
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

func (t *tarReader) Open() (io.Reader, error) { return checkedErrors{t.tr}, nil }

func (t *tarReader) Close() error { return nil }
