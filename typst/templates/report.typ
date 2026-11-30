// A report: a title page, contents, numbered sections and figures.
#let title = "Report title"
#let subtitle = "What the report is about, in one line"
#let author = "Your Name"
#let date = datetime.today().display("[day] [month repr:long] [year]")

#set document(title: title, author: author)
#set page(paper: "a4", margin: (x: 2.4cm, top: 2.6cm, bottom: 2.6cm),
  numbering: "1",
  footer: context {
    if counter(page).get().first() > 1 {
      set text(font: "Inter", size: 8pt, fill: luma(110))
      grid(columns: (1fr, auto), title, counter(page).display())
    }
  })
#set text(font: "Libertinus Serif", size: 11pt, lang: "en")
#set par(justify: true, leading: 0.68em, spacing: 1.2em)
#set heading(numbering: "1.1")
#show heading: set text(font: "Inter", weight: "semibold")
#show heading.where(level: 1): it => { v(0.8em); text(size: 16pt, it); v(0.3em) }
#show heading.where(level: 2): set text(size: 12.5pt)
#show figure.caption: set text(size: 9pt, fill: luma(70))
#show link: set text(fill: rgb("#1f5fbf"))

// Title page
#page(numbering: none, footer: none)[
  #v(1fr)
  #text(font: "Inter", size: 9pt, weight: "semibold", fill: luma(110), upper(date))
  #v(0.4em)
  #text(font: "Inter", size: 30pt, weight: "bold", title)
  #v(0.2em)
  #text(font: "Inter", size: 13pt, fill: luma(60), subtitle)
  #v(2em)
  #line(length: 3cm, stroke: 2pt + rgb("#1f5fbf"))
  #v(0.6em)
  #text(font: "Inter", size: 11pt, author)
  #v(2fr)
]

#outline(indent: auto)
#pagebreak()

= Summary
State the main finding first, in two or three sentences, so a reader who
stops here still has the point.

= Background
Explain what led to the work. Cite sources where they help.

== Scope
What the report covers and what it leaves out.

= Findings
Present what you found. Tables and figures go where they are discussed.

#figure(
  table(
    columns: (auto, 1fr, auto),
    stroke: none,
    table.hline(stroke: 0.8pt),
    table.header([*Item*], [*Description*], [*Value*]),
    table.hline(stroke: 0.4pt),
    [A], [First measured item], [12.4],
    [B], [Second measured item], [8.1],
    [C], [Third measured item], [15.0],
    table.hline(stroke: 0.8pt),
  ),
  caption: [Measured values.],
)

The mean of the values is $ macron(x) = 1/n sum_(i=1)^n x_i approx 11.8 $

= Recommendations
+ The first thing to do.
+ The second thing to do.
+ The third thing to do.

= Conclusion
Close by restating the finding and what follows from it.
