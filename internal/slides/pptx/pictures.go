package pptx

import (
	"fmt"
	"strings"

	"hearth/internal/slides/layout"
)

// Pictures and links: a picture is a p:pic whose bytes are a part of the
// package (ppt/media), shared by every slide that shows it; a figure is
// its PNG with its SVG beside it in the blip's extension list, the way
// PowerPoint 2016 and later write an SVG (older readers, LibreOffice and
// Hearth Office draw the PNG). A link is an external relationship of the
// slide that a text run's a:hlinkClick names.

// svgBlipExt is the extension PowerPoint reads an SVG picture's vector
// drawing from.
const svgBlipExt = `{96DAC541-7B7A-43D3-8B79-37D633B846F1}`

// mediaPart is one picture's bytes in the package.
type mediaPart struct {
	name, contentType string
	data              []byte
}

// media adds a picture's parts once per key and returns their targets
// from a slide ("../media/image1.png"; svg "" when there is none).
func (p *Presentation) media(key string, m layout.Media) (raster, svg string) {
	if got, ok := p.mediaSeen[key]; ok {
		return got[0], got[1]
	}
	add := func(ext, ctype string, data []byte) string {
		name := fmt.Sprintf("ppt/media/image%d.%s", len(p.mediaParts)+1, ext)
		p.mediaParts = append(p.mediaParts, mediaPart{name: name, contentType: ctype, data: data})
		return "../" + strings.TrimPrefix(name, "ppt/")
	}
	ext := "png"
	if m.Mime == "image/jpeg" {
		ext = "jpeg"
	}
	raster = add(ext, m.Mime, m.Data)
	if len(m.SVG) > 0 {
		svg = add("svg", "image/svg+xml", m.SVG)
	}
	if p.mediaSeen == nil {
		p.mediaSeen = map[string][2]string{}
	}
	p.mediaSeen[key] = [2]string{raster, svg}
	return raster, svg
}

// Picture is a picture on a slide, in EMU, with its description for
// screen readers (the alternative text PowerPoint shows).
type Picture struct {
	Name       string
	X, Y, W, H int64
	Descr      string
	// Key names the picture's bytes, so a picture on several slides is in
	// the file once.
	Key   string
	Media layout.Media
	id    int
	blip  string
	svg   string
}

// AddPicture adds a picture to the slide.
func (s *Slide) AddPicture(p *Presentation, pic Picture) {
	pic.id = s.take()
	raster, svg := p.media(pic.Key, pic.Media)
	pic.blip = s.relate("image", raster, false)
	if svg != "" {
		pic.svg = s.relate("image", svg, false)
	}
	s.elements = append(s.elements, &pic)
}

func (pic *Picture) write(b *strings.Builder) {
	fmt.Fprintf(b, `<p:pic><p:nvPicPr><p:cNvPr id="%d" name="%s" descr="%s"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr>`,
		pic.id, escapeAttr(pic.Name), escapeAttr(pic.Descr))
	fmt.Fprintf(b, `<p:blipFill><a:blip r:embed="%s">`, pic.blip)
	if pic.svg != "" {
		fmt.Fprintf(b, `<a:extLst><a:ext uri="%s"><asvg:svgBlip xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main" r:embed="%s"/></a:ext></a:extLst>`, svgBlipExt, pic.svg)
	}
	b.WriteString(`</a:blip><a:stretch><a:fillRect/></a:stretch></p:blipFill>`)
	fmt.Fprintf(b, `<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr></p:pic>`,
		pic.X, pic.Y, pic.W, pic.H)
}

// relate adds a relationship to the slide and returns its id; external
// for a link that leaves the file.
func (s *Slide) relate(typ, target string, external bool) string {
	id := fmt.Sprintf("rId%d", len(s.rels)+1)
	s.rels = append(s.rels, rel{id: id, typ: relBase + typ, target: target, external: external})
	return id
}
