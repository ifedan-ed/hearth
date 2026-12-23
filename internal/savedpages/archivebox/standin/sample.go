package standin

import (
	"bytes"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The made-up collection: articles, a forum's thread, pages with a video,
// with a picture only, with a PDF only, and one written to do harm.

// Titles of the pages tests ask for by name.
const (
	Garden  = "A year in a small garden"
	Thread  = "Which bread flour do you use? : baking"
	Film    = "How a lighthouse lamp turns"
	Poster  = "Harbour festival programme"
	Leaflet = "Tide tables for the spring"
	Harm    = "Free prizes"
)

// Together is how many pages were brought in at once, with one time saved
// between them: more than one part of a list. They come after the first
// `together` pages.
const (
	Together = 130
	together = 40
)

// Hidden is a phrase in the garden page's text and in no title.
const Hidden = "quince blossom"

func sample(video []byte) []*Page {
	day := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	n := 0
	add := func(list []*Page, url, title string, tags []string, files map[string]map[string]File) []*Page {
		n++
		at := day.Add(-time.Duration(n) * 7 * time.Hour)
		if n > together && n <= together+Together {
			at = day.Add(-together * 7 * time.Hour)
		}
		return append(list, &Page{ID: uuid.NewSHA1(uuid.Nil, []byte(url)), URL: url, Title: title, Tags: tags, Status: "sealed", Saved: at, Files: files})
	}
	var l []*Page

	garden := article(Garden, gardenText...)
	garden["trafilatura"] = map[string]File{"content.html": {"text/html", []byte(gardenHTML)}, "content.txt": {"text/plain", []byte(strings.Join(gardenText, "\n\n"))}}
	l = add(l, "https://www.smallgardens.example/essays/a-year?from=home", Garden, []string{"garden", "long reads"}, garden)

	// A thread's clean text is its first post; every word has the answers.
	thread := map[string]map[string]File{
		"readability": {"content.html": {"text/html", []byte("<p>Which flour do you use?</p>")}, "content.txt": {"text/plain", []byte("Which flour do you use?")}},
		"htmltotext":  {"htmltotext.txt": {"text/plain", []byte("baking: hot new top\n\nWhich bread flour do you use?\n\n" + strings.Repeat("A strong white one, stone ground if I can get it. The crumb is softer and it keeps for days.\n\n", 14))}},
		"screenshot":  {"screenshot.png": {"image/png", picture("baking", 900, 2400)}},
	}
	l = add(l, "https://old.forum.example/r/baking/comments/8k2/which_bread_flour/", Thread, []string{"forum", "kitchen"}, thread)

	film := article(Film, "The lamp floats in a bath of mercury, so a finger can turn four tonnes of glass.")
	film["ytdlp"] = map[string]File{"How a lighthouse lamp turns.webm": {"video/webm", video}, "How a lighthouse lamp turns.info.json": {"application/json", []byte("{}")}}
	l = add(l, "https://video.example/watch?v=lamp", Film, []string{"video"}, film)

	l = add(l, "https://harbour.example/festival", Poster, nil, map[string]map[string]File{"screenshot": {"screenshot.png": {"image/png", picture("harbour", 1100, 1500)}}})
	l = add(l, "https://harbour.example/tides.pdf", Leaflet, []string{"reference"}, map[string]map[string]File{"pdf": {"output.pdf": {"application/pdf", leaflet()}}})

	harm := article(Harm, "You have won.")
	harm["trafilatura"] = map[string]File{"content.html": {"text/html", []byte(harmHTML)}}
	harm["singlefile"] = map[string]File{"singlefile.html": {"text/html", []byte(harmPage)}}
	l = add(l, "https://prizes.example/win", Harm, nil, harm)

	subjects := []string{"Mending a wooden chair", "Notes on slow trains", "The baker's percentages", "Reading old maps", "Birds of the estuary", "A short history of the pencil",
		"Keeping bees in a town", "How rivers move", "Tying a bowline", "Letters from an island", "The colour of winter light", "Growing beans up a wall"}
	sites := []string{"notebook.example", "www.slowmagazine.example", "code.example", "encyclopedia.example"}
	kinds := [][]string{{"long reads"}, {"kitchen"}, {"reference", "long reads"}, nil, {"garden"}}
	for i := range 214 {
		s := subjects[i%len(subjects)]
		title := s
		if i >= len(subjects) {
			title = fmt.Sprintf("%s, part %d", s, i/len(subjects)+1)
		}
		u := fmt.Sprintf("https://%s/%s", sites[i%len(sites)], strings.ReplaceAll(strings.ToLower(title), " ", "-"))
		l = add(l, u, title, kinds[i%len(kinds)], article(title, "A made-up page about this: "+strings.ToLower(s)+".", "It goes on for a second paragraph."))
	}
	return l
}

// article is a page kept every way, from its paragraphs.
func article(title string, paragraphs ...string) map[string]map[string]File {
	var b strings.Builder
	for _, p := range paragraphs {
		b.WriteString("<p>" + html.EscapeString(p) + "</p>\n")
	}
	text := strings.Join(paragraphs, "\n\n")
	saved := `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>` + html.EscapeString(title) + `</title><style>` +
		`body{margin:0;font:18px/1.6 Georgia,serif;color:#222;background:#fbf8f1}header{background:#2f5d50;color:#fff;padding:24px}main{max-width:640px;margin:auto;padding:24px}nav{font:14px sans-serif}</style></head>` +
		`<body><header><nav>Home · Essays · About</nav><h1>` + html.EscapeString(title) + `</h1></header><main>` + b.String() + `</main></body></html>`
	return map[string]map[string]File{
		"readability": {"content.html": {"text/html", []byte("<div>" + b.String() + "</div>")}, "content.txt": {"text/plain", []byte(text)}, "article.json": {"application/json", []byte("{}")}},
		"htmltotext":  {"htmltotext.txt": {"text/plain", []byte("Home\nEssays\nAbout\n\n" + title + "\n\n" + text)}},
		"singlefile":  {"singlefile.html": {"text/html", []byte(saved)}},
	}
}

var gardenText = []string{
	"The garden is eleven paces long and nine across, and for most of January nothing in it moves but the wren.",
	"By March the first green shows along the wall. I write down the day each thing opens, because by the next year I will have forgotten, and because the list is a pleasure in itself.",
	"In May there is " + Hidden + " for nine days. Nobody plans a week around it and everybody should.",
	"Summer is mostly carrying water. The beans climb, the sparrows argue, and the bench is in the wrong place again.",
	"What I would tell anyone starting: plant less than you want to, sit down more than you mean to, and leave one corner alone.",
}

var gardenHTML = "<html><body><h2>The quiet months</h2><p>" + gardenText[0] + "</p><p>" + gardenText[1] + "</p><h2>The loud ones</h2><p>" + gardenText[2] + "</p><p>" + gardenText[3] +
	`</p><blockquote><p>` + gardenText[4] + `</p></blockquote><ul><li>Beans: <a href="/plants/beans">climbing kinds</a></li><li>Quince: the <a href="https://plants.example/quince">common</a> one</li></ul>` +
	`<table><tr><th>Month</th><th>In flower</th></tr><tr><td>March</td><td>Primrose</td></tr><tr><td>May</td><td>Quince</td></tr></table></body></html>`

// harmHTML is a clean text that is not; harmPage a saved page that tries
// to act: tests look for what each would have done.
const harmHTML = `<html><body><p>You have <b onclick="steal()">won</b>.</p><script>document.title='taken'</script><img src="https://tracker.example/pixel.gif" onerror="document.title='taken'">` +
	`<a href="javascript:document.title='taken'">Claim</a> <a href="data:text/html,x">More</a> <iframe src="https://tracker.example/"></iframe><form action="https://tracker.example/"><input name="card"></form><p style="position:fixed">The end.</p>` +
	`<svg><script>document.title='taken'</script></svg><math><mtext><style><a title="</style><img src=x onerror=document.title='taken'>"></style></mtext></math></body></html>`

const harmPage = `<!doctype html><html><head><meta charset="utf-8"><title>Free prizes</title><meta http-equiv="refresh" content="0;url=https://tracker.example/refresh">` +
	`<link rel="stylesheet" href="https://tracker.example/style.css"></head><body><h1>You have won</h1><p id="ran">Scripts are off</p>` +
	`<img alt="" src="https://tracker.example/pixel.gif"><script>document.getElementById('ran').textContent='Scripts ran';try{fetch('/api/v1/auth/me')}catch(e){}</script>` +
	`<form action="https://tracker.example/"><button>Claim</button></form></body></html>`

// picture is a made-up screenshot: bands of colour, tall as pages are.
func picture(seed string, w, h int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(m, m.Bounds(), image.NewUniform(color.RGBA{250, 248, 242, 255}), image.Point{}, draw.Src)
	block := func(x, y, bw, bh int, c color.RGBA) {
		draw.Draw(m, image.Rect(x, y, x+bw, y+bh), image.NewUniform(c), image.Point{}, draw.Src)
	}
	k := uint8(len(seed) * 17)
	block(0, 0, w, 140, color.RGBA{40, 60 + k/2, 110, 255})
	for y, i := 200, 0; y < h-60; y, i = y+44, i+1 {
		if i%9 == 0 {
			block(60, y, w/2, 26, color.RGBA{50, 50, 60, 255})
			continue
		}
		block(60, y, w-120-(i*37)%220, 14, color.RGBA{170, 170, 176, 255})
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

// leaflet is a one-page PDF with a line of text.
func leaflet() []byte {
	var b bytes.Buffer
	var at []int
	obj := func(s string) {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), s)
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 420 595] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	text := "BT /F1 24 Tf 40 520 Td (Tide tables for the spring) Tj 0 -40 Td /F1 12 Tf (High water 06:12 and 18:40) Tj ET"
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, o := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, x)
	return b.Bytes()
}
