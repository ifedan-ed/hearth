package archive

import (
	"errors"
	"io"

	"github.com/nwaples/rardecode/v2"
)

// RAR (versions 1.5 to 7, read only) through nwaples/rardecode: headers
// are bounded by the format (2 MB at most) and the dictionary a file asks
// for is capped (MaxDictionarySize) before it is allocated. One volume
// only: an archive that goes on in a next part is refused.

type rarReader struct {
	r *rardecode.Reader
}

func openRar(r io.Reader, opt Options) (Reader, error) {
	opts := []rardecode.Option{rardecode.MaxDictionarySize(opt.maxDictionary())}
	if opt.Password != "" {
		opts = append(opts, rardecode.Password(opt.Password))
	}
	rr, err := rardecode.NewReader(r, opts...)
	if err != nil {
		return nil, rarError(err)
	}
	return &rarReader{r: rr}, nil
}

func (r *rarReader) Next() (Entry, error) {
	h, err := r.r.Next()
	if errors.Is(err, io.EOF) {
		return Entry{}, io.EOF
	}
	if err != nil {
		return Entry{}, rarError(err)
	}
	e := Entry{Name: h.Name, Dir: h.IsDir, Size: h.UnPackedSize, Packed: h.PackedSize, MTime: h.ModificationTime,
		Encrypted: h.Encrypted, Link: h.LinkType != 0 || !(h.IsDir || h.Mode().IsRegular())}
	if h.UnKnownSize {
		e.Size = -1
	}
	if e.Dir || e.Link {
		e.Size, e.Packed = 0, 0
	}
	return entryOf(e), nil
}

func (r *rarReader) Open() (io.Reader, error) { return rarErrors{r.r}, nil }

func (r *rarReader) Close() error { return nil }

// rarErrors turns the decoder's errors into the package's as they are met.
type rarErrors struct{ r io.Reader }

func (e rarErrors) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err == nil || errors.Is(err, io.EOF) {
		return n, err
	}
	return n, rarError(err)
}

// rarError says what a rardecode error means for the person.
func rarError(err error) error {
	switch {
	case errors.Is(err, rardecode.ErrArchiveEncrypted), errors.Is(err, rardecode.ErrArchivedFileEncrypted):
		return ErrPassword
	case errors.Is(err, rardecode.ErrBadPassword):
		return ErrWrongPassword
	case errors.Is(err, rardecode.ErrMultiVolume):
		return ErrUnsupported
	case errors.Is(err, rardecode.ErrDictionaryTooLarge):
		return ErrDictionary
	}
	return damaged(err)
}
