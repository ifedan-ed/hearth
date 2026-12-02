// A two-page report for the export tests (web/e2e/pdf-export.spec.ts):
// what a PDF exported to Word, PowerPoint, RTF or HTML must keep. Page
// one has a heading, paragraphs, a table and a picture; page two is set
// in two columns, each sentence naming its column and place, so the
// exported text's order shows whether the columns were read one after
// the other. Every word is made up. Built with the repository's Typst
// and fonts:
//   typst/bin/typst compile --ignore-system-fonts --font-path typst/fonts \
//     web/e2e/fixtures/export.typ web/e2e/fixtures/export.pdf
#set page(paper: "a4", margin: (x: 2.2cm, top: 2cm, bottom: 2.5cm))
#set text(font: "Libertinus Serif", size: 11pt, lang: "en")
#set par(justify: true)

#text(size: 20pt, weight: "bold")[Orchard Survey Report]

The orchard survey counted every tree along the northern terrace in early autumn. Apples, pears and plums were recorded by row, with the yield weighed at the gate.

#table(
  columns: (auto, auto, auto),
  inset: 6pt,
  table.header([*Fruit*], [*Rows*], [*Yield*]),
  [Apples], [Twelve], [Heavy],
  [Pears], [Seven], [Moderate],
  [Plums], [Four], [Light],
)

#align(center, image("sunset.png", width: 7cm))
#align(center, text(size: 9pt, style: "italic")[The terrace at dusk.])

The survey closes with a note on the hedges, which will be cut back before the first frost.

#pagebreak()

#columns(2, gutter: 1.2cm)[
  Alpha begins the left column of the second page. The left column keeps its own sentences together, one after the other, from the top of the page to its foot.

  Bravo is the second paragraph of the left column. It is long enough to wrap over several lines, so that a reader going straight across the page would mix it with the right column.

  Charlie ends the left column.

  #colbreak()

  Delta begins the right column of the second page. The right column follows only once the left one has ended, as a person reads it.

  Echo is the second paragraph of the right column. It too wraps over several lines beside the left column's text.

  Foxtrot ends the right column.
]
