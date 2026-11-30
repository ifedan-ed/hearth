// The new Typst document's templates (NewTypst.tsx), plain .typ files in
// typst/templates (compiled by the server's tests too), loaded only when
// a document is made from one.
import letter from '../../../../../typst/templates/letter.typ?raw'
import report from '../../../../../typst/templates/report.typ?raw'
import cv from '../../../../../typst/templates/cv.typ?raw'

const blank = '#set page(paper: "a4")\n#set text(font: "Libertinus Serif", size: 11pt)\n\n= Title\n\n'

export const templateText: Record<'blank' | 'letter' | 'report' | 'cv', string> = { blank, letter, report, cv }
