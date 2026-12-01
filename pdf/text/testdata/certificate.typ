// A certificate for the in-place editor's box tests (web/e2e/pdf-edit.spec.ts,
// "a line kept on one row"): a centred name, a line set left and one set
// right on a row of their own, a centred two-line title, and a justified
// paragraph. Built with the repository's Typst and fonts:
//   typst/bin/typst compile --ignore-system-fonts --font-path typst/fonts \
//     web/e2e/fixtures/certificate.typ web/e2e/fixtures/certificate.pdf
//   (and copied to pdf/text/testdata for the engine's own tests)
#set page(paper: "a4", margin: (x: 2.5cm, y: 2.5cm))
#set text(font: "Libertinus Serif", size: 13pt)
#align(center)[
  #text(size: 34pt, weight: "bold", fill: rgb("#1f6fb2"))[Garden Club]
  #v(-0.4em)
  #text(size: 20pt, weight: "bold")[Certificate of Membership]
  #v(1.2cm)
  Awarded to
  #v(0.4cm)
  #text(size: 24pt, weight: "bold")[Chi Ogunleye]
  #v(0.4cm)
  for a year of work in the community beds.
]
#v(1.5cm)
#grid(columns: (1fr, 1fr),
  align(left)[Date: 27 November 2026],
  align(right)[Secretary])
#v(1.5cm)
#set par(justify: true)
Members keep the tools clean and return them to the shed. The club meets on the first Saturday of each month; new members are welcome to join the planting in spring and the harvest in autumn.
