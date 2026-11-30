package dbcopy

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// The stream is a magic line and then frames: one kind byte, a 4-byte
// big-endian length, the body. JSON frames describe; data frames carry a
// table's COPY bytes in pieces of at most dataFrameMax, ended by an empty
// data frame, so neither side holds a table in memory.
const (
	magic          = "HEARTHDB1\n"
	frameHeader    = 'H'
	frameTable     = 'T'
	frameData      = 'D'
	frameTableEnd  = 'E'
	frameSequences = 'S'
	frameEnd       = 'Z'
	dataFrameMax   = 1 << 20
	// jsonFrameMax bounds a descriptive frame, so a damaged length cannot
	// make the reader allocate gigabytes.
	jsonFrameMax = 64 << 20
)

type frameWriter struct {
	w       *bufio.Writer
	started bool
	err     error
}

func newFrameWriter(w io.Writer) *frameWriter {
	return &frameWriter{w: bufio.NewWriterSize(w, 256<<10)}
}

func (f *frameWriter) frame(kind byte, body []byte) error {
	if f.err != nil {
		return f.err
	}
	if !f.started {
		f.started = true
		if _, f.err = f.w.WriteString(magic); f.err != nil {
			return f.err
		}
	}
	var head [5]byte
	head[0] = kind
	binary.BigEndian.PutUint32(head[1:], uint32(len(body)))
	if _, f.err = f.w.Write(head[:]); f.err != nil {
		return f.err
	}
	if _, f.err = f.w.Write(body); f.err != nil {
		return f.err
	}
	if kind == frameEnd {
		f.err = f.w.Flush()
	}
	return f.err
}

func (f *frameWriter) json(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return f.frame(kind, b)
}

// data returns a writer that cuts what it is given into data frames; Close
// writes the empty frame that ends the table.
func (f *frameWriter) data() *dataWriter { return &dataWriter{f: f} }

type dataWriter struct {
	f   *frameWriter
	buf []byte
}

func (d *dataWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		room := dataFrameMax - len(d.buf)
		take := min(room, len(p))
		d.buf = append(d.buf, p[:take]...)
		p = p[take:]
		if len(d.buf) == dataFrameMax {
			if err := d.f.frame(frameData, d.buf); err != nil {
				return 0, err
			}
			d.buf = d.buf[:0]
		}
	}
	return n, nil
}

func (d *dataWriter) Close() error {
	if len(d.buf) > 0 {
		if err := d.f.frame(frameData, d.buf); err != nil {
			return err
		}
		d.buf = d.buf[:0]
	}
	return d.f.frame(frameData, nil)
}

type frameReader struct {
	r       *bufio.Reader
	started bool
}

func newFrameReader(r io.Reader) *frameReader {
	return &frameReader{r: bufio.NewReaderSize(r, 256<<10)}
}

// ErrDamaged: the stream is not a database copy, or it was cut short.
var ErrDamaged = errors.New("dbcopy: the stream is damaged or cut short")

func (f *frameReader) head() (byte, uint32, error) {
	if !f.started {
		f.started = true
		m := make([]byte, len(magic))
		if _, err := io.ReadFull(f.r, m); err != nil || string(m) != magic {
			return 0, 0, ErrDamaged
		}
	}
	var h [5]byte
	if _, err := io.ReadFull(f.r, h[:]); err != nil {
		return 0, 0, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return h[0], binary.BigEndian.Uint32(h[1:]), nil
}

// next reads a descriptive frame.
func (f *frameReader) next() (byte, []byte, error) {
	kind, n, err := f.head()
	if err != nil {
		return 0, nil, err
	}
	if kind == frameData || n > jsonFrameMax {
		return 0, nil, fmt.Errorf("%w: frame %q of %d bytes where a description belongs", ErrDamaged, kind, n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(f.r, body); err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return kind, body, nil
}

func (f *frameReader) expectJSON(kind byte, v any) error {
	k, body, err := f.next()
	if err != nil {
		return err
	}
	if k != kind {
		return fmt.Errorf("%w: frame %q, want %q", ErrDamaged, k, kind)
	}
	return json.Unmarshal(body, v)
}

// dataReader reads one table's data frames as one stream, ending (EOF) at
// the empty frame.
func (f *frameReader) dataReader() io.Reader { return &dataReader{f: f} }

type dataReader struct {
	f    *frameReader
	left uint32
	done bool
}

func (d *dataReader) Read(p []byte) (int, error) {
	for d.left == 0 {
		if d.done {
			return 0, io.EOF
		}
		kind, n, err := d.f.head()
		if err != nil {
			return 0, err
		}
		if kind != frameData || n > dataFrameMax {
			return 0, fmt.Errorf("%w: frame %q inside a table's data", ErrDamaged, kind)
		}
		if n == 0 {
			d.done = true
			return 0, io.EOF
		}
		d.left = n
	}
	if uint32(len(p)) > d.left {
		p = p[:d.left]
	}
	n, err := d.f.r.Read(p)
	d.left -= uint32(n)
	if err == io.EOF {
		err = fmt.Errorf("%w: data cut short", ErrDamaged)
	}
	return n, err
}
