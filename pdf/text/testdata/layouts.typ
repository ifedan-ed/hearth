// Layouts for the block model's tests (pdf/text/src/tests.rs): columns,
// justified text, an indented list, a table, turned text and mixed fonts.
#set page(paper: "a4", margin: 2cm)
#set text(font: "Libertinus Serif", size: 10pt, lang: "en")
#set par(justify: true)

= Layouts

A justified paragraph that runs over several lines, so that its rows are stretched to the full width of the text block, with the last row left short as justified text always ends.

#columns(2)[
The left column holds a paragraph of its own that wraps inside the column and never reaches across the gap into the other column.

#colbreak()
The right column holds another paragraph, which starts at the same height as the left one but belongs to a different block.
]

- First item of a list, long enough that it wraps onto a second line under its own text.
- Second item, short.
  - An indented item under the second one.

#table(columns: 3,
  [Instrument], [Hours], [Idle],
  [Mass spectrometer], [412], [18%],
  [Microscope], [377], [22%],
)

Mixed fonts in one paragraph: *bold words*, _italic words_ and #text(font: "DejaVu Sans")[a sans serif phrase] inside ordinary text that wraps to a second row.

#place(right + bottom, dx: 0cm, dy: 0cm, rotate(-90deg, reflow: true)[Turned text along the margin])
