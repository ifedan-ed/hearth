// What the signing record and the production statement share: the page,
// the fonts and the few ways they set data.
//
// Every function here takes data (strings from the job's JSON) and shows
// it as text. None of them evaluates a string or builds markup from one,
// so whatever a name or a file name holds is printed, never run.

// The fonts, in the order a character is looked for: Inter for Latin,
// Greek and Cyrillic, IBM Plex Sans Arabic for Arabic, then a Noto face
// for each other script Inter lacks, then emoji. All are bundled
// (typst/fonts); system fonts are never used. Arabic is IBM Plex, not
// Noto Sans Arabic: Noto draws a letter's dots as glyphs of their own,
// and typst 0.14 (and 0.15.1) leaves one of them outside the letter's
// text mapping, so a copied "علي" came out "عليي"; with Plex it copies
// exactly. Noto Sans Arabic stays as the fallback.
#let sans = (
  "Inter",
  "IBM Plex Sans Arabic",
  "Noto Sans Arabic",
  "Noto Sans Hebrew",
  "Noto Sans Devanagari",
  "Noto Sans CJK SC",
  "Noto Emoji",
)
#let mono = ("DejaVu Sans Mono", "Noto Sans CJK SC", "Noto Emoji")

// small is a quieter line under a fact.
#let small(body) = text(size: 8pt, fill: luma(80), body)

// hash is a fingerprint in monospace, never broken inside a line unless
// it cannot fit, so it can be read and compared character by character.
// It is given Hearth's own SHA-256 values (hex digits) and nothing else:
// the fonts a record reads are chosen on that (typeset.go, fontsFor).
#let hash(h) = text(font: mono, size: 7.5pt, h)

// wrap shows s as text, keeping its line breaks. A run of more than 28
// characters without a space (a pasted name, a long address) is set a
// character at a time, each in its own box, so the line may break between
// any two of them and it wraps inside its column instead of running off
// the page. Boxes, not zero-width spaces: nothing is added to the text,
// so it copies and searches exactly as typed. Shorter words, and so every
// ordinary name in any script, are left whole (shaped as one run).
//
// A string with no line break and no word over 28 bytes (so none over 28
// characters) is shown as it is: the same text as splitting it and
// joining it again, without the split's hundreds of pieces per record
// for typst to evaluate and gather again. In brackets, as the long way
// does, so the text has a place in this source: typst names that place
// when it cannot show a character, which is how typeset.go finds it.
#let wrap(s) = {
  let s = str(s)
  if not s.contains("\n") and s.split(" ").all(w => w.len() <= 28) { return [#s] }
  s.split("\n").map(line => line.split(" ").map(w => {
    if w.clusters().len() > 28 { w.clusters().map(c => box(c)).join() } else { w }
  }).join(" ")).map(t => [#t]).join(linebreak())
}

// facts is a two-column list of a label and its value.
#let facts(rows, key: 8.5em) = grid(
  columns: (key, 1fr),
  column-gutter: 10pt,
  row-gutter: 6pt,
  ..rows.map(((k, v)) => (text(fill: luma(70), k), if type(v) == str { wrap(v) } else { v })).flatten(),
)

// The audit trail as a table: one row per event, its fingerprints in
// monospace under what happened. The header repeats on every page and an
// event's row is never split between pages.
//
// The fingerprints are lines of one paragraph, each label in a box of a
// fixed width, not a grid of their own: typst lays every cell of an
// unbreakable row out twice (once to measure it, once to place it), so a
// grid inside a cell was laid out four times, which was most of a long
// record's time. The leading is the grid's former row gap (3pt).
#let trail(events) = {
  set text(size: 8pt)
  table(
    columns: (2.2em, 6.6em, 1fr),
    stroke: (x, y) => (bottom: 0.4pt + luma(200)),
    inset: (x: 4pt, y: 5pt),
    table.header(
      ..([No.], [Time (UTC)], [Event]).map(h => text(weight: "semibold", h)),
    ),
    ..events.map(e => (
      table.cell(breakable: false)[#e.seq],
      table.cell(breakable: false)[#e.date \ #e.time],
      table.cell(breakable: false)[
        #text(weight: "semibold", e.kind) #h(4pt) #wrap(e.actor)
        #if e.from != "" [ \ #text(fill: luma(70), wrap(e.from))]
        #if e.detail != "" [ \ #wrap(e.detail)]
        #set par(leading: 3pt)
        #v(2pt)
        #e.hashes.map(((k, v)) => box(width: 5.2em, text(size: 7pt, fill: luma(90), k)) + hash(v)).join(linebreak())
      ],
    )).flatten(),
  )
}

// page-style sets the page: A4, the sans fonts, a running head naming the
// record, and page numbers out of the total. request is the request's
// number, or none (the statement names its request in its text).
#let page-style(title, request, body) = {
  let running = if request == none { title } else { title + ", request " + str(request) }
  set document(title: running, author: "Hearth")
  set page(
    paper: "a4",
    margin: (x: 2cm, top: 2.2cm, bottom: 2cm),
    header: context if counter(page).get().first() > 1 {
      set text(size: 7.5pt, fill: luma(110))
      [#running #h(1fr)]
    },
    footer: context {
      set text(size: 7.5pt, fill: luma(110))
      h(1fr)
      [Page #counter(page).display() of #counter(page).final().first()]
    },
  )
  set text(font: sans, size: 9.5pt, lang: "en")
  set par(leading: 0.6em, spacing: 0.9em)
  show heading.where(level: 1): set text(size: 17pt, weight: "semibold")
  show heading.where(level: 1): set block(below: 14pt)
  show heading.where(level: 2): set text(size: 11.5pt, weight: "semibold")
  show heading.where(level: 2): set block(above: 18pt, below: 8pt)
  body
}
