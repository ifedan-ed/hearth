import { describe, expect, it } from 'vitest'
import { cleanPastedHtml } from './paste'

const html = (frag: DocumentFragment) => {
  const d = document.createElement('div')
  d.append(frag)
  return d.innerHTML
}

// What Word puts on the clipboard (trimmed from a real copy: Office's
// namespaces, a style block, conditional comments, lists as paragraphs).
const WORD = `<html xmlns:o="urn:schemas-microsoft-com:office:office"><head><style>p.MsoNormal{margin:0}</style></head><body lang=EN-GB>
<!--StartFragment--><p class=MsoNormal><b><span style='font-family:"Calibri",sans-serif;color:#C00000'>Agenda</span></b><o:p></o:p></p>
<p class=MsoListParagraphCxSpFirst style='text-indent:-18.0pt;mso-list:l0 level1 lfo1'><![if !supportLists]><span style='font-family:Symbol'><span style='mso-list:Ignore'>·<span style='font:7.0pt "Times New Roman"'>&nbsp;&nbsp; </span></span></span><![endif]>Welcome<o:p></o:p></p>
<p class=MsoListParagraphCxSpMiddle style='margin-left:72.0pt;text-indent:-18.0pt;mso-list:l0 level2 lfo1'><![if !supportLists]><span style='mso-list:Ignore'>o<span>&nbsp; </span></span><![endif]>Coffee<o:p></o:p></p>
<p class=MsoListParagraphCxSpLast style='text-indent:-18.0pt;mso-list:l0 level1 lfo1'><![if !supportLists]><span style='mso-list:Ignore'>·<span>&nbsp; </span></span><![endif]>Plans<o:p></o:p></p>
<p class=MsoListParagraph style='text-indent:-18.0pt;mso-list:l1 level1 lfo2'><![if !supportLists]><span style='mso-list:Ignore'>1.<span>&nbsp; </span></span><![endif]>First<o:p></o:p></p>
<p class=MsoNormal align=center style='text-align:center'><i>Thanks</i><o:p></o:p></p>
<p class=MsoNormal><img width=200 src="file:///C:/Users/x/AppData/Local/Temp/msohtmlclip1/01/clip_image001.png"></p>
<!--EndFragment--></body></html>`

// What Google Docs puts on the clipboard: everything in a bold tag that is
// not bold, and bold and italic as styles on spans.
const GDOCS = `<meta charset="utf-8"><b style="font-weight:normal;" id="docs-internal-guid-1234"><p dir="ltr" style="line-height:1.38;margin-top:0pt;"><span style="font-size:11pt;font-family:Arial;color:#000000;font-weight:700;">Bold</span><span style="font-size:11pt;font-family:Arial;font-style:italic;"> italic</span><span style="text-decoration:underline;"> under</span></p><ul><li dir="ltr" style="list-style-type:disc;"><p dir="ltr"><span>Item</span></p></li></ul><table><tbody><tr><td style="border:1px solid #000" colspan="2"><p>Cell</p></td></tr></tbody></table></b><img src="https://lh3.googleusercontent.com/x.png" width="100">`

describe('pasting', () => {
  it('Word: lists become lists, nested by level, with the bullet characters gone', () => {
    const out = html(cleanPastedHtml(WORD))
    expect(out).toContain('<ul><li>Welcome<ul><li>Coffee</li></ul></li><li>Plans</li></ul>')
    expect(out).toContain('<ol><li>First</li></ol>')
    expect(out).not.toContain('·')
    expect(out).not.toMatch(/mso|Mso|o:p|StartFragment|class=|Calibri|C00000/)
  })
  it('Word: bold, italic and alignment stay; local file pictures go', () => {
    const out = html(cleanPastedHtml(WORD))
    expect(out).toContain('<b>Agenda</b>')
    // Held under another name, so parsing applies no inline style (editor/schema.ts reads it).
    expect(out).toContain('<p hearth-style="text-align:center"><i>Thanks</i></p>')
    expect(out).not.toContain('<img')
  })
  it('Google Docs: styles become tags, the wrapper goes, pictures on other spaces go', () => {
    const out = html(cleanPastedHtml(GDOCS))
    expect(out).not.toContain('docs-internal-guid')
    expect(out).toContain('<strong>Bold</strong>')
    expect(out).toContain('<em> italic</em>')
    expect(out).toContain('<u> under</u>')
    expect(out).toContain('<ul><li><p>Item</p></li></ul>')
    expect(out).toContain('<td colspan="2"><p>Cell</p></td>')
    expect(out).not.toMatch(/style="(?!text-align)|font-size|lh3|dir=/)
    expect(out).not.toMatch(/\sstyle=/)
  })
  it('keeps pictures that came as data, and no script survives', () => {
    const out = html(cleanPastedHtml('<p onclick="x()">Hi<script>alert(1)</script><img src="data:image/png;base64,iVBORw0KGgo=" alt="a"><img src="data:image/svg+xml;base64,PHN2Zz4="></p>'))
    expect(out).toBe('<p>Hi<img src="data:image/png;base64,iVBORw0KGgo=" alt="a"></p>')
  })
})
