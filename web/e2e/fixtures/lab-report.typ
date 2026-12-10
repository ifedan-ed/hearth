// A four-page lab report full of text with a logo and charts, for the
// detection of scans not recognised yet (internal/pdfops
// detect_unread_test.go, web/e2e/pdf-detect.spec.ts): a page that is
// only a pictured chart (a raster picture over about half the page)
// and a page that is only a drawn chart (vector shapes, no text at all)
// are pictures beside a text document, not scans, so Fill & Sign must
// not offer Recognise text. Built with the repository's Typst and fonts:
//   typst/bin/typst compile --ignore-system-fonts --font-path typst/fonts \
//     web/e2e/fixtures/lab-report.typ web/e2e/fixtures/lab-report.pdf
#set page(paper: "a4", margin: (x: 2.2cm, top: 2cm, bottom: 2.5cm))
#set text(font: "Libertinus Serif", size: 11pt, lang: "en")
#set par(justify: true)
#grid(columns: (1fr, auto), align: (left + horizon, right),
  text(size: 20pt, weight: "bold")[Soil Water Retention: Lab Report 7],
  image("sunset.png", width: 2.4cm))
#v(6pt)
Samples from the four plots were dried at 105 degrees for 24 hours and weighed before and after saturation. The retention figures below are the mean of three runs per plot; the spread between runs stayed under four per cent.

#align(center, image("photo.png", width: 8cm))
#align(center, text(size: 9pt, style: "italic")[Figure 1. The sampling grid on the north plot.])

Plot C, with the highest share of organic matter, held the most water at every pressure step. Plot A, the sandiest, lost half its water by the second step.
#pagebreak()
#align(center + horizon, image("photo.png", width: 15cm))
#pagebreak()
#align(center + horizon, box(width: 14cm, height: 10cm, {
  place(line(start: (0cm, 10cm), end: (14cm, 10cm), stroke: 1.2pt))
  place(line(start: (0cm, 0cm), end: (0cm, 10cm), stroke: 1.2pt))
  for (i, h) in (7.5, 5.2, 9.1, 3.8).enumerate() {
    place(dx: 1.5cm + i * 3.2cm, dy: 10cm - h * 1cm, rect(width: 2cm, height: h * 1cm, fill: luma(90)))
  }
  for i in range(1, 5) {
    place(line(start: (0cm, 10cm - i * 2cm), end: (14cm, 10cm - i * 2cm), stroke: (paint: luma(170), thickness: 0.5pt)))
  }
}))
#pagebreak()
= Discussion
The results agree with the texture analysis of last season: retention rises with organic matter and falls with the share of coarse sand. The difference between plots B and D is within the spread of the runs and is not taken as real.

= Next steps
Repeat the runs after the autumn compost is dug in, and add a fifth plot left fallow as a control.
