// A two-page leaflet with pictures among its text, for the Edit mode's
// browser tests (web/e2e/pdf-edit.spec.ts): text to edit in place, two
// pictures to select, move, resize, crop and replace, and empty space
// to add text in. Built with the repository's Typst and fonts:
//   typst/bin/typst compile --ignore-system-fonts --font-path typst/fonts \
//     web/e2e/fixtures/brochure.typ web/e2e/fixtures/brochure.pdf
#set page(paper: "a4", margin: (x: 2.2cm, top: 2cm, bottom: 2.5cm))
#set text(font: "Libertinus Serif", size: 11pt, lang: "en")
#set par(justify: true)
#grid(columns: (1fr, auto), align: (left + horizon, right),
  text(size: 22pt, weight: "bold")[Community Garden Open Day],
  image("sunset.png", width: 3cm))
#v(6pt)
The garden opens its gates on the first Saturday of the month. Volunteers will show the new raised beds, the rain-water tanks and the compost bays, and the children's corner will have seeds to take home.

#align(center, image("photo.png", width: 9cm))
#align(center, text(size: 9pt, style: "italic")[The east beds in late spring.])

Bring gloves if you would like to help with the planting in the afternoon. Tea and bread are served from noon in the shed, and the market stall sells honey from the garden's own hives.

#v(1fr)
#text(size: 9pt)[Questions: the garden office, Monday to Friday, nine to five.]
#pagebreak()
= Plans for next year
The committee proposes a second greenhouse and a path wide enough for wheelchairs along the north fence. Members may comment until the end of the month.
