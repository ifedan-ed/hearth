package preview

import (
	"bufio"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"golang.org/x/sys/unix"

	"hearth/internal/pdfpage"
)

// The PDF process: PDFium, compiled to WebAssembly, in a child of the
// server that reads PDFs and nothing else. The server's side is
// pdfprocess.go.
//
// It is Hearth's own program started with workerArg. Work comes on stdin
// and answers go to stdout, both as gob values, one side at a time: a
// pdfWork, then from here either something wanted (a part of the file, or
// what to do after a page), which the server answers, or the end of the
// work. The file never comes whole: the process asks for the parts PDFium
// wants. It has no other way to anything: no file but PDFium's compiled
// code, no network, no environment.

// workerArg, Hearth's first argument, makes it a PDF process.
const workerArg = "pdf-process"

// init becomes the PDF process, before the packages above this one start
// and before main: a program's start, and its memory, are then little more
// than PDFium's own. It also lets every program that reads PDFs (a test's,
// the scripts') start itself this way, with nothing to register.
func init() {
	if len(os.Args) == 4 && os.Args[1] == workerArg {
		os.Exit(pdfProcess(os.Args[2] == "compile", os.Args[3]))
	}
}

const (
	// pdfMemoryMB is the memory one PDF process may take, as for the other
	// engines, pdfiumMB of it PDFium's: past that the PDF fails, past the
	// whole the process ends, and with it the one PDF.
	pdfMemoryMB = 2048
	pdfiumMB    = 1536
	// A file is read in blocks of pdfBlock, the latest pdfBlocks of them
	// kept (16 MB), whatever its size. Small blocks, as PDFium reads every
	// page's dictionary up to the page asked for: a few hundred bytes each,
	// scattered through the file between the pages' pictures. A picture is
	// still one read (Blocks).
	pdfBlock  = 16 << 10
	pdfBlocks = 1024
	// workerRests: after so long without work the process gives back the
	// memory its last PDF took.
	workerRests = 2 * time.Second
)

// The kinds of work.
const (
	workDraw    = "draw"
	workOutline = "outline"
	workPages   = "pages"
	workFigures = "figures"
	workAlone   = "alone"
)

// pdfWork is one piece of work on one PDF.
type pdfWork struct {
	Kind string
	// Size is the file's.
	Size int64
	// draw: the box to fit, and the JPEG quality.
	Width, Height, Quality int
	// pages: From to To, laid out or plain, and whether From's pictures are
	// wanted (the next page's: pageReply); figures: Pages, from its From-th
	// on; alone: From.
	From, To      int
	Laid, Figures bool
	Pages         []int
	// Handles is pdfpage.HandleBudget, which a test lowers.
	Handles int
}

// pdfAnswer is what the process says: one of Ask, Page and the end.
type pdfAnswer struct {
	// Ask: so many bytes of the file are wanted, from Off on. The server
	// answers with a pdfBytes and then the bytes.
	Ask int
	Off int64
	// Page is a page done; the server answers with a pageReply.
	Page *pdfPage
	// The end: what came of the work, or why nothing did.
	Count       int
	Outline     []OutlineEntry
	Data        []byte
	Type        string
	Unsupported bool
	Err         string
	// Next, when set, is where the same work goes on, on the file opened
	// again (pdfEngine.pages), and Figures the wish for that page.
	Next    int
	Figures bool
}

// pdfPage is one page's text and pictures.
type pdfPage struct {
	Page    int
	Text    string
	Figures []PageFigure
}

// pageReply says how to go on after a page: not at all, or with the next
// page's pictures too.
type pageReply struct{ Stop, Figures bool }

// pdfBytes comes before the bytes asked for; not OK: they could not be read.
type pdfBytes struct{ OK bool }

// pdfProcess is the process's whole life. compile only fills the folder
// cache with PDFium's compiled code, for the processes after it.
func pdfProcess(compile bool, cache string) int {
	if err := boundMemory(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if compile {
		// It runs, whatever becomes of the compiling (pdfProcs.compile).
		fmt.Print(workerArg)
	}
	e, err := newPDFEngine(cache)
	if err != nil && !compile && cache != "" {
		e, err = newPDFEngine("")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if compile {
		return 0
	}
	in := bufio.NewReader(os.Stdin)
	s := &pdfServer{in: in, dec: gob.NewDecoder(in), enc: gob.NewEncoder(os.Stdout)}
	// Ready.
	if s.enc.Encode(pdfAnswer{}) != nil {
		return 1
	}
	for {
		rest := time.AfterFunc(workerRests, debug.FreeOSMemory)
		var w pdfWork
		err := s.dec.Decode(&w)
		rest.Stop()
		if err != nil {
			return 0 // the server is gone
		}
		if s.enc.Encode(s.work(e, &w)) != nil {
			return 1
		}
	}
}

// boundMemory holds the process to pdfMemoryMB, by the kernel, and has Go
// tidy up before it gets there. By the address space (RLIMIT_AS), not by
// RLIMIT_DATA as the jail's engines: Go writes its heap's mappings over its
// own reservations, and those the kernel lets past RLIMIT_DATA. goReserves
// is what Go maps and never fills (1,283 MB at rest). No core file: it
// would be somebody's document.
func boundMemory() error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil || raceOn {
		return err
	}
	const goReserves = 1408
	const most = (pdfMemoryMB + goReserves) << 20
	debug.SetMemoryLimit((pdfMemoryMB - pdfiumMB) << 20 / 4 * 3)
	return unix.Setrlimit(unix.RLIMIT_AS, &unix.Rlimit{Cur: most, Max: most})
}

// pdfiumMemory is the memory PDFium works in, mapped at its full size once:
// what is not touched costs nothing. As a slice of Go's it would be copied
// whenever it grows, and the copies left behind count against the bound: of
// 2 GB PDFium got 350 MB.
type pdfiumMemory []byte

func mapPDFium(_, _ uint64) experimental.LinearMemory {
	b, err := unix.Mmap(-1, 0, pdfiumMB<<20, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON|unix.MAP_NORESERVE)
	if err != nil {
		panic(fmt.Sprintf("preview: pdfium's memory: %v", err)) // the process's end
	}
	return pdfiumMemory(b)
}

// Reallocate implements experimental.LinearMemory; nil is "no more", which
// ends the PDF.
func (m pdfiumMemory) Reallocate(size uint64) []byte {
	if size > uint64(len(m)) {
		return nil
	}
	return m[:size:size]
}

// Free implements experimental.LinearMemory.
func (m pdfiumMemory) Free() { _ = unix.Munmap(m) }

// pdfEngine is PDFium, compiled. Each PDF gets an instance of its own, so
// one leaves nothing behind for the next.
type pdfEngine struct{ pool pdfium.Pool }

// newPDFEngine compiles PDFium, or reads what an earlier process compiled
// into the folder cache ("": none).
func newPDFEngine(cache string) (*pdfEngine, error) {
	// The library's own features.
	cfg := wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling)
	if cache != "" {
		c, err := wazero.NewCompilationCacheWithDir(cache)
		if err != nil {
			return nil, fmt.Errorf("preview: pdfium's compiled code: %w", err)
		}
		cfg = cfg.WithCompilationCache(c)
	}
	ctx := experimental.WithCompilationWorkers(context.Background(), runtime.GOMAXPROCS(0))
	pool, err := webassembly.Init(webassembly.Config{
		Context: experimental.WithMemoryAllocator(ctx, experimental.MemoryAllocatorFunc(mapPDFium)),
		MinIdle: 0, MaxIdle: 1, MaxTotal: 1,
		// No file system at all (the library would mount / by default).
		FSConfig:      wazero.NewFSConfig(),
		RuntimeConfig: cfg,
		Stdout:        io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		return nil, fmt.Errorf("preview: pdfium: %w", err)
	}
	return &pdfEngine{pool}, nil
}

// open opens a PDF on an instance of its own and calls fn with both and the
// page count.
func (e *pdfEngine) open(r io.ReadSeeker, size int64, fn func(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, pages int) error) error {
	inst, err := e.pool.GetInstanceWithContext(context.Background())
	if err != nil {
		return fmt.Errorf("preview: pdfium: %w", err)
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{FileReader: r, FileReaderSize: size})
	if err != nil {
		return ErrUnsupported
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	n, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return fmt.Errorf("preview: pdf pages: %w", err)
	}
	return fn(inst, doc.Document, n.PageCount)
}

// pdfServer is the process's side of the pipes.
type pdfServer struct {
	in  *bufio.Reader
	dec *gob.Decoder
	enc *gob.Encoder
}

// work does one piece of work and gives its end.
func (s *pdfServer) work(e *pdfEngine, w *pdfWork) (a pdfAnswer) {
	pdfpage.HandleBudget = w.Handles
	r, _ := Blocks(askedFile{s, w.Size}, pdfBlock, pdfBlocks).Open(context.Background())
	err := e.open(r, w.Size, func(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, pages int) (err error) {
		a.Count = pages
		switch w.Kind {
		case workDraw:
			a.Data, a.Type, err = e.draw(inst, doc, w.Width, w.Height, w.Quality)
		case workOutline:
			a.Outline = e.outline(inst, doc)
		case workPages:
			a.Next, err = e.pages(inst, doc, pages, w, s.page)
			a.Figures = w.Figures
		case workFigures:
			a.Next, err = e.figures(inst, doc, pages, w, s.page)
		case workAlone:
			a.Data, err = e.pageAlone(inst, doc, w.From, pages)
		default:
			err = fmt.Errorf("preview: no such work: %q", w.Kind)
		}
		return err
	})
	if err != nil {
		a.Unsupported, a.Err = errors.Is(err, ErrUnsupported), err.Error()
	}
	return a
}

// page hands the server a page and hears how to go on.
func (s *pdfServer) page(p pdfPage) (reply pageReply, err error) {
	if err = s.enc.Encode(pdfAnswer{Page: &p}); err == nil {
		err = s.dec.Decode(&reply)
	}
	return reply, err
}

// askedFile is the file as a Source that asks the server for every read;
// Blocks keeps the reads few.
type askedFile struct {
	s    *pdfServer
	size int64
}

func (f askedFile) Size() int64 { return f.size }

func (f askedFile) Open(context.Context) (io.ReadSeekCloser, error) {
	return struct {
		*io.SectionReader
		io.Closer
	}{io.NewSectionReader(f, 0, f.size), io.NopCloser(nil)}, nil
}

// ReadAt asks for the bytes at off; never past the end (io.SectionReader).
func (f askedFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.s.enc.Encode(pdfAnswer{Ask: len(p), Off: off}); err != nil {
		return 0, err
	}
	var b pdfBytes
	if err := f.s.dec.Decode(&b); err != nil {
		return 0, err
	}
	if !b.OK {
		return 0, errors.New("preview: the file could not be read")
	}
	return io.ReadFull(f.s.in, p)
}
