// A PDF exported to Word, PowerPoint, RTF and a web page (the PDF
// workspace's More tools > Export, POST /pdf/{id}/export, written by the
// engine's doc_export_office), clicked through as a person would, and
// each file read back: that it opens (a whole zip whose parts are
// well-formed XML and whose links all land, balanced RTF, an HTML page
// the browser parses), that it keeps the text in reading order (page
// two's two columns one after the other, left before right), the table
// as a table with its cells, the picture, and the fonts by their family
// names. The PDF is fixtures/export.pdf (export.typ: a heading,
// paragraphs, a table and a picture, then two columns). The Office
// engine is not on GitHub, so a file is read here rather than opened in
// it; the live check opens them in LibreOffice too (docs/performance.md
// is not involved: no speed budget here).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { isPhone } from './helpers'
import { inOrder, rtfText, unzip, xmlText } from './officefile'
import { open, panelOverlaps, person, tool } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
const shots = process.env.PDF_TOOLS_SHOTS ?? 'screenshots/pdf-tools'
test.setTimeout(240_000)

// What a reader of the exported file must meet, in this order: page
// one's heading, text, table (row by row), caption and closing line,
// then page two's left column top to bottom and only then its right.
const TABLE = ['Fruit', 'Rows', 'Yield', 'Apples', 'Twelve', 'Heavy', 'Pears', 'Seven', 'Moderate', 'Plums', 'Four', 'Light']
const ORDER = [
  'Orchard Survey Report', 'The orchard survey counted every tree', ...TABLE, 'The terrace at dusk.', 'The survey closes with a note on the hedges',
  'Alpha begins the left column', 'Bravo is the second paragraph of the left column', 'Charlie ends the left column.',
  'Delta begins the right column', 'Echo is the second paragraph of the right column', 'Foxtrot ends the right column.',
]

// blank runs fn in a page of its own with no Content-Security-Policy:
// Hearth's pages require Trusted Types, which DOMParser's plain strings
// are not, and the files read here are not Hearth's pages.
async function blank<A, R>(page: Page, fn: (arg: A) => R | Promise<R>, arg: A): Promise<R> {
  const p = await page.context().newPage()
  try {
    await p.goto('about:blank')
    return (await p.evaluate(fn as (arg: unknown) => unknown, arg)) as R
  } finally {
    await p.close()
  }
}

// wellFormed lists the XML parts the browser's own parser refuses, as
// Word and PowerPoint would.
async function wellFormed(page: Page, parts: Map<string, Buffer>) {
  const xml = [...parts].filter(([n]) => /\.(xml|rels)$/.test(n)).map(([n, b]) => [n, b.toString('utf8')])
  expect(xml.length, 'XML parts').toBeGreaterThan(3)
  return blank(page, (xml: string[][]) => xml.filter(([, s]) => new DOMParser().parseFromString(s, 'application/xml').querySelector('parsererror')).map(([n]) => n), xml)
}

// danglingLinks lists the relationships (word/_rels/document.xml.rels
// and the like) whose target is not in the zip: a picture or part named
// but missing, which Word reports as a damaged file.
function danglingLinks(parts: Map<string, Buffer>) {
  const out: string[] = []
  for (const [name, body] of parts) {
    const m = /^(.*?)_rels\/([^/]*)\.rels$/.exec(name)
    if (!m) continue
    for (const r of body.toString('utf8').matchAll(/<Relationship\b[^>]*>/g)) {
      if (/TargetMode="External"/.test(r[0])) continue
      const target = /Target="([^"]+)"/.exec(r[0])?.[1] ?? ''
      // A target is relative to the folder of the part the .rels file is for.
      const steps = (target.startsWith('/') ? target.slice(1) : m[1] + target).split('/')
      const path: string[] = []
      for (const p of steps) p === '..' ? path.pop() : p !== '.' && path.push(p)
      if (!parts.has(path.join('/'))) out.push(`${name}: ${target}`)
    }
  }
  return out
}

// exportAs runs Export in the panel and returns the new file's bytes.
async function exportAs(page: Page, s: Awaited<ReturnType<typeof person>>, format: string) {
  const panel = page.locator('aside.pdf-panel')
  await panel.getByLabel('Format').selectOption(format)
  // The form's own button (the tool's heading is a button named Export too).
  await panel.locator('form').getByRole('button', { name: 'Export', exact: true }).click()
  await expect(panel.locator('[role=status]').filter({ hasText: `Made export.${format}` }).first()).toBeVisible({ timeout: 90_000 })
  return s.raw(`/export.${format}`)
}

test('a PDF exported to Word, PowerPoint, RTF and a web page opens and keeps its text in reading order', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfexport')
  const id = await s.upload('/export.pdf', fx('export.pdf'))
  await open(page, id)
  await tool(page, 'More tools')
  const panel = page.locator('aside.pdf-panel')
  const head = panel.getByRole('button', { name: 'Export', exact: true }).first()
  await head.click()
  await expect(panel.getByLabel('Format')).toBeVisible()
  expect(await panelOverlaps(page), 'the Export form').toEqual([])
  await page.screenshot({ path: `${shots}/${info.project.name}-export-form.png` })

  // Word: one document, its table as a table, the picture embedded,
  // the fonts by family ("Libertinus Serif", never the PDF's
  // "LibertinusSerif-Regular-Identity-H" or a form of it).
  const docx = unzip(await exportAs(page, s, 'docx'))
  for (const part of ['[Content_Types].xml', '_rels/.rels', 'word/document.xml', 'word/_rels/document.xml.rels']) expect(docx.has(part), part).toBe(true)
  expect(await wellFormed(page, docx), 'Word: parts that do not parse').toEqual([])
  expect(danglingLinks(docx), 'Word: links to missing parts').toEqual([])
  const doc = docx.get('word/document.xml')!.toString('utf8')
  expect(inOrder(xmlText(doc), ORDER), 'Word: reading order').toBeNull()
  const tables = [...doc.matchAll(/<w:tbl>[\s\S]*?<\/w:tbl>/g)].map((m) => m[0])
  expect(tables, 'Word: one table').toHaveLength(1)
  const rows = [...tables[0].matchAll(/<w:tr[ >][\s\S]*?<\/w:tr>/g)].map((r) => [...r[0].matchAll(/<w:tc>[\s\S]*?<\/w:tc>/g)].map((c) => xmlText(c[0])))
  expect(rows, 'Word: the table row by row').toEqual([TABLE.slice(0, 3), TABLE.slice(3, 6), TABLE.slice(6, 9), TABLE.slice(9, 12)])
  // Each cell in the face its column was measured for (in the body's
  // wider sans, "Apples" broke as "Apple|s").
  expect((tables[0].match(/w:ascii="Libertinus Serif"/g) ?? []).length, 'Word: every cell in its font').toBe(12)
  expect(doc, 'Word: the picture drawn').toMatch(/<w:drawing>[\s\S]*?r:embed="[^"]+"/)
  expect([...docx.keys()].filter((n) => /^word\/media\/.+\.(png|jpe?g)$/.test(n)), 'Word: the picture in the file').toHaveLength(1)
  const wordFonts = [...new Set([...doc.matchAll(/w:ascii="([^"]+)"/g)].map((m) => m[1]))]
  expect(wordFonts, 'Word: fonts by family').toEqual(['Libertinus Serif'])

  // PowerPoint: a slide a page; page one's heading as its title, its
  // table and picture; page two's columns in order (no slide title is
  // made from a line of body text, which put the right column's last
  // line first).
  const pptx = unzip(await exportAs(page, s, 'pptx'))
  for (const part of ['[Content_Types].xml', 'ppt/presentation.xml', 'ppt/slides/slide1.xml', 'ppt/slides/slide2.xml']) expect(pptx.has(part), part).toBe(true)
  expect(pptx.has('ppt/slides/slide3.xml'), 'PowerPoint: two slides').toBe(false)
  expect(await wellFormed(page, pptx), 'PowerPoint: parts that do not parse').toEqual([])
  expect(danglingLinks(pptx), 'PowerPoint: links to missing parts').toEqual([])
  const slide1 = pptx.get('ppt/slides/slide1.xml')!.toString('utf8')
  const slide2 = pptx.get('ppt/slides/slide2.xml')!.toString('utf8')
  expect(inOrder(xmlText(slide1) + ' ' + xmlText(slide2), ORDER), 'PowerPoint: reading order').toBeNull()
  expect(xmlText(slide1).startsWith('Orchard Survey Report'), 'PowerPoint: the heading first').toBe(true)
  expect(xmlText(slide2).startsWith('Alpha begins'), 'PowerPoint: the left column first').toBe(true)
  expect(slide1, 'PowerPoint: the table').toMatch(/<a:tbl>/)
  expect((slide1.match(/<a:tr\b/g) ?? []).length, 'PowerPoint: four rows').toBe(4)
  expect(slide1, 'PowerPoint: the picture').toMatch(/<p:pic>[\s\S]*?r:embed="[^"]+"/)

  // RTF: balanced, the text in order, the table's four rows, the
  // picture, the fonts by family.
  const rtf = (await exportAs(page, s, 'rtf')).toString('latin1')
  expect(rtf.startsWith('{\\rtf1'), 'RTF: its header').toBe(true)
  expect(inOrder(rtfText(rtf), ORDER), 'RTF: reading order').toBeNull()
  expect((rtf.match(/\\trowd/g) ?? []).length, 'RTF: four table rows').toBe(4)
  expect(rtf, 'RTF: the picture').toMatch(/\\pict\\(png|jpeg)blip/)
  const rtfFonts = /\{\\fonttbl([\s\S]*?)\}\s*\{\\colortbl/.exec(rtf)?.[1] ?? ''
  expect(rtfFonts, 'RTF: fonts by family').toContain(' Libertinus Serif;')
  expect(rtfFonts, 'RTF: no PDF encoding in a font name').not.toMatch(/Identity|LibertinusSerif/)

  // A web page: parsed by the browser, the text in order, a table of
  // four rows, the picture shown (it decodes), named after the file.
  const html = (await exportAs(page, s, 'html')).toString('utf8')
  const read = await blank(page, async (html: string) => {
    const d = new DOMParser().parseFromString(html, 'text/html')
    const img = d.querySelector('img')
    let drawn = 0
    if (img) {
      const i = new Image()
      i.src = img.getAttribute('src') ?? ''
      await i.decode().catch(() => {})
      drawn = i.naturalWidth
    }
    return { title: d.title, text: d.body.textContent ?? '', rows: d.querySelectorAll('table tr').length, drawn }
  }, html)
  expect(inOrder(read.text, ORDER), 'HTML: reading order').toBeNull()
  expect(read.rows, 'HTML: four table rows').toBe(4)
  expect(read.drawn, 'HTML: the picture decodes').toBeGreaterThan(0)
  expect(read.title, 'HTML: titled after the file').toBe('export')

  if (isPhone(info)) await panel.getByRole('button', { name: 'Close panel' }).click()
})
