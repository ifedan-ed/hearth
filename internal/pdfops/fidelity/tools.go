package fidelity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/draw"
	"image/png"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ToolsImage is the container image with qpdf, pikepdf and poppler
// (scripts/pdftools; scripts/pdftools/build.sh builds it).
const ToolsImage = "hearth-pdftools-test"

// Tools runs the independent tools in one long-lived container that sees
// only dir (read-only) and no network: starting a container per question
// would cost more than the questions.
type Tools struct {
	dir  string
	name string
	n    int // names poppler's pictures
}

// HaveTools says whether Docker and the tools image are there.
func HaveTools() bool {
	return exec.Command("docker", "image", "inspect", ToolsImage).Run() == nil
}

// StartTools starts the container over dir (an absolute path).
func StartTools(dir, name string) (*Tools, error) {
	_ = exec.Command("docker", "rm", "-f", name).Run()
	out, err := exec.Command("docker", "run", "-d", "--rm", "--name", name, "--network", "none",
		"--memory", "2g", "-v", dir+":/w:ro", ToolsImage, "sleep", "infinity").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("fidelity: starting %s: %v: %s", ToolsImage, err, out)
	}
	return &Tools{dir: dir, name: name}, nil
}

// Stop removes the container.
func (t *Tools) Stop() { _ = exec.Command("docker", "rm", "-f", t.name).Run() }

// inside is path as the container sees it (path must be under dir).
func (t *Tools) inside(path string) (string, error) {
	rel, err := filepath.Rel(t.dir, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("fidelity: %s is outside %s", path, t.dir)
	}
	return "/w/" + filepath.ToSlash(rel), nil
}

func (t *Tools) exec(args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	cmd := exec.Command("docker", append([]string{"exec", t.name}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("%v: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// Structure is scripts/pdftools/inspect.py's reading of a file.
type Structure struct {
	Error       string            `json:"error"`
	SHA         string            `json:"sha"`
	Version     string            `json:"version"`
	Encrypted   bool              `json:"encrypted"`
	Linearized  bool              `json:"linearized"`
	Check       QpdfCheck         `json:"check"`
	Info        map[string]string `json:"info"`
	XMP         string            `json:"xmp"`
	Outlines    []string          `json:"outlines"`
	Attachments map[string]string `json:"attachments"`
	Tags        struct {
		Present  bool `json:"present"`
		Elements int  `json:"elements"`
	} `json:"structure"`
	Layers     []string     `json:"layers"`
	Fields     []string     `json:"fields"`
	Signatures int          `json:"signatures"`
	XFA        bool         `json:"xfa"`
	Pages      []PageStruct `json:"pages"`
}

// QpdfCheck is qpdf --check's verdict: status 0 clean, 3 warnings, 2 errors.
type QpdfCheck struct {
	Status   int      `json:"status"`
	Messages []string `json:"messages"`
}

// PageStruct is one page's structure.
type PageStruct struct {
	Rotate   int       `json:"rotate"`
	MediaBox []float64 `json:"mediabox"`
	CropBox  []float64 `json:"cropbox"`
	Contents []struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"contents"`
	Fonts  []Font  `json:"fonts"`
	Annots []Annot `json:"annots"`
}

// ContentKey is the page's content streams as one comparable string.
func (p PageStruct) ContentKey() string {
	var b strings.Builder
	for _, c := range p.Contents {
		b.WriteString(c.SHA)
		b.WriteByte(';')
	}
	return b.String()
}

// Font is one font a page (or a form it draws) uses.
type Font struct {
	Resource string `json:"resource"`
	Base     string `json:"base"`
	Subtype  string `json:"subtype"`
	Embedded bool   `json:"embedded"`
	Subset   bool   `json:"subset"`
	Program  string `json:"program"`
	Ref      string `json:"ref"`
	Error    string `json:"error"`
}

// Annot is one annotation.
type Annot struct {
	Subtype  string    `json:"subtype"`
	Rect     []float64 `json:"rect"`
	Ref      string    `json:"ref"`
	Field    string    `json:"field"`
	Contents string    `json:"contents"`
	URI      string    `json:"uri"`
	AP       string    `json:"ap"`
}

// Inspect reads path's structure.
func (t *Tools) Inspect(path, password string) (*Structure, error) {
	in, err := t.inside(path)
	if err != nil {
		return nil, err
	}
	args := []string{"python3", "-I", "/opt/inspect.py", in}
	if password != "" {
		args = append(args, password)
	}
	out, err := t.exec(args...)
	if err != nil {
		return nil, fmt.Errorf("fidelity: inspect %s: %w", filepath.Base(path), err)
	}
	var s Structure
	if err := json.Unmarshal(out, &s); err != nil {
		return nil, fmt.Errorf("fidelity: inspect %s: %w", filepath.Base(path), err)
	}
	return &s, nil
}

// Poppler renders one page (1-based) with poppler's pdftoppm at dpi: the
// second renderer, so a difference PDFium shows can be told apart from a
// PDFium quirk.
func (t *Tools) Poppler(path, password string, page, dpi int) (*image.RGBA, error) {
	return t.poppler(path, password, page, dpi, false)
}

// PopplerShown is Poppler drawing the page as a viewer shows it: its crop
// box (pdftoppm otherwise draws the media box, and cannot see a crop).
func (t *Tools) PopplerShown(path, password string, page, dpi int) (*image.RGBA, error) {
	return t.poppler(path, password, page, dpi, true)
}

func (t *Tools) poppler(path, password string, page, dpi int, cropbox bool) (*image.RGBA, error) {
	in, err := t.inside(path)
	if err != nil {
		return nil, err
	}
	p := strconv.Itoa(page)
	args := []string{"pdftoppm", "-png", "-singlefile", "-r", strconv.Itoa(dpi), "-f", p, "-l", p}
	if cropbox {
		args = append(args, "-cropbox")
	}
	if password != "" {
		args = append(args, "-upw", password)
	}
	// pdftoppm writes PNGs to files only; one in the container's own
	// /tmp, read back and removed.
	t.n++
	tmp := fmt.Sprintf("/tmp/page%d", t.n)
	script := `"$@" && cat "$0.png" && rm -f "$0.png"`
	out, err := t.exec(append([]string{"sh", "-c", script, tmp}, append(args, in, tmp)...)...)
	if err != nil {
		return nil, fmt.Errorf("fidelity: pdftoppm %s page %d: %w", filepath.Base(path), page, err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		return nil, err
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	return rgba, nil
}

// PopplerRawText is poppler's pdftotext -raw reading of a whole file:
// the characters in the order the content streams draw them, with no
// layout analysis, so words a text layer runs together read run together
// (a reader that copies in drawing order sees the same).
func (t *Tools) PopplerRawText(path, password string) (string, error) {
	in, err := t.inside(path)
	if err != nil {
		return "", err
	}
	args := []string{"pdftotext", "-raw", "-enc", "UTF-8"}
	if password != "" {
		args = append(args, "-upw", password)
	}
	out, err := t.exec(append(args, in, "-")...)
	if err != nil {
		return "", fmt.Errorf("fidelity: pdftotext -raw %s: %w", filepath.Base(path), err)
	}
	return string(out), nil
}

// wordRe reads one word of pdftotext -bbox's output.
var wordRe = regexp.MustCompile(`<word xMin="([0-9.]+)" yMin="([0-9.]+)" xMax="([0-9.]+)" yMax="([0-9.]+)">([^<]*)</word>`)

// PopplerWords reads the words of one page (1-based) with poppler's
// pdftotext, their boxes in points from the top-left of the displayed
// page: the second reading of the text, so that PDFium's way of placing
// some fonts' characters is not taken for text that moved.
func (t *Tools) PopplerWords(path, password string, page int) ([]Char, error) {
	in, err := t.inside(path)
	if err != nil {
		return nil, err
	}
	p := strconv.Itoa(page)
	args := []string{"pdftotext", "-bbox", "-f", p, "-l", p}
	if password != "" {
		args = append(args, "-upw", password)
	}
	out, err := t.exec(append(args, in, "-")...)
	if err != nil {
		return nil, fmt.Errorf("fidelity: pdftotext %s page %d: %w", filepath.Base(path), page, err)
	}
	var words []Char
	for _, m := range wordRe.FindAllStringSubmatch(string(out), -1) {
		var r Rect
		for i := range r {
			r[i], _ = strconv.ParseFloat(m[i+1], 64)
		}
		words = append(words, Char{Text: html.UnescapeString(m[5]), Box: r})
	}
	return words, nil
}
