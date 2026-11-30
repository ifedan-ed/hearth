// Package reportstest is the reports' test corpus: reports that use every
// block kind at the longest the checks allow, wide tables at the edge of
// what fits, figures and pictures of every shape, citations out of order,
// right-to-left and other scripts. The docx writer's tests and
// scripts/test-reports.sh (the reports drawn by Hearth Office and
// LibreOffice) both read it, so what is checked in Go is what is drawn.
package reportstest

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"

	"hearth/internal/reports/docx"
	"hearth/internal/reports/spec"
	"hearth/internal/slides/layout"
)

// Case is one report of the corpus with its look and pictures.
type Case struct {
	Name   string
	Report spec.Report
	Look   docx.Look
	Media  map[string]layout.Media
}

// MediaFunc gives the case's pictures by their Ref.
func (c Case) MediaFunc() layout.MediaFunc {
	return func(ref string) (layout.Media, bool) { m, ok := c.Media[ref]; return m, ok }
}

// sources are made-up sources with long titles and links.
var sources = []spec.Source{
	{Number: 1, Title: "Field notes on honeybee foraging, spring survey", Detail: "Hearth sample files, 2026", Link: "https://hearth.example/files/101"},
	{Number: 2, Title: "Colony health: a review of mites, viruses and nutrition in managed hives across three seasons", Link: "https://hearth.example/files/102"},
	{Number: 3, Title: "Pollination services and crop yield", Detail: "A made-up journal, 12(3)"},
	{Number: 4, Title: "Uncited source that must not be listed"},
}

// Picture is a PNG of w by h pixels, a soft gradient, for the corpus's
// figures and pictures.
func Picture(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(40 + 160*x/w), uint8(110 + 100*y/h), 170, 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// long is a text of about n characters of plain words.
func long(n int, start string) string {
	words := strings.Fields("honeybees forage across the meadow and carry pollen between flowers while the colony keeps its brood warm and its stores full through the season")
	var b strings.Builder
	b.WriteString(start)
	for i := 0; b.Len() < n-12; i++ {
		b.WriteString(" " + words[i%len(words)])
	}
	return b.String() + "."
}

// Corpus is every case.
func Corpus() []Case {
	when := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	media := map[string]layout.Media{
		"wide": {Mime: "image/png", Data: Picture(1600, 900)},
		"tall": {Mime: "image/png", Data: Picture(600, 1400)},
		"logo": {Mime: "image/png", Data: Picture(400, 120)},
	}
	full := spec.Report{Title: "Honeybees in the valley: a season's survey of foraging, colony health and pollination", Subtitle: "What the spring survey found, and what it means for next year",
		Sources: sources, Sections: []spec.Section{
			{Heading: "Summary", Blocks: []spec.Block{
				{Kind: spec.KindParagraph, Text: long(1500, "The survey followed forty colonies through the spring [3].") + " Pollination was steady [1, 2]."},
				{Kind: spec.KindBullets, Items: []string{"Foraging peaked in late April [1]", long(340, "Colonies with fresh comb"), "Mite counts stayed low [2]"}},
			}},
			{Heading: "How the survey was done", Blocks: []spec.Block{
				{Kind: spec.KindSubheading, Text: "Spaces and colonies"},
				{Kind: spec.KindNumbered, Items: []string{"Choose forty colonies at ten spaces", "Count foragers at the entrance for ten minutes", "Weigh each hive weekly", "Sample mites monthly [2]"}},
				{Kind: spec.KindTable, Caption: "Spaces, colonies and what was measured at each [1]", Header: []string{"Space", "Colonies", "Altitude (m)", "Forage", "Measured", "Notes"},
					Rows: [][]string{
						{"Upper meadow", "6", "410", "Clover, wild thyme", "Foragers, weight, mites", "Windy afternoons cut counts"},
						{"Orchard", "4", "220", "Apple, pear", "Foragers, weight", "Sprayed once in March"},
						{"Riverside", "5", "150", "Willow, bramble", "Foragers, weight, mites", long(190, "Flooded in early April")},
						{"Internationalisation", "3", "300", "Heather", "Weight", ""},
					}},
				{Kind: spec.KindFigure, Caption: "Foragers counted per ten minutes, by week [1]", Image: &spec.Image{Ref: "wide", Width: 1600, Height: 900}},
			}},
			{Heading: "Colony health", Blocks: []spec.Block{
				{Kind: spec.KindParagraph, Text: "Mites were the main threat [2]. A web address in the text breaks where it can: https://hearth.example/files/102?view=details"},
				{Kind: spec.KindQuote, Text: long(480, "A colony that goes into winter strong comes out of it strong"), Attribution: "A beekeeper at the riverside space"},
				{Kind: spec.KindPicture, Caption: "A frame of capped brood from the upper meadow", Alt: "A frame of capped brood", Image: &spec.Image{Ref: "tall", Width: 600, Height: 1400}},
				{Kind: spec.KindTable, Caption: "Mite counts per hundred bees", Header: []string{"Month", "Count"}, Rows: [][]string{{"March", "1.2"}, {"April", "1.8"}, {"May", "2.4"}}},
			}},
			{Heading: "Scripts and languages", Blocks: []spec.Block{
				{Kind: spec.KindParagraph, Text: "Ẹ́kọ́ àwọn oyin. Ελληνικά μέλισσες. Пчёлы собирают нектар. 蜜蜂采集花蜜。"},
				{Kind: spec.KindParagraph, Text: "النحل يجمع الرحيق من الأزهار ويحمل حبوب اللقاح بينها."},
				{Kind: spec.KindBullets, Items: []string{"עברית: דבורים", "हिन्दी: मधुमक्खी"}},
			}},
		}}
	short := spec.Report{Title: "A short note", Sections: []spec.Section{{Heading: "One section", Blocks: []spec.Block{
		{Kind: spec.KindParagraph, Text: "A report with no sources, no pictures and one section."},
		{Kind: spec.KindFigure, Caption: "A figure whose picture did not come"},
	}}}}
	return []Case{
		{Name: "full", Report: full, Look: docx.Look{Accent: "0082C9", Logo: &spec.Image{Ref: "logo", Width: 400, Height: 120}, Author: "Ada Example", Date: when}, Media: media},
		{Name: "light-accent", Report: full, Look: docx.Look{Accent: "FFE066", Author: "Ada Example", Date: when}, Media: media},
		{Name: "short", Report: short, Look: docx.Look{Date: when}},
	}
}
