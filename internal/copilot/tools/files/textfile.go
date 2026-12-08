package files

import (
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"hearth/internal/copilot/tool"
	filesvc "hearth/internal/files"
	"hearth/internal/svgsafe"
)

// What the Copilot writes as text (create_file, edit_file). Any kind of
// text file may be written: Markdown, plain text, HTML, CSS, JavaScript,
// Python and every other source language, CSV, JSON, YAML, SVG, LaTeX,
// Typst, a Makefile with no extension at all. The one test is the bytes:
// valid UTF-8 without NUL, so what is written is text whatever its name.
//
// What is refused is a name whose type is a container or media file the
// text would only break: Office documents, PDF, EPUB, archives,
// pictures (SVG apart), audio, video, fonts and programs. Each of those
// is made by its own tool (write_document, make_report, save_figure, the
// Office editor), and the refusal names them so the model can switch.
//
// Writing a file is safe for any of these kinds because of how Files
// serves them: every file is sent with a sandboxing policy (internal/
// httpapi files.go), and an HTML file is shown in a frame with an origin
// of its own and no network (internal/htmlpage), never as a page
// of Hearth's. An SVG is the one kind cleaned on the way in (svgsafe),
// as every SVG Hearth writes is (AGENTS.md, "Pictures and SVG").

// maxText is the largest text file the Copilot writes or edits (2 MB):
// the old and the new text are both held, and a difference worked out,
// in memory; a model writes far less in one call.
const maxText = 2 << 20

// binaryExt are extensions of containers and programs whose type tables
// may not say so (mime.TypeByExtension knows few of them in the image).
var binaryExt = map[string]string{
	".pdf": "a PDF", ".epub": "an EPUB book",
	".docx": "a Word document", ".docm": "a Word document", ".dotx": "a Word template", ".doc": "a Word document",
	".xlsx": "a spreadsheet", ".xlsm": "a spreadsheet", ".xls": "a spreadsheet",
	".pptx": "a presentation", ".pptm": "a presentation", ".ppt": "a presentation",
	".odt": "an OpenDocument file", ".ods": "an OpenDocument file", ".odp": "an OpenDocument file", ".odg": "an OpenDocument file", ".ott": "an OpenDocument file",
	".zip": "an archive", ".gz": "an archive", ".tgz": "an archive", ".bz2": "an archive", ".xz": "an archive", ".zst": "an archive",
	".7z": "an archive", ".rar": "an archive", ".tar": "an archive", ".jar": "an archive", ".apk": "an archive", ".ipa": "an archive",
	".exe": "a program", ".dll": "a program", ".so": "a program", ".dylib": "a program", ".bin": "a program", ".msi": "a program",
	".wasm": "a program", ".class": "a program", ".pyc": "a program", ".o": "a program", ".a": "a program", ".deb": "a package", ".rpm": "a package",
	".dmg": "a disk image", ".iso": "a disk image", ".sqlite": "a database", ".db": "a database",
	".woff": "a font", ".woff2": "a font", ".ttf": "a font", ".otf": "a font",
}

// textKind says whether a file of this name is written as text, and if
// not, what it is and which tool makes it, in words the model corrects
// from.
func textKind(name string) error {
	ext := strings.ToLower(path.Ext(name))
	what := binaryExt[ext]
	if what == "" {
		switch t := filesvc.TypeOf(name); {
		case t == "image/svg+xml":
		case strings.HasPrefix(t, "image/"):
			what = "a picture"
		case strings.HasPrefix(t, "audio/"), strings.HasPrefix(t, "video/"):
			what = "a recording"
		case strings.HasPrefix(t, "font/"):
			what = "a font"
		}
	}
	if what == "" {
		return nil
	}
	return tool.Refuse(name + " would be " + what + ", which is not written as text: Word reports and PDFs come from write_document or make_report, " +
		"pictures from draw_figure (save_figure) or write_svg, presentations from make_presentation; Office files are edited in their editors")
}

// asText checks content written into a file of this name and gives the
// bytes to write: text (UTF-8, no NUL) of at most maxText, an SVG passed
// through svgsafe (report says what it removed).
func asText(name, content string) (string, svgsafe.Report, error) {
	var none svgsafe.Report
	if err := textKind(name); err != nil {
		return "", none, err
	}
	if len(content) > maxText {
		return "", none, tool.Refuse("the text is larger than the 2 MB a file written here may be")
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return "", none, tool.Refuse("the content is not text (it must be UTF-8 without NUL characters)")
	}
	if !isSVG(name) {
		return content, none, nil
	}
	clean, rep, err := svgsafe.Clean([]byte(content))
	if err != nil {
		return "", none, tool.Refuse("the SVG could not be read: " + err.Error())
	}
	return string(clean), rep, nil
}

// isSVG is a name of an SVG drawing.
func isSVG(name string) bool { return strings.EqualFold(path.Ext(name), ".svg") }

// maxDrawn bounds an SVG drawn on its card, which keeps the drawing
// whole (as write_svg's card does, with the same bound); a larger one is
// written all the same, its card giving its size.
const maxDrawn = 512 << 10

// The labels of create_file's content field: a Markdown file's text is
// drawn formatted (MarkdownFields), an SVG as the picture (PictureFields),
// any other file's text as written.
const (
	labelText    = "Text"
	labelDrawing = "Drawing"
	labelContent = "Content"
)

// contentField is the proposal's field for a new file's content (already
// passed through asText, so an SVG is svgsafe's): an SVG is its drawing,
// shown as a picture and never as its text; Markdown is its text; any
// other file its text as written, clipped for the card.
func contentField(name, content string) tool.ActionField {
	switch {
	case isSVG(name) && len(content) > maxDrawn:
		return tool.ActionField{Label: "Size", Value: size(int64(len(content)))}
	case isSVG(name):
		return tool.ActionField{Label: labelDrawing, Value: content}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return tool.ActionField{Label: labelText, Value: tool.Clip(content, 4000)}
	}
	return tool.ActionField{Label: labelContent, Value: tool.Clip(content, 4000)}
}

// redrawn is create_file's Redraw: a card kept from before SVGs were
// drawn holds the drawing's text, clipped, as "Content"; it is shown as
// a card proposed now is, its drawing cleaned again from the arguments
// kept with it (the field's text was cut, so it cannot be drawn).
func redrawn(a tool.Args, fs []tool.ActionField) []tool.ActionField {
	p := cleanPath(a.Str("path"))
	i := slices.IndexFunc(fs, func(f tool.ActionField) bool { return f.Label == labelContent })
	if !isSVG(p) || i < 0 {
		return fs
	}
	content, _, err := asText(path.Base(p), a.Raw("content"))
	if err != nil {
		return fs
	}
	out := slices.Clone(fs)
	out[i] = contentField(p, content)
	return out
}
