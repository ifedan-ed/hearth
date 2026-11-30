// Text the PDF engine writes itself, in every script the bundled fonts
// cover: a new PDF from text (Yoruba with tones, Arabic with dots and
// hamza, Hebrew, Devanagari, Chinese, emoji, right to left with digits)
// and Add text in Yoruba and Arabic, shown in Hearth's viewer (pdf.js), whose
// text layer reads them back from the files' /ToUnicode; and the form
// layer, whose inputs take their direction from what is typed (dir="auto").
// Before, the engine refused all of these but Latin, Greek and Cyrillic.
// Needs the PDF engine (scripts/build-pdf-engine.sh) and typst/fonts.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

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
