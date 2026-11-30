// The signing record (the signing certificate), set by Typst.
//
// Everything that varies is data: record.json, read with json() and shown
// as text, never written into this source. A name such as
// "#set page(width: 1pt)" is printed as those characters, because a
// string from json() is never evaluated. The audit trail itself is
// attached byte for byte from audit-trail.json (pdf.attach), with the
// PDF/A-3 relationship "data", so the record carries its evidence.
#import "common.typ": *

#let d = json("record.json")
#show: page-style.with(d.title, d.request)

#pdf.attach(
  "audit-trail.json",
  relationship: "data",
  mime-type: "application/json",
  description: d.attachment,
)

#heading(d.title)

#facts((
  ("Document", wrap(d.document.name)),
  ("Request", [#d.request, sent by #wrap(d.sender), kept by #d.keeper]),
  ("Original SHA-256", hash(d.document.original)),
  ..if d.document.signed != none {
    (("Signed SHA-256", [#hash(d.document.signed) \ #small(d.document.signedNote)]),)
  },
))

== Signers

// Each signer's number hangs in the margin of an indented block (placed,
// not a grid's first column: a grid lays its cells out twice).
#for s in d.signers [
  #block(breakable: false, above: 10pt, below: 0pt, inset: (left: 1.6em))[
    #place(dx: -1.6em, text(weight: "semibold")[#s.position.])
    #text(weight: "semibold", wrap(s.name))#if s.email != "" [ #"<"#wrap(s.email)#">"]#if s.account != "" [, Hearth account #wrap(s.account)]
    #set text(size: 8.5pt)
    #facts(s.lines, key: 16em)
  ]
]

== Audit trail

#small[#d.events.len() events. Hash chain head: #hash(d.head)]

#trail(d.events)

#v(10pt)
#set text(size: 8.5pt)
#for line in d.closing [#wrap(line) \ ]
#if d.at("notice", default: none) != none [#wrap(d.notice)]

#if d.disclosures.len() > 0 [
  == Disclosures agreed to
  #for x in d.disclosures [
    #block(above: 10pt)[
      #small[SHA-256 #hash(x.sha256)]
      #block(inset: (left: 8pt), stroke: (left: 1.5pt + luma(200)), wrap(x.text))
    ]
  ]
]
