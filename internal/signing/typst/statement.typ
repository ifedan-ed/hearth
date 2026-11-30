// The production statement ("how this signing record was produced"), set
// by Typst. As the record: every value is data from statement.json, shown
// as text and never evaluated.
#import "common.typ": *

#let d = json("statement.json")
#show: page-style.with("How this signing record was produced", none)

#heading[How this signing record was produced]

#block(inset: 9pt, fill: luma(245), radius: 3pt, width: 100%)[
  // A statute's reference is kept on one line (a box is never broken),
  // with an ordinary space, so it copies as written.
  A technical description made by Hearth on #d.made. It is not a certificate
  under #box[section 84(4)] of the #box[Evidence Act 2011] or any similar statement: such
  a certificate is given and signed by a person responsible for the operation
  of the system, who may rely on this description.
]

== The records

#facts(d.records.map(((k, v)) => (k, if k.ends-with("SHA-256") { hash(v) } else { wrap(v) })) + (("Audit trail", [#wrap(d.chain) #if d.head != "" { hash(d.head) }]),), key: 14em)

== The system

#for line in d.system [
  #par(wrap(line))
]

== How the records are produced, in the ordinary course

#enum(..d.steps.map(wrap))

#v(6pt)
#wrap(d.checks)
#if d.at("notice", default: none) != none [

  #wrap(d.notice)
]
