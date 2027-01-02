// Package bibfmt reads and writes the reference files people bring to and
// take from Hearth's reference library: RIS, BibTeX and BibLaTeX,
// CSL-JSON, Zotero RDF, EndNote XML, PubMed XML and PubMed's MEDLINE
// text (.nbib); and reads three more that are only ever brought in:
// Refer/BibIX (EndNote's tagged .enw), Web of Science's tagged export
// and CSV lists of references (Zotero's and Scopus's exports and the
// like).
//
// Every format is read into the same record, Entry: the citation as
// CSL-JSON (csl.Item) plus what a library keeps beside it (tags, notes,
// attached files, collections). The mappings between each format's types
// and fields and CSL follow Zotero's own (its RIS, BibTeX, EndNote XML
// and RDF translators, its Refer/BibIX and Web of Science Tagged
// translators and the "csl" section of its schema), because
// those are what people's files were written by and what they expect a
// reference manager to understand; where Zotero loses something CSL can
// hold (a standard, a pamphlet, an "in press" status) the CSL type is
// kept instead. Fields with no CSL home are kept in Entry.Extra under
// "<format>:<field>" so nothing vanishes silently, and the writer of the
// same format writes them back.
//
// Files come from people and the web, so reading is bounded (Limits):
// the reader stops at a size or a count with a clear error or a Problems
// line, never panics, nests no deeper than a fixed bound and never
// fetches anything an XML file names.
package bibfmt

import (
	"errors"
	"fmt"
	"io"

	"hearth/internal/csl"
)

// Format names a reference file format.
type Format string

// The formats Read understands; Write handles all but PubMed's two,
// which only PubMed writes, and the three that are only imported
// (Refer, WoS, CSV).
const (
	RIS        Format = "ris"
	BibTeX     Format = "bibtex"
	BibLaTeX   Format = "biblatex"
	CSLJSON    Format = "csljson"
	ZoteroRDF  Format = "zoterordf"
	EndNoteXML Format = "endnotexml"
	PubMedXML  Format = "pubmedxml"
	// MEDLINE is PubMed's tagged text, saved from PubMed as .nbib.
	MEDLINE Format = "medline"
	// Refer is Refer/BibIX, EndNote's tagged text (.enw).
	Refer Format = "refer"
	// WoS is Web of Science's tagged export (savedrecs.txt, .ciw).
	WoS Format = "wos"
	// CSV is a table of references with a header row.
	CSV Format = "csv"
)

// Entry is one record read or to write.
type Entry struct {
	// Item is the citation; Item.ID is the source's own id or key when it
	// had one.
	Item csl.Item
	// Key is the citation key (BibTeX key, RIS ID, Zotero citation key),
	// "" if none.
	Key string
	// Tags are keywords and tags, trimmed, each once.
	Tags []string
	// Notes are plain text or Markdown; Zotero's HTML notes arrive as
	// simple Markdown (paragraphs, bold, italic, lists, links).
	Notes []string
	// Files are the attachments the export names.
	Files []File
	// Collections are the collection paths the entry is in (Zotero RDF),
	// outermost first: [["Asthma", "Steroids"]].
	Collections [][]string
	// Extra keeps source fields with no CSL home, keyed
	// "<format>:<field>" ("ris:AD", "bibtex:langidopts").
	Extra map[string]string

	// names and kept gather the values of repeated fields while a record
	// is read (addName, keep); settle puts them into Item and Extra.
	names map[string][]csl.Name
	kept  map[string][]string
}

// File is one attachment an export names.
type File struct {
	// Path is relative inside the export ("files/123/paper.pdf"); it is
	// only ever looked up, never used as a path on disk.
	Path string
	// URL is a linked address, for links and remote files.
	URL   string
	Title string
	MIME  string
}

// Limits bound what one Read accepts. A zero field takes its default.
type Limits struct {
	// MaxBytes is the most input read; beyond it Read stops with
	// ErrTooLarge.
	MaxBytes int64
	// MaxEntries is the most records returned; beyond it Read stops and
	// says so in Problems.
	MaxEntries int
	// MaxField is the longest single field kept; a longer one is cut and
	// the cut named in Problems.
	MaxField int
}

// DefaultLimits are 50 MB, 20,000 records and 1 MB a field: a whole
// large library exported at once, with room for long abstracts and notes.
func DefaultLimits() Limits {
	return Limits{MaxBytes: 50 << 20, MaxEntries: 20000, MaxField: 1 << 20}
}

// withDefaults fills the zero fields of l.
func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxBytes <= 0 {
		l.MaxBytes = d.MaxBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = d.MaxEntries
	}
	if l.MaxField <= 0 {
		l.MaxField = d.MaxField
	}
	return l
}

// Result is what Read found.
type Result struct {
	Entries []Entry
	// Problems name what was skipped, cut or guessed, one line each
	// ("record 12: no title"), so a person can see what an import lost.
	Problems []string
	Format   Format
}

// ErrTooLarge is returned when the input is longer than Limits.MaxBytes;
// the entries read before the limit come with it.
var ErrTooLarge = errors.New("the file is larger than the limit")

// ErrUnknownFormat is returned for a format name bibfmt does not know,
// or one it cannot write.
var ErrUnknownFormat = errors.New("unknown reference format")

// Read reads every record of a file in format f. A record that cannot be
// read is skipped and named in Problems; only an input that cannot be
// read at all (or is too large) returns an error, and even then the
// entries before the failure are returned with it.
func Read(f Format, r io.Reader, lim Limits) (Result, error) {
	lim = lim.withDefaults()
	in := newInput(r, lim)
	b := newBuilder(f, lim)
	var err error
	switch f {
	case RIS:
		err = readRIS(in, b)
	case BibTeX, BibLaTeX:
		err = readBibTeX(in, b)
	case CSLJSON:
		err = readCSLJSON(in, b)
	case ZoteroRDF:
		err = readRDF(in, b)
	case EndNoteXML:
		err = readEndNote(in, b)
	case PubMedXML:
		err = readPubMedXML(in, b)
	case MEDLINE:
		err = readMEDLINE(in, b)
	case Refer:
		err = readRefer(in, b)
	case WoS:
		err = readWoS(in, b)
	case CSV:
		err = readCSV(in, b)
	default:
		return Result{Format: f}, fmt.Errorf("%w: %q", ErrUnknownFormat, f)
	}
	if errors.Is(err, errEnough) {
		err = nil
	}
	if in.over {
		err = fmt.Errorf("%w (%d MB)", ErrTooLarge, lim.MaxBytes>>20)
	}
	return b.result(), err
}

// Write writes entries in format f. Output is deterministic: the same
// entries give the same bytes.
func Write(f Format, w io.Writer, entries []Entry) error {
	switch f {
	case RIS:
		return writeRIS(w, entries)
	case BibTeX:
		return writeBibTeX(w, entries, false)
	case BibLaTeX:
		return writeBibTeX(w, entries, true)
	case CSLJSON:
		return writeCSLJSON(w, entries)
	case EndNoteXML:
		return writeEndNote(w, entries)
	case ZoteroRDF:
		return writeRDF(w, entries)
	}
	return fmt.Errorf("%w: cannot write %q", ErrUnknownFormat, f)
}
