package files

import (
	"path"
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

// contentLabel is the proposal's label for a file's content: Markdown is
// drawn formatted ("Text", create_file's MarkdownFields), the rest as
// written ("Content").
func contentLabel(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return "Text"
	}
	return "Content"
}
