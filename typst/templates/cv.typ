// A CV on one or two pages. Replace the entries; add or remove as needed.
#let name = "Your Name"
#let headline = "Job title or field"
#let contact = ("you@example.com", "+49 30 1234567", "Berlin, Germany", "example.com")
#let accent = rgb("#1f5fbf")

#set document(title: name + " – CV", author: name)
#set page(paper: "a4", margin: (x: 2cm, y: 1.8cm))
#set text(font: "Inter", size: 9.5pt, lang: "en", fill: luma(25))
#set par(leading: 0.6em, spacing: 0.9em)

#let section(title) = {
  v(0.9em)
  text(size: 8.5pt, weight: "bold", fill: accent, tracking: 0.08em, upper(title))
  v(-0.55em)
  line(length: 100%, stroke: 0.5pt + luma(200))
  v(0.15em)
}
#let entry(what, where, when, body) = {
  grid(columns: (1fr, auto), column-gutter: 1em,
    [#text(weight: "semibold", what) #h(0.3em) #text(fill: luma(90), "· " + where)],
    text(size: 8.5pt, fill: luma(100), when))
  v(-0.3em)
  body
  v(0.35em)
}

#text(size: 24pt, weight: "bold", name) \
#v(-0.3em)
#text(size: 11pt, fill: luma(70), headline)
#v(0.2em)
#text(size: 8.5pt, fill: luma(90), contact.join("  ·  "))

#section("Profile")
Two or three sentences on who you are, what you do best and what you are
looking for next.

#section("Experience")
#entry("Senior Role", "Company name", "2021 – now")[
  - What you achieved, with a number where you can.
  - A second result that matters to the reader.
]
#entry("Earlier Role", "Company name", "2017 – 2021")[
  - What you were responsible for.
  - A project you led and what came of it.
]

#section("Education")
#entry("Degree, subject", "University", "2013 – 2017")[
  Thesis or focus, if it helps.
]

#section("Skills")
#grid(columns: (auto, 1fr), column-gutter: 1.2em, row-gutter: 0.6em,
  text(weight: "semibold", "Languages"), [English (native), German (fluent)],
  text(weight: "semibold", "Tools"), [The tools you use every day],
  text(weight: "semibold", "Other"), [Certificates, volunteering, interests],
)
