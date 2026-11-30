// A letter. Fill in the lines below; everything else follows.
#let sender = (
  name: "Your Name",
  address: ("12 Example Street", "10115 Berlin"),
  contact: "you@example.com · +49 30 1234567",
)
#let recipient = ("Ms Jane Doe", "Example Company", "34 Sample Road", "20095 Hamburg")
#let place-date = "Berlin, " + datetime.today().display("[day] [month repr:long] [year]")
#let subject = "Subject of the letter"

#set page(paper: "a4", margin: (top: 2.5cm, bottom: 2.5cm, x: 2.5cm))
#set text(font: "Libertinus Serif", size: 11.5pt, lang: "en")
#set par(justify: true, leading: 0.7em, spacing: 1.1em)

#grid(
  columns: (1fr, auto),
  [
    #text(font: "Inter", size: 15pt, weight: "semibold", sender.name) \
    #text(font: "Inter", size: 8.5pt, fill: luma(90), sender.address.join(" · ") + "\n" + sender.contact)
  ],
  align(right + bottom, text(font: "Inter", size: 9pt, fill: luma(90), place-date)),
)
#line(length: 100%, stroke: 0.5pt + luma(180))
#v(1.2cm)

#text(font: "Inter", size: 7.5pt, fill: luma(110), sender.name + " · " + sender.address.join(" · "))
#v(-0.4em)
#recipient.join(linebreak())

#v(1.6cm)
#text(font: "Inter", weight: "semibold", subject)
#v(0.6em)

Dear Ms Doe,

Write the body of your letter here. Keep each paragraph to one idea; the
text is set justified with comfortable spacing, so it reads well printed
and on screen.

A second paragraph continues the letter. Close with a clear request or
next step.

#v(0.8em)
Kind regards,
#v(1.4cm)
#sender.name
