package office

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"hearth/internal/db/store"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/theming"
)

// The folder Hearth shares with the Hearth Office container (SharedDir):
//
//	themes/hearth-light.json, themes/hearth-dark.json
//	    the editor's colour themes, made from Hearth's theming; the
//	    container serves its themes folder (mounted at .../themes/hearth)
//	    within five minutes of a change, with no restart.
//	fonts/<name>
//	    the admins' extra fonts; the container rebuilds its font list from
//	    them when it starts.

// writeThemes writes the editor's two theme files when Hearth's primary
// colour differs from what was last written. Failures are logged: the
// editor then keeps the previous colours.
func (s *Service) writeThemes(ctx context.Context) {
	if s.shared == "" || s.theming == nil {
		return
	}
	inst, err := s.theming.Effective(ctx, 0)
	if err != nil {
		return
	}
	s.setMu.Lock()
	same := s.themeFor == inst.Primary
	s.setMu.Unlock()
	if same {
		return
	}
	p := theming.PaletteOf(inst.Primary)
	dir := filepath.Join(s.shared, "themes")
	for name, t := range map[string]any{"hearth-light.json": lightTheme(p), "hearth-dark.json": darkTheme(p)} {
		b, _ := json.MarshalIndent(t, "", "  ")
		if err := writeAtomic(dir, name, b); err != nil {
			s.log.WarnContext(ctx, "office: theme file not written", "err", err)
			return
		}
	}
	s.setMu.Lock()
	s.themeFor = inst.Primary
	s.setMu.Unlock()
}

// lightTheme maps Hearth's light tokens (web/src/styles.css, the palette
// from internal/theming) onto the editor's named colours. The editor's
// header (its tabs and title row) is a neutral surface with dark text and
// the primary colour only as the open tab's underline: painted in the
// primary colour it made a second blue bar under Hearth's own header
// (AGENTS.md, "Surfaces").
func lightTheme(p theming.Palette) map[string]any {
	return map[string]any{"name": "Hearth light", "id": "theme-hearth-light", "type": "light", "colors": map[string]string{
		"toolbar-header-document": "#f3f3f3", "toolbar-header-spreadsheet": "#f3f3f3", "toolbar-header-presentation": "#f3f3f3",
		"text-toolbar-header": "#222222", "icon-toolbar-header": "#444444",
		"highlight-header-button-hover": "#e6e6e6", "highlight-header-button-pressed": "#dbdbdb",
		"highlight-header-tab-underline-document": p.Accent, "highlight-header-tab-underline-spreadsheet": p.Accent,
		"highlight-header-tab-underline-presentation": p.Accent,
		"highlight-toolbar-tab-underline-document":    p.Accent, "highlight-toolbar-tab-underline-spreadsheet": p.Accent,
		"highlight-toolbar-tab-underline-presentation": p.Accent,
		// One's own initials, on a circle of icon-toolbar-header.
		"text-toolbar-header-on-background-document": "#ffffff", "text-toolbar-header-on-background-spreadsheet": "#ffffff",
		"text-toolbar-header-on-background-presentation": "#ffffff",
		"background-normal": "#ffffff", "background-toolbar": "#ffffff", "background-toolbar-additional": "#f5f5f5",
		"background-primary-dialog-button": p.Accent, "background-accent-button": p.Accent,
		"highlight-button-hover": p.AccentSoft, "highlight-button-pressed": p.AccentSoftHover, "highlight-button-pressed-hover": p.AccentSoftHover,
		"highlight-primary-dialog-button-hover": p.AccentHover,
		"border-toolbar":                        "#dbdbdb", "border-divider": "#ededed", "border-regular-control": "#dbdbdb", "border-control-focus": p.Accent,
		"text-normal": "#222222", "text-link": p.Accent, "canvas-background": "#f5f5f5",
	}}
}

// darkTheme is the same for Hearth's dark tokens.
func darkTheme(p theming.Palette) map[string]any {
	return map[string]any{"name": "Hearth dark", "id": "theme-hearth-dark", "type": "dark", "colors": map[string]string{
		"toolbar-header-document": "#171717", "toolbar-header-spreadsheet": "#171717", "toolbar-header-presentation": "#171717",
		"highlight-header-tab-underline-document": p.DarkAccent, "highlight-header-tab-underline-spreadsheet": p.DarkAccent,
		"highlight-header-tab-underline-presentation": p.DarkAccent,
		"highlight-toolbar-tab-underline-document":    p.DarkAccent, "highlight-toolbar-tab-underline-spreadsheet": p.DarkAccent,
		"highlight-toolbar-tab-underline-presentation": p.DarkAccent,
		"background-normal":                            "#171717", "background-toolbar": "#171717", "background-toolbar-additional": "#292929",
		"background-primary-dialog-button": p.Brand, "background-accent-button": p.Brand,
		"highlight-button-hover": p.DarkAccentSoft, "highlight-button-pressed": p.DarkAccentSoftHover, "highlight-button-pressed-hover": p.DarkAccentSoftHover,
		"highlight-primary-dialog-button-hover": p.DarkAccent,
		"border-toolbar":                        "#3b3b3b", "border-divider": "#292929", "border-regular-control": "#3b3b3b", "border-control-focus": p.Brand,
		"text-normal": "#ebebeb", "text-link": p.DarkAccent, "canvas-background": "#0f0f0f",
	}}
}

// writeAtomic writes dir/name through a temporary file and a rename, so
// the engine never reads half a file.
func writeAtomic(dir, name string, b []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

// Font is an extra font as the admin screen lists it.
type Font struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func fontKey(id int64) string { return "office/fonts/" + itoa(id) }

// fontExts are the font files the engines read.
var fontExts = []string{".ttf", ".otf", ".ttc"}

// isFont checks a font file's first bytes (TrueType, OpenType, a
// collection), so nothing else lands in the engine's font folder.
func isFont(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch string(b[:4]) {
	case "\x00\x01\x00\x00", "OTTO", "ttcf", "true":
		return true
	}
	return false
}

// Fonts lists the extra fonts.
func (s *Service) Fonts(ctx context.Context) ([]Font, error) {
	rows, err := s.q.ListOfficeFonts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Font, 0, len(rows))
	for _, r := range rows {
		out = append(out, Font{ID: r.ID, Name: r.Name, Size: r.Size})
	}
	return out, nil
}

// AddFont stores an uploaded font and copies it to the shared folder.
func (s *Service) AddFont(ctx context.Context, name string, body []byte) (Font, error) {
	name = strings.TrimSpace(path.Base("/" + name))
	if !contains(fontExts, strings.ToLower(path.Ext(name))) || !validName(name) || !isFont(body) {
		return Font{}, fault.Invalid("bad_font", "A font is a .ttf, .otf or .ttc file")
	}
	if len(body) > maxTemplate {
		return Font{}, fault.Invalid("bad_font", "A font is at most 20 MB")
	}
	row, err := s.q.AddOfficeFont(ctx, store.AddOfficeFontParams{Name: name, Size: int64(len(body))})
	if err != nil {
		return Font{}, fault.Conflict("font_exists", "A font with this name is already there")
	}
	if err := s.storeBlob(ctx, fontKey(row.ID), body); err != nil {
		_ = s.q.DeleteOfficeFont(ctx, row.ID)
		return Font{}, err
	}
	if s.shared != "" {
		if err := writeAtomic(filepath.Join(s.shared, "fonts"), name, body); err != nil {
			s.log.WarnContext(ctx, "office: font not copied to the engine's folder", "err", err)
		}
	}
	return Font{ID: row.ID, Name: row.Name, Size: row.Size}, nil
}

// DeleteFont removes an extra font.
func (s *Service) DeleteFont(ctx context.Context, id int64) error {
	row, err := s.q.GetOfficeFont(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return files.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.q.DeleteOfficeFont(ctx, id); err != nil {
		return err
	}
	_ = s.files.Primary().Remove(ctx, fontKey(id))
	if s.shared != "" {
		_ = os.Remove(filepath.Join(s.shared, "fonts", row.Name))
	}
	return nil
}

// fontFile opens a stored font, to copy it into the shared folder.
func (s *Service) fontFile(ctx context.Context, id int64) (io.ReadCloser, Font, error) {
	row, err := s.q.GetOfficeFont(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Font{}, files.ErrNotFound
	}
	if err != nil {
		return nil, Font{}, err
	}
	r, err := s.files.Primary().Read(ctx, fontKey(id), 0, -1)
	return r, Font{ID: row.ID, Name: row.Name, Size: row.Size}, err
}

// SyncShared brings the shared folder in line at start: the theme files,
// and the fonts folder holding exactly the stored fonts.
func (s *Service) SyncShared(ctx context.Context) error {
	if s.shared == "" {
		return nil
	}
	s.writeThemes(ctx)
	fonts, err := s.Fonts(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.shared, "fonts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, f := range fonts {
		want[f.Name] = true
		if st, err := os.Stat(filepath.Join(dir, f.Name)); err == nil && st.Size() == f.Size {
			continue
		}
		r, _, err := s.fontFile(ctx, f.ID)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return err
		}
		if err := writeAtomic(dir, f.Name, b); err != nil {
			return err
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !want[e.Name()] {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	return nil
}
