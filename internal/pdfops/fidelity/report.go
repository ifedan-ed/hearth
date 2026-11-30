package fidelity

import (
	"fmt"
	"html"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Result is one operation on one file.
type Result struct {
	File string
	Op   string
	// Status: pass, fail, skip (the operation does not apply to the
	// file), limit (Hearth refused it and told the person why: a stated
	// limit), error (the harness could not run it).
	Status   string
	Note     string
	Failures []Failure
	Took     time.Duration
}

// Report collects a run's results and writes them as Markdown and HTML
// with pictures of the worst differences.
type Report struct {
	Dir     string
	Title   string
	Results []Result
	pics    int
}

// maxPictures bounds the pictures one report keeps.
const maxPictures = 60

// Picture saves the before, after and difference pictures of a pixel
// failure (scaled down) and fills in their paths.
func (r *Report) Picture(f *Failure, d PixelDiff) {
	if r.pics >= maxPictures {
		return
	}
	r.pics++
	base := fmt.Sprintf("%03d-%s-%s-p%d", r.pics, safe(f.File), safe(f.Op), f.Page)
	save := func(suffix string, img *image.RGBA) string {
		name := filepath.Join("pictures", base+"-"+suffix+".png")
		_ = writePNG(filepath.Join(r.Dir, name), thumb(img, 700))
		return name
	}
	f.Before = save("before", d.Before.Image)
	f.After = save("after", d.After.Image)
	f.DiffPic = save("diff", d.Diff.Picture)
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, strings.TrimSuffix(s, ".pdf"))
}

// Summary is one row of the table by operation.
type Summary struct {
	Op                                  string
	Runs, Pass, Fail, Skip, Limit, Errs int
	Kinds                               map[string]int
}

// ByOp tallies the results by operation, in the order first seen.
func (r *Report) ByOp() []Summary {
	idx := map[string]int{}
	var out []Summary
	for _, res := range r.Results {
		i, ok := idx[res.Op]
		if !ok {
			i = len(out)
			idx[res.Op] = i
			out = append(out, Summary{Op: res.Op, Kinds: map[string]int{}})
		}
		s := &out[i]
		s.Runs++
		switch res.Status {
		case "pass":
			s.Pass++
		case "fail":
			s.Fail++
			for _, f := range res.Failures {
				s.Kinds[f.Kind]++
			}
		case "skip":
			s.Skip++
		case "limit":
			s.Limit++
		default:
			s.Errs++
		}
	}
	return out
}

func kindsText(m map[string]int) string {
	var ks []string
	for k, n := range m {
		ks = append(ks, fmt.Sprintf("%s %d", k, n))
	}
	sort.Strings(ks)
	return strings.Join(ks, ", ")
}

// Write writes report.md and report.html into Dir.
func (r *Report) Write() error {
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return err
	}
	var md, h strings.Builder
	fmt.Fprintf(&md, "# %s\n\n", r.Title)
	fmt.Fprintf(&h, "<!doctype html><meta charset=utf-8><title>%s</title><style>body{font:14px system-ui;margin:24px;color:#222}table{border-collapse:collapse;margin:12px 0}td,th{border:1px solid #ccc;padding:4px 8px;text-align:left;vertical-align:top}th{background:#f3f3f3}.fail{color:#b00}.pics img{max-width:32%%;border:1px solid #ccc;margin-right:4px}</style><h1>%s</h1>", html.EscapeString(r.Title), html.EscapeString(r.Title))

	md.WriteString("| Operation | Runs | Pass | Fail | Limit | Skip | Error | Failures by kind |\n|---|---|---|---|---|---|---|---|\n")
	h.WriteString("<table><tr><th>Operation<th>Runs<th>Pass<th>Fail<th>Limit<th>Skip<th>Error<th>Failures by kind</tr>")
	var total Summary
	for _, s := range r.ByOp() {
		fmt.Fprintf(&md, "| %s | %d | %d | %d | %d | %d | %d | %s |\n", s.Op, s.Runs, s.Pass, s.Fail, s.Limit, s.Skip, s.Errs, kindsText(s.Kinds))
		fmt.Fprintf(&h, "<tr><td>%s<td>%d<td>%d<td class=fail>%d<td>%d<td>%d<td>%d<td>%s</tr>", s.Op, s.Runs, s.Pass, s.Fail, s.Limit, s.Skip, s.Errs, html.EscapeString(kindsText(s.Kinds)))
		total.Runs += s.Runs
		total.Pass += s.Pass
		total.Fail += s.Fail
		total.Limit += s.Limit
		total.Skip += s.Skip
		total.Errs += s.Errs
	}
	fmt.Fprintf(&md, "| all | %d | %d | %d | %d | %d | %d | |\n\n", total.Runs, total.Pass, total.Fail, total.Limit, total.Skip, total.Errs)
	fmt.Fprintf(&h, "<tr><th>all<th>%d<th>%d<th>%d<th>%d<th>%d<th>%d<th></tr></table>", total.Runs, total.Pass, total.Fail, total.Limit, total.Skip, total.Errs)

	md.WriteString("## Failures\n\n")
	h.WriteString("<h2>Failures</h2>")
	for _, res := range r.Results {
		if res.Status != "fail" && res.Status != "error" {
			continue
		}
		fmt.Fprintf(&md, "### %s: %s (%s)\n\n", res.File, res.Op, res.Status)
		fmt.Fprintf(&h, "<h3>%s: %s (%s)</h3><ul>", html.EscapeString(res.File), html.EscapeString(res.Op), res.Status)
		if res.Note != "" {
			fmt.Fprintf(&md, "%s\n\n", res.Note)
			fmt.Fprintf(&h, "<li>%s", html.EscapeString(res.Note))
		}
		for _, f := range res.Failures {
			fmt.Fprintf(&md, "- %s\n", f.String())
			fmt.Fprintf(&h, "<li>%s", html.EscapeString(f.String()))
			if f.DiffPic != "" {
				fmt.Fprintf(&md, "  - before %s, after %s, difference %s\n", f.Before, f.After, f.DiffPic)
				fmt.Fprintf(&h, "<div class=pics><img src=%q alt=before><img src=%q alt=after><img src=%q alt=difference></div>", f.Before, f.After, f.DiffPic)
			}
		}
		md.WriteString("\n")
		h.WriteString("</ul>")
	}
	md.WriteString("## Limits and skips\n\n")
	h.WriteString("<h2>Limits and skips</h2><ul>")
	for _, res := range r.Results {
		if res.Status == "limit" || res.Status == "skip" {
			fmt.Fprintf(&md, "- %s / %s: %s: %s\n", res.File, res.Op, res.Status, res.Note)
			fmt.Fprintf(&h, "<li>%s / %s: %s: %s", html.EscapeString(res.File), html.EscapeString(res.Op), res.Status, html.EscapeString(res.Note))
		}
	}
	h.WriteString("</ul>")
	if err := os.WriteFile(filepath.Join(r.Dir, "report.md"), []byte(md.String()), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.Dir, "report.html"), []byte(h.String()), 0o644)
}

// thumb scales img down to at most width pixels wide (box filter).
func thumb(img *image.RGBA, width int) *image.RGBA {
	b := img.Bounds()
	if b.Dx() <= width {
		return img
	}
	f := float64(b.Dx()) / float64(width)
	h := int(float64(b.Dy()) / f)
	out := image.NewRGBA(image.Rect(0, 0, width, h))
	for y := 0; y < h; y++ {
		for x := 0; x < width; x++ {
			sx0, sy0 := int(float64(x)*f), int(float64(y)*f)
			sx1, sy1 := max(sx0+1, int(float64(x+1)*f)), max(sy0+1, int(float64(y+1)*f))
			var r, g, bl, n int
			minR := 255
			for sy := sy0; sy < sy1 && sy < b.Dy(); sy++ {
				for sx := sx0; sx < sx1 && sx < b.Dx(); sx++ {
					o := img.PixOffset(sx, sy)
					r += int(img.Pix[o])
					g += int(img.Pix[o+1])
					bl += int(img.Pix[o+2])
					n++
					// A single red difference pixel must survive scaling.
					if img.Pix[o] == 230 && img.Pix[o+1] == 0 && img.Pix[o+2] == 0 {
						minR = 0
					}
				}
			}
			o := out.PixOffset(x, y)
			if minR == 0 {
				out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = 230, 0, 0, 255
				continue
			}
			out.Pix[o], out.Pix[o+1], out.Pix[o+2], out.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return out
}

func writePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
