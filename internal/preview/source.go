package preview

import (
	"bytes"
	"context"
	"io"
	"os"
)

// FileSource is a file on local disk as a Source.
type FileSource struct {
	Path string
	Len  int64
}

// Open opens the file.
func (f FileSource) Open(context.Context) (io.ReadSeekCloser, error) { return os.Open(f.Path) }

// Size is the file's length.
func (f FileSource) Size() int64 { return f.Len }

// BytesSource is data in memory as a Source.
type BytesSource []byte

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

// Open reads the bytes.
func (b BytesSource) Open(context.Context) (io.ReadSeekCloser, error) {
	return nopCloser{bytes.NewReader(b)}, nil
}

// Size is the data's length.
func (b BytesSource) Size() int64 { return int64(len(b)) }
