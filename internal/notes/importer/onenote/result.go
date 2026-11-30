package onenote

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// Notebook is what the program found (onenote/src/model.rs, the same
// shape): sections with their pages, each page's content as blocks in
// reading order.
type Notebook struct {
	Sections []Section `json:"sections"`
	// Skipped says, in words, what could not be read.
	Skipped []string `json:"skipped"`
	// Warnings are the parser's notes for the server's log.
	Warnings []string `json:"warnings"`
	Blobs    int      `json:"blobs"`
}

// Section is one section; Path is its section groups' names, then its
// own.
type Section struct {
	Path  []string `json:"path"`
	Color string   `json:"color"`
	Pages []Page   `json:"pages"`
}

// Page is one page. ID is OneNote's ({GUID}), which onenote: links name;
// Level is 1 for a page, 2 and 3 for its subpages; times are RFC 3339.
type Page struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Level    int     `json:"level"`
	Created  string  `json:"created"`
	Modified string  `json:"modified"`
	Author   string  `json:"author"`
	Blocks   []Block `json:"blocks"`
}

// Block is one block of a page: T says which (para, table, image, file,
// ink) and which fields are set.
type Block struct {
	T string `json:"t"`

	// para
	Runs    []Run  `json:"runs"`
	Depth   int    `json:"depth"`
	List    string `json:"list"` // "bullet", "ordered" or ""
	Todo    *bool  `json:"todo"` // a to-do box, ticked or not
	Tags    []Tag  `json:"tags"`
	Heading int    `json:"heading"`
	Code    bool   `json:"code"`
	Quote   bool   `json:"quote"`

	// table: rows of cells of blocks
	Rows [][][]Block `json:"rows"`

	// image and file
	Blob int    `json:"blob"`
	Name string `json:"name"`
	Alt  string `json:"alt"`
	Href string `json:"href"`

	// ink: size and strokes in CSS pixels
	W       float64  `json:"w"`
	H       float64  `json:"h"`
	Strokes []Stroke `json:"strokes"`
}

// Tag is a note tag other than a to-do box.
type Tag struct {
	Label string `json:"label"`
	Shape string `json:"shape"`
}

// Run is text with one formatting.
type Run struct {
	Text string `json:"text"`
	B    bool   `json:"b"`
	I    bool   `json:"i"`
	U    bool   `json:"u"`
	S    bool   `json:"s"`
	Sup  bool   `json:"sup"`
	Sub  bool   `json:"sub"`
	HL   bool   `json:"hl"`
	Href string `json:"href"`
}

// Stroke is one pen stroke: colour, width, highlighter, points [x, y].
type Stroke struct {
	C  string       `json:"c"`
	S  float64      `json:"s"`
	HL bool         `json:"hl"`
	P  [][2]float64 `json:"p"`
}

// Result is a finished read: the notebook, and its blobs (pictures and
// attached files) left in a temporary file and read one at a time, so a
// notebook full of pictures is never held in memory whole.
type Result struct {
	Notebook Notebook
	f        *os.File
	blobs    []span
}

type span struct{ off, n int64 }

// open reads the output's layout: the JSON, length first (u32, little
// endian), then each blob, length first.
func open(f *os.File) (*Result, error) {
	bad := func(why string) error {
		return &Error{Code: "damaged", Message: "the reader's output is damaged: " + why}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(f, 1<<16)
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return nil, bad("no header")
	}
	res := &Result{f: f}
	if err := json.NewDecoder(io.LimitReader(r, int64(n))).Decode(&res.Notebook); err != nil {
		return nil, bad(err.Error())
	}
	off := int64(4) + int64(n)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	r.Reset(f)
	for {
		if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, bad("a blob's length")
		}
		res.blobs = append(res.blobs, span{off: off + 4, n: int64(n)})
		off += 4 + int64(n)
		if _, err := r.Discard(int(n)); err != nil {
			return nil, bad("a blob is cut short")
		}
	}
	if len(res.blobs) != res.Notebook.Blobs {
		return nil, bad(fmt.Sprintf("%d blobs, %d announced", len(res.blobs), res.Notebook.Blobs))
	}
	return res, nil
}

// Blob is the i-th picture or file. Empty means the notebook named it but
// held no data for it.
func (r *Result) Blob(i int) ([]byte, error) {
	if i < 0 || i >= len(r.blobs) {
		return nil, fmt.Errorf("onenote: no blob %d", i)
	}
	s := r.blobs[i]
	b := make([]byte, s.n)
	_, err := r.f.ReadAt(b, s.off)
	return b, err
}

// Close removes the temporary file.
func (r *Result) Close() error {
	err := r.f.Close()
	if rerr := os.Remove(r.f.Name()); err == nil {
		err = rerr
	}
	return err
}

// Frame writes one file for ModeFolder: the name's length (u32, little
// endian), the name, the data's length and the data.
func Frame(w io.Writer, name string, data []byte) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(len(name)))
	if _, err := w.Write(b[:]); err != nil {
		return err
	}
	if _, err := io.WriteString(w, name); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(b[:], uint32(len(data)))
	if _, err := w.Write(b[:]); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}
