package pdfengine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/image/font/sfnt"

	"hearth/internal/fault"
)

// ServerFont is one complete face in Config.ServerFontsDir, as the
// browser's text editor sees it: enough names to choose which faces a
// block's fonts need (the engine's own rule, pdf/text's
// server_faces_wanted, decides), and the hash that addresses its file.
type ServerFont struct {
	Family     string `json:"family"`
	Style      string `json:"style"`
	PostScript string `json:"postscript"`
	// SHA256 of the file: its address (/pdf/server-fonts/{sha256}), so a
	// changed file is a new address and the old one can be cached for good.
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	file   string
}

// serverFonts is the folder's index, read once on first use: the folder
// changes only with a deploy, which restarts Hearth.
type serverFonts struct {
	once  sync.Once
	fonts []ServerFont
}

// maxServerFonts and maxServerFont bound what the index reads, as the
// engine does (PdfCraft's server_faces: 512 files, 16 MiB each).
const (
	maxServerFonts = 512
	maxServerFont  = 16 << 20
)

// ErrNoServerFont answers for a hash the folder does not hold.
var ErrNoServerFont = fault.New(404, "pdf_font_unknown", "This server has no such font")

// ServerFonts lists the complete faces the engine may embed in edits
// (nil when none is configured or the engine is off), in file-name order.
func (e *Engine) ServerFonts() []ServerFont {
	if e == nil || e.cfg.ServerFontsDir == "" {
		return nil
	}
	e.serverFonts.once.Do(func() { e.serverFonts.fonts = readServerFonts(e.cfg.ServerFontsDir) })
	return e.serverFonts.fonts
}

// OpenServerFont opens the face whose file hashes to sha256: only a file
// the index listed, never a path from the request.
func (e *Engine) OpenServerFont(sha string) (*os.File, ServerFont, error) {
	for _, f := range e.ServerFonts() {
		if f.SHA256 == sha {
			r, err := os.Open(f.file)
			if err != nil {
				return nil, ServerFont{}, ErrNoServerFont
			}
			return r, f, nil
		}
	}
	return nil, ServerFont{}, ErrNoServerFont
}

// readServerFonts indexes the top of dir: .ttf and .otf files that parse
// as one face with a family name. A file that does not is left out here,
// as the engine leaves it out.
func readServerFonts(dir string) []ServerFont {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []ServerFont
	for _, en := range entries {
		ext := strings.ToLower(filepath.Ext(en.Name()))
		if en.IsDir() || (ext != ".ttf" && ext != ".otf") || len(out) == maxServerFonts {
			continue
		}
		path := filepath.Join(dir, en.Name())
		data, err := readCapped(path, maxServerFont)
		if err != nil {
			continue
		}
		f, err := faceNames(data)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		f.SHA256, f.Size, f.file = hex.EncodeToString(sum[:]), int64(len(data)), path
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b ServerFont) int { return strings.Compare(a.file, b.file) })
	return out
}

func readCapped(path string, limit int64) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("not a font file of a usable size")
	}
	return os.ReadFile(path)
}

// faceNames reads family and style (the typographic names first, as the
// engine does) and the PostScript name.
func faceNames(data []byte) (ServerFont, error) {
	f, err := sfnt.Parse(data)
	if err != nil {
		return ServerFont{}, err
	}
	var buf sfnt.Buffer
	name := func(ids ...sfnt.NameID) string {
		for _, id := range ids {
			if s, err := f.Name(&buf, id); err == nil && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	out := ServerFont{
		Family:     name(sfnt.NameIDTypographicFamily, sfnt.NameIDFamily),
		Style:      name(sfnt.NameIDTypographicSubfamily, sfnt.NameIDSubfamily),
		PostScript: name(sfnt.NameIDPostScript),
	}
	if out.Family == "" {
		return ServerFont{}, errors.New("no family name")
	}
	if out.Style == "" {
		out.Style = "Regular"
	}
	return out, nil
}
