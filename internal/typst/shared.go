package typst

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hearth/internal/fault"
)

// Fonts for everyone (docs/typst-v2.md, step 7): fonts an admin adds
// beside the bundled set, used by every document's preview and export
// (after the bundled fonts, before a person's own). Each is kept as
// <SharedFonts>/<name>/<name>: one font a folder, so typst reads them in
// the order of their names, as the preview adds them.

// MaxSharedFont is the largest font an admin adds (a CJK font is 16 MB).
const MaxSharedFont = 64 << 20

// ErrSharedOff: no folder for fonts for everyone is set.
var ErrSharedOff = fault.New(503, "shared_fonts_off", "Fonts for everyone are not set up on this server")

// sharedPath is a shared font's file, or "" when name is not a plain
// font file name.
func (e *Engine) sharedPath(name string) string {
	if e == nil || e.cfg.SharedFonts == "" || name == "" || strings.ContainsAny(name, "/\\\x00") || strings.HasPrefix(name, ".") || !IsFontFile(name) || len(name) > 200 {
		return ""
	}
	return filepath.Join(e.cfg.SharedFonts, name, name)
}

// AddSharedFont keeps data as the font name for everyone (replacing one
// of that name). It must read as a font, as typst would read it.
func (e *Engine) AddSharedFont(name string, data []byte) error {
	if e == nil || e.cfg.SharedFonts == "" {
		return ErrSharedOff
	}
	p := e.sharedPath(name)
	if p == "" {
		return fault.Invalid("font_name", "A font file's name ends in .ttf, .otf, .ttc or .otc")
	}
	if len(data) > MaxSharedFont {
		return fault.New(413, "too_large", fmt.Sprintf("A font is at most %d MB", MaxSharedFont>>20))
	}
	tmp, err := os.MkdirTemp(e.cfg.SharedFonts, ".adding-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, name), data, 0o644); err != nil {
		return err
	}
	if _, err := readFont(filepath.Join(tmp, name)); err != nil {
		return fault.Invalid("not_a_font", "That file is not a font typst can read")
	}
	_ = os.RemoveAll(filepath.Dir(p))
	return os.Rename(tmp, filepath.Dir(p))
}

// RemoveSharedFont removes a font for everyone.
func (e *Engine) RemoveSharedFont(name string) error {
	p := e.sharedPath(name)
	if p == "" {
		return ErrSharedOff
	}
	return os.RemoveAll(filepath.Dir(p))
}

// SharedFont is a font for everyone's bytes (for the preview).
func (e *Engine) SharedFont(name string) ([]byte, error) {
	p := e.sharedPath(name)
	if p == "" {
		return nil, fault.New(404, "not_found", "No such font")
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, fault.New(404, "not_found", "No such font")
	}
	return data, err
}
