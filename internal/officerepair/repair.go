// Package officerepair makes a working copy of a damaged office file:
// Word, Excel and PowerPoint (.docx, .xlsx, .pptx and their macro and
// template forms) and OpenDocument (.odt, .ods, .odp). The original is
// never touched: Repair reads bytes and returns new ones, and the caller
// saves them beside the original as "name (repaired).docx".
//
// The steps, cheapest first (docs/decisions.md, "Repairing office
// files"):
//
//  1. The zip (salvage.go): the parts are read through the zip's
//     directory, or found by their local headers when the directory is
//     gone; a part whose data broke keeps its good beginning.
//  2. The package (package.go, xmlfix.go): each XML part is read
//     leniently, keeping every element and every word that still reads;
//     the content types and the relationships are rebuilt from the parts
//     that are there; references to parts that are gone (pictures,
//     charts, slides) are removed with what holds them.
//
// The office engine's converter (x2t) and LibreOffice are not steps: on
// the damage corpus they recover less than steps 1 and 2 (x2t opens an
// unreadable spreadsheet as a CSV of the zip's raw bytes), and x2t run
// after them changes nothing. They are the yardstick instead:
// scripts/officerepair-compare.sh runs both over the corpus, and every
// repaired copy is read by x2t with all its text (docs/decisions.md).
//
// Each step is timed (Report.Steps), and the report lists what could not
// be kept in plain words ("1 picture missing").
//
// Everything here is pure Go over memory with hard limits (Limits): no
// file is written, no name from the file becomes a path, no entity is
// expanded, and every loop moves forward through its input, so damaged
// or crafted input costs at most its limits and never hangs.
package officerepair

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// Limits bound one repair.
type Limits struct {
	// MaxInput is the largest file taken (bytes).
	MaxInput int64
	// MaxPart is the largest single part after inflating (bytes).
	MaxPart int64
	// MaxTotal is the most all parts may come to after inflating.
	MaxTotal int64
	// MaxParts is the most entries a package may have.
	MaxParts int
	// MaxDepth is the deepest XML nesting taken.
	MaxDepth int
}

// DefaultLimits suit any real document: a book-length .docx or a
// 500,000-row sheet fits; a zip bomb or a crafted part does not.
var DefaultLimits = Limits{
	MaxInput: 256 << 20,
	MaxPart:  256 << 20,
	MaxTotal: 768 << 20,
	MaxParts: 20000,
	MaxDepth: 512,
}

// Refusals.
var (
	// ErrTooLarge: over a limit (a size, a count or the total).
	ErrTooLarge = errors.New("officerepair: too large to repair")
	// ErrNotOffice: nothing of an office package could be found.
	ErrNotOffice = errors.New("officerepair: not an office file")
	// ErrNoContent: the main part could not be recovered at all.
	ErrNoContent = errors.New("officerepair: nothing could be recovered")
	// ErrTooDeep: XML nested past Limits.MaxDepth.
	ErrTooDeep = errors.New("officerepair: nested too deeply")
	// ErrEncrypted: a password-protected file (an encrypted OOXML file is
	// not a zip but a compound file); repairing cannot open it.
	ErrEncrypted = errors.New("officerepair: the file is protected by a password")
)

// Kind is the kind of document.
type Kind string

// The kinds.
const (
	Word       Kind = "document"
	Excel      Kind = "spreadsheet"
	PowerPoint Kind = "presentation"
	ODText     Kind = "odt"
	ODSheet    Kind = "ods"
	ODSlides   Kind = "odp"
)

// Step is one step's outcome.
type Step struct {
	// Name: "zip" or "package".
	Name string `json:"name"`
	// Changed says whether the step had to change anything.
	Changed bool `json:"changed"`
	// Took is how long it ran.
	Took time.Duration `json:"took"`
	// Note is a short internal remark (for logs and measuring), not for
	// people.
	Note string `json:"note,omitempty"`
}

// Report says what was done and what was lost.
type Report struct {
	Kind Kind `json:"kind"`
	// Steps in the order they ran.
	Steps []Step `json:"steps"`
	// Lost lists, in plain words, what the copy does not have.
	Lost []string `json:"lost"`
	// Intact: nothing needed repairing; the copy is the same document
	// written again.
	Intact bool `json:"intact"`
}

// Options are one repair's settings.
type Options struct {
	Limits Limits
	// Name is the file's name, for its kind when the content does not
	// say (a .dotx is a template, a .docm keeps its macros).
	Name string
}

// Repair returns a repaired copy of src and what was done.
func Repair(ctx context.Context, src []byte, opt Options) ([]byte, Report, error) {
	if opt.Limits.MaxInput == 0 {
		opt.Limits = DefaultLimits
	}
	var rep Report
	if bytes.HasPrefix(src, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		// A compound file: an encrypted OOXML file, or an old binary
		// .doc/.xls/.ppt, neither of which this repairs.
		return nil, rep, ErrEncrypted
	}

	t := time.Now()
	sal, err := salvage(bytes.NewReader(src), int64(len(src)), opt.Limits)
	if err != nil {
		return nil, rep, err
	}
	rep.Steps = append(rep.Steps, Step{Name: "zip", Changed: !sal.directory || sal.badEntries > 0, Took: time.Since(t),
		Note: fmt.Sprintf("%d parts, %d damaged, directory %v", len(sal.parts), sal.badEntries, sal.directory)})

	t = time.Now()
	pkg, err := newPackage(sal.parts, opt.Name, opt.Limits)
	if err != nil {
		return nil, rep, err
	}
	rep.Kind = pkg.kind
	if err := pkg.repair(ctx); err != nil {
		return nil, rep, err
	}
	out, err := pkg.write()
	if err != nil {
		return nil, rep, err
	}
	rep.Steps = append(rep.Steps, Step{Name: "package", Changed: pkg.changed, Took: time.Since(t), Note: pkg.note()})
	rep.Lost = pkg.lost()
	rep.Intact = sal.directory && sal.badEntries == 0 && !pkg.changed

	return out, rep, nil
}

// RepairedName is the copy's name: "Report.docx" becomes "Report
// (repaired).docx".
func RepairedName(name string) string {
	ext := path.Ext(name)
	return strings.TrimSuffix(name, ext) + " (repaired)" + ext
}

// Repairable says whether a file of this name is one Repair takes.
func Repairable(name string) bool {
	_, ok := extKinds[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]
	return ok
}
