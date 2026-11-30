package bibfmt

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// Zotero's "Export with files" writes a folder: the .rdf (or .ris, .bib)
// and files/<id>/<name> beside it, which people zip to upload. ReadZip
// reads such a zip: it finds the bibliography, reads it with the usual
// limits and hands back the zip entries the records' files point to.
// Zip names are only ever looked up, never used as paths; names that
// climb out (../), are absolute or hold backslashes are refused. The
// entry count and the declared sizes are bounded before anything is
// read, and archive/zip itself fails a read that inflates past the size
// an entry declares, so a zip bomb that claims to be small cannot grow.

// ErrNoBibliography is returned for a zip holding no reference file.
var ErrNoBibliography = errors.New("the zip holds no reference file")

// zipFilesPerEntry and zipBytesPerLimit bound a zip: at most this many
// entries per record allowed (with room for the bibliography and
// folders), and declared sizes adding up to at most this many times
// MaxBytes (10 GB by default: a library's PDFs).
const (
	zipFilesPerEntry = 4
	zipBytesPerLimit = 200
)

// bibExts are the bibliography files a zip may hold, best first.
var bibExts = []string{".rdf", ".ris", ".bib", ".json", ".xml", ".nbib"}

// ReadZip reads a zipped export. The map is keyed by File.Path as the
// entries name it.
func ReadZip(ra io.ReaderAt, size int64, lim Limits) (Result, map[string]*zip.File, error) {
	lim = lim.withDefaults()
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return Result{}, nil, fmt.Errorf("not a zip that can be read: %w", err)
	}
	if n := len(zr.File); n > zipFilesPerEntry*lim.MaxEntries+64 {
		return Result{}, nil, fmt.Errorf("the zip holds %d files, more than the limit", n)
	}
	var total uint64
	byName := map[string]*zip.File{}
	var refused []string
	var bib *zip.File
	bibRank := len(bibExts)
	for _, f := range zr.File {
		total += f.UncompressedSize64
		if !safeZipName(f.Name) {
			refused = append(refused, f.Name)
			continue
		}
		if f.FileInfo().IsDir() {
			continue
		}
		byName[f.Name] = f
		// The bibliography: the best kind, then the shallowest.
		for rank, ext := range bibExts {
			if strings.EqualFold(path.Ext(f.Name), ext) && !strings.HasPrefix(path.Base(f.Name), ".") {
				if rank < bibRank || rank == bibRank && strings.Count(f.Name, "/") < strings.Count(bib.Name, "/") {
					bib, bibRank = f, rank
				}
				break
			}
		}
	}
	if total > uint64(zipBytesPerLimit)*uint64(lim.MaxBytes) {
		return Result{}, nil, fmt.Errorf("the zip's files add up to more than %d GB", zipBytesPerLimit*lim.MaxBytes>>30)
	}
	if bib == nil {
		return Result{}, nil, ErrNoBibliography
	}
	if bib.UncompressedSize64 > uint64(lim.MaxBytes) {
		return Result{}, nil, fmt.Errorf("%w (%d MB)", ErrTooLarge, lim.MaxBytes>>20)
	}
	head := make([]byte, 4096)
	rc, err := bib.Open()
	if err != nil {
		return Result{}, nil, err
	}
	n, _ := io.ReadFull(rc, head)
	rc.Close()
	f, ok := Detect(bib.Name, head[:n])
	if !ok {
		return Result{}, nil, ErrNoBibliography
	}
	rc, err = bib.Open()
	if err != nil {
		return Result{}, nil, err
	}
	defer rc.Close()
	res, err := Read(f, rc, lim)
	for _, name := range refused {
		res.Problems = append(res.Problems, fmt.Sprintf("zip entry %q refused: its name leaves the folder", name))
	}
	if err != nil {
		return res, nil, err
	}
	// Files are named relative to the bibliography's folder.
	dir := path.Dir(bib.Name)
	files := map[string]*zip.File{}
	for _, e := range res.Entries {
		for _, file := range e.Files {
			if file.Path == "" || !safeZipName(file.Path) {
				continue
			}
			if zf := byName[path.Join(dir, file.Path)]; zf != nil {
				files[file.Path] = zf
			} else if zf := byName[path.Clean(file.Path)]; zf != nil {
				files[file.Path] = zf
			}
		}
	}
	return res, files, nil
}

// safeZipName says whether a name stays inside the folder: relative,
// forward slashes only, no ".." part, no NUL.
func safeZipName(name string) bool {
	if name == "" || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || len(name) > 1 && name[1] == ':' {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}
