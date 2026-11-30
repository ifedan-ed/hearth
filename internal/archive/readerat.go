package archive

import (
	"bufio"
	"io"
	"sync"
)

// StreamAt is a Source over a file that can only be opened at an offset
// and read on from there (a file in Hearth's storage, which may be an
// object store). Reads that follow on from the last one continue its
// stream, short jumps forward skip ahead in it, and only a jump back or
// far ahead opens it again: a zip's directory and its entries, read in
// order, cost a handful of opens rather than one per read.
type StreamAt struct {
	size int64
	open func(offset int64) (io.ReadCloser, error)

	mu  sync.Mutex
	rc  io.ReadCloser
	br  *bufio.Reader
	pos int64
}

// skipAhead is how far forward a read may be and still continue the open
// stream (reading and dropping the gap) rather than opening it again.
const skipAhead = 256 << 10

// NewStreamAt reads a file of size bytes that open opens at an offset.
func NewStreamAt(size int64, open func(offset int64) (io.ReadCloser, error)) *StreamAt {
	return &StreamAt{size: size, open: open}
}

// Size is the file's size.
func (s *StreamAt) Size() int64 { return s.size }

// ReadAt reads len(p) bytes at off (io.ReaderAt; safe for concurrent use,
// one read at a time).
func (s *StreamAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, ErrDamaged
	}
	if off >= s.size {
		return 0, io.EOF
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rc != nil && off > s.pos && off-s.pos <= skipAhead {
		if _, err := s.br.Discard(int(off - s.pos)); err == nil {
			s.pos = off
		}
	}
	if s.rc == nil || off != s.pos {
		if s.rc != nil {
			s.rc.Close()
		}
		rc, err := s.open(off)
		if err != nil {
			s.rc = nil
			return 0, err
		}
		s.rc, s.pos = rc, off
		if s.br == nil {
			s.br = bufio.NewReaderSize(rc, 64<<10)
		} else {
			s.br.Reset(rc)
		}
	}
	want := p
	if left := s.size - off; int64(len(want)) > left {
		want = want[:left]
	}
	n, err := io.ReadFull(s.br, want)
	s.pos += int64(n)
	if err == nil && len(want) < len(p) {
		err = io.EOF
	}
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	return n, err
}

// Close lets go of the open stream.
func (s *StreamAt) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rc == nil {
		return nil
	}
	err := s.rc.Close()
	s.rc = nil
	return err
}
