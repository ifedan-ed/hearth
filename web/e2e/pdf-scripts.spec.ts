// Text the PDF engine writes itself, in every script the bundled fonts
// cover: a new PDF from text (Yoruba with tones, Arabic with dots and
// hamza, Hebrew, Devanagari, Chinese, emoji, right to left with digits)
// and Add text in Yoruba and Arabic, shown in Hearth's viewer (pdf.js), whose
// text layer reads them back from the files' /ToUnicode; and the form
// layer, whose inputs take their direction from what is typed (dir="auto").
// Before, the engine refused all of these but Latin, Greek and Cyrillic.
// Needs the PDF engine (scripts/build-pdf-engine.sh) and typst/fonts.
import { writeFileSync } from 'node:fs'
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { signaturePNG } from './pdf-input'
import { canvasOf, clickAt, open, person, tool, type Rect } from './pdfpage'

test.setTimeout(120_000)

const lines = [
  'Ẹ kú àbọ̀, Adéṣọlá Ọlọ́rùn ẹ́',
  'علي أحمد محمد يوسف شريف',
  'שלום עולם',
  'नमस्ते किरण',
  '王芳 合同 签名',
  'Done 😀 👍🏽',
  'لاغوس 2026 رقم 15',
]

// view opens a PDF in the workspace and waits for its first page and its
// text layer to be drawn.
async function view(page: Page, id: number) {
  await page.goto(`/pdf/${id}`)
  const first = page.locator('.page[data-page-number="1"][data-loaded="true"]')
  await expect(first.locator('canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(first.locator('.textLayer span').first()).toBeAttached({ timeout: 15_000 })
  return first
}

// text is the page's text layer as pdf.js read it, runs of space as one.
async function text(first: ReturnType<Page['locator']>) {
  return (await first.locator('.textLayer').innerText()).replace(/\s+/g, ' ')
}

// readsBack checks that pdf.js gives each script's text back once, each
// word whole: exactly, or for a line that reads from the right (rtl) with
// its words in the order they are drawn from the left, as pdf.js's text
// layer keeps them ("15 رقم 2026 لاغوس").
function readsBack(got: string, want: string, rtl = false) {
  const drawn = want.split(' ').reverse().join(' ')
  expect(got.includes(want) || (rtl && got.includes(drawn)), `${want} in ${got}`).toBe(true)
}

async function owner(baseURL: string, info: TestInfo, name: string) {
  const who = unique(info, name)
  await makeUser(baseURL, who)
  return who
}

test('a new PDF from text in every script', async ({ page, baseURL }, info) => {
  const who = await owner(baseURL!, info, 'scr')
  const a = await api(baseURL!, who, password)
  const made = await a.call('POST', '/pdf/new', { folder: '/', name: 'Àkọsílẹ̀.pdf', from: 'text', text: lines.join('\n') })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  const first = await view(page, made.id)
  const got = await text(first)
  lines.forEach((l, i) => readsBack(got, l, [1, 2, 6].includes(i)))
  await first.evaluate((el) => el.scrollIntoView({ block: 'start' }))
  await page.waitForTimeout(500)
  await shot(page, info, 'pdf-scripts-new')
})

test('Add text in Yoruba and Arabic', async ({ page, baseURL }, info) => {
  const who = await owner(baseURL!, info, 'adt')
  const a = await api(baseURL!, who, password)
  const made = await a.call('POST', '/pdf/new', { folder: '/', name: 'Fọ́ọ̀mù.pdf', from: 'text', text: 'Contract\nThe parties agree.' })
  const doc = await a.call('GET', `/pdf/${made.id}`)
  await a.call('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops: [
    { op: 'add_text', page: 1, point: [72, 200], text: 'Ọlọ́rùn Adéṣọlá ẹ́ ṣé', size: 16 },
    { op: 'add_text', page: 1, point: [72, 260], text: 'محمد يوسف 2026', size: 16 },
  ] })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  const first = await view(page, made.id)
  const got = await text(first)
  readsBack(got, 'Ọlọ́rùn Adéṣọlá ẹ́ ṣé')
  expect(got).toContain('2026')
  await shot(page, info, 'pdf-scripts-add-text')
})

test('form fields read in the direction of what is typed', async ({ page, baseURL }, info) => {
  const who = await owner(baseURL!, info, 'frm')
  const a = await api(baseURL!, who, password)
  const made = await a.call('POST', '/pdf/new', { folder: '/', name: 'Form.pdf', from: 'blank', pages: 1 })
  const doc = await a.call('GET', `/pdf/${made.id}`)
  await a.call('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops: [
    { op: 'add_field', page: 1, rect: [72, 100, 400, 130], type: 'text', name: 'city' },
  ] })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  // A blank page has no text layer: its canvas is enough.
  await page.goto(`/pdf/${made.id}`)
  const first = page.locator('.page[data-page-number="1"][data-loaded="true"]')
  await expect(first.locator('canvas').first()).toBeVisible({ timeout: 30_000 })
  const input = first.locator('.annotationLayer input').first()
  await expect(input).toHaveAttribute('dir', 'auto', { timeout: 15_000 })
  await input.fill('لاغوس 2026')
  await expect(input).toHaveValue('لاغوس 2026')
  await shot(page, info, 'pdf-scripts-form')
})

// ink counts the dark points of a canvas inside a box, given in points
// from the page's top left (rect) on a page width points wide.
const ink = (canvas: Locator, rect: Rect, width: number) => canvas.evaluate((el, [r, w]) => {
  const c = el as HTMLCanvasElement
  const k = c.width / w
  if (!c.width) return 0
  const d = c.getContext('2d')!.getImageData(Math.round(r[0] * k), Math.round(r[1] * k), Math.round((r[2] - r[0]) * k), Math.round((r[3] - r[1]) * k)).data
  let n = 0
  for (let i = 0; i < d.length; i += 4) if (d[i + 3] > 128 && d[i] + d[i + 1] + d[i + 2] < 300) n++
  return n
}, [rect, width] as const)

// typedPdf is a page as pdf.js saved it before the server drew typed
// letters: a text box and a field with no appearance, left to each
// program to draw.
function typedPdf(text: string) {
  const hex = '<FEFF' + [...Buffer.from(text, 'utf16le').swap16()].map((b) => b.toString(16).padStart(2, '0')).join('') + '>'
  const objs = [
    '<< /Type /Catalog /Pages 2 0 R /AcroForm << /Fields [5 0 R] /DR << /Font << /Helv 6 0 R >> >> /DA (/Helv 12 Tf 0 g) /NeedAppearances true >> >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 600 800] >>',
    '<< /Type /Page /Parent 2 0 R /Resources << >> /Annots [4 0 R 5 0 R] >>',
    `<< /Type /Annot /Subtype /FreeText /Rect [60 680 540 700] /F 4 /Border [0 0 0] /Rotate 0 /DA (/Helv 12 Tf 0 g) /Contents ${hex} >>`,
    `<< /Type /Annot /Subtype /Widget /FT /Tx /T (name) /Rect [60 600 540 624] /F 4 /P 3 0 R /DA (/Helv 12 Tf 0 g) /V ${hex} >>`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>',
  ]
  let out = '%PDF-1.7\n'
  const at = objs.map((o, i) => { const n = out.length; out += `${i + 1} 0 obj\n${o}\nendobj\n`; return n })
  const xref = out.length
  out += `xref\n0 7\n0000000000 65535 f \n${at.map((n) => `${String(n).padStart(10, '0')} 00000 n \n`).join('')}trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

// sign puts the signature on the page being signed, as a picture into the
// same file, and waits for that file to be back on screen.
async function sign(page: Page) {
  const layer = (await page.getByTestId('page-1').boundingBox())!
  await page.getByTestId('page-1').click({ position: { x: layer.width / 2, y: layer.height * 0.6 } })
  await expect(page.getByRole('img', { name: 'Your signature here' })).toBeVisible()
  await page.getByRole('checkbox', { name: 'Save as a copy' }).setChecked(false)
  await page.getByRole('button', { name: 'Sign', exact: true }).click()
  await expect(page).toHaveURL(/\/pdf\/\d+/, { timeout: 60_000 })
}

// The tab's later documents, the signed PDF and its signing page: letters
// that pdf.js draws with a font it makes up were left out of them, as the
// font's description was the first document's (web/scripts/
// pdfjs-worker-patches.mjs, 5). The signature makes the file another one.
test('text no program drew shows after Sign and on the signing page', async ({ page, baseURL }, info) => {
  test.skip(page.viewportSize()!.width < 1024, 'the Sign link of the toolbar')
  const s = await person(page, info, baseURL!, 'typ')
  await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
  const file = await s.upload('/Typed.pdf', typedPdf('Привет, Мир'))
  const box: Rect = [60, 100, 540, 120], field: Rect = [60, 176, 540, 200]
  const shown = page.locator(canvasOf(1)).first(), signing = page.locator('.sign-page canvas').first()
  const has = (c: Locator, r: Rect, message: string) => expect.poll(() => ink(c, r, 600), { message, timeout: 20_000 }).toBeGreaterThan(50)
  await open(page, file)
  await has(shown, box, 'the text box')
  for (const time of ['first', 'second']) {
    await page.getByRole('link', { name: 'Sign', exact: true }).click()
    await has(signing, box, `the text box on the ${time} signing page`)
    await has(signing, field, `the field on the ${time} signing page`)
    await sign(page)
    await has(shown, box, `the text box after the ${time} Sign`)
  }
})

// Typed in a text box and in a form's fields, saved and signed, with no
// reload between: the letters are on every page on the way.
test('typed letters stay on the page through Save and Sign', async ({ page, baseURL }, info) => {
  test.skip(page.viewportSize()!.width < 1024, 'the Sign link of the toolbar')
  const s = await person(page, info, baseURL!, 'tys')
  await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Form', from: 'blank', pages: 1 })
  const id = made.id as number
  const first = await s.json('GET', `/pdf/${id}`)
  await s.json('POST', `/pdf/${id}/edit`, { etag: first.etag, ops: [
    { op: 'add_field', page: 1, rect: [72, 100, 500, 130], type: 'text', name: 'mixed' },
    { op: 'add_field', page: 1, rect: [72, 150, 500, 180], type: 'text', name: 'plain' },
  ] })
  const text = 'Check ✓ 日本 Привет ك é'
  await open(page, id)
  await page.locator('.annotationLayer [name="mixed"]').fill(text)
  await page.locator('.annotationLayer [name="plain"]').fill('Ada Example')
  const width = await page.locator(canvasOf(1)).first().evaluate((c) => c.getBoundingClientRect().width)
  const box = (await page.locator('.page[data-page-number="1"]').boundingBox())!
  expect(width).toBeGreaterThan(0)
  // A blank page is A4 or Letter: its points follow from its shape.
  const points = box.height / box.width > 1.35 ? 595.28 : 612
  const height = points * box.height / box.width
  await tool(page, 'Text box')
  await clickAt(page, 1, 0.15, 0.35)
  await page.keyboard.insertText(text + ' ক')
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  // The one letter no font here has is named.
  await expect(page.getByText('No font here has these letters', { exact: false })).toContainText('ক', { timeout: 30_000 })
  const at: Rect = [72, height * 0.35 - 12, 500, height * 0.35 + 24]
  await expect.poll(() => ink(page.locator(canvasOf(1)).first(), at, points), { message: 'after Save' }).toBeGreaterThan(100)

  await page.getByRole('link', { name: 'Sign', exact: true }).click()
  const canvas = page.locator('.sign-page canvas').first()
  for (const [name, r] of [['text box', at], ['mixed', [74, 102, 498, 128]], ['plain', [74, 152, 498, 178]]] as [string, Rect][]) {
    await expect.poll(() => ink(canvas, r, points), { message: `${name} on the signing page` }).toBeGreaterThan(60)
  }
  await shot(page, info, 'pdf-scripts-signing-page')
  await sign(page)
  await expect.poll(() => ink(page.locator(canvasOf(1)).first(), at, points), { message: 'after Sign', timeout: 30_000 }).toBeGreaterThan(100)
  await shot(page, info, 'pdf-scripts-signed')
  writeFileSync(info.outputPath('typed-signed.pdf'), await s.raw('/Form.pdf'))
})

// A saved box is changed with the text it was given (not as read back off
// the page, where a line in two directions comes in another order), and
// what the file showed before goes.
test('a saved text box is changed again', async ({ page, baseURL }, info) => {
  test.skip(page.viewportSize()!.width < 1024, 'desktop editing')
  const s = await person(page, info, baseURL!, 'tyc')
  const { id } = await s.json('POST', '/pdf/new', { folder: '/', name: 'Again', from: 'blank', pages: 1 }) as { id: number }
  const text = 'محمد Ọlọ́rùn 日本 ✓ ক'
  const save = async () => {
    const put = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().includes(`/pdf/${id}/content`))
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    expect((await put).ok()).toBe(true)
  }
  await open(page, id)
  await tool(page, 'Text box')
  await clickAt(page, 1, 0.15, 0.35)
  await page.keyboard.insertText(text)
  await page.keyboard.press('Escape')
  await save()
  await open(page, id)
  await tool(page, 'Text box')
  const box = page.locator('.page[data-page-number="1"] .freeTextEditor')
  await box.dblclick()
  const typed = box.locator('[contenteditable=true]')
  await expect(typed).toHaveText(text)
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.insertText('Ж')
  await page.keyboard.press('Escape')
  await save()
  await open(page, id)
  await tool(page, 'Text box')
  await box.dblclick()
  await expect(typed).toHaveText('Ж')
})
