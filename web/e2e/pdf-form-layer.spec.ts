// A PDF's form fields sit exactly on their places: pdf.js draws each
// field of the file as an element over the page (its annotation layer),
// and nothing of Hearth's may move or resize it. On 2026-11-25 the shared
// phone rules (44 px fields, 16 px type, restyled check boxes) reached
// those elements and the W-9's fields were drawn far from their lines.
// For several fields of the W-9 (fixtures/fw9.pdf, a US government work)
// at three zoom levels, each field's element must cover the field's
// rectangle from the file mapped through the page's box, within two
// pixels, and a typed value must stay inside its field.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, request, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { multilinePdf, editMultiline } from './pdf-input'
import { open, person, tool } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(180_000)

type Field = { name: string; type: string; page: number; rect: [number, number, number, number] }

test('Backspace and Delete edit a multiline PDF field after switching from Draw to Fill & Sign', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'multiline')
  const id = await s.upload('/Multiline.pdf', multilinePdf())
  await open(page, id)
  await editMultiline(page)
})

// measure compares each field's element with its rectangle on page 1, in
// CSS pixels; answers the largest error and the fields not found.
// pdf.js may be drawing the page again for a moment (after a zoom): that
// moment is waited out. While it draws, the page carries the class
// "loading" (data-loaded may still say "true" from the last draw) and its
// form layer is hidden, so every field measures as a 0 x 0 box at the
// corner; on a slow runner (GitHub's WebKit lane) the 800 ms after a zoom
// were not always enough, and all fields read as missing (the failed
// run's trace has exactly that page at the measurement).
async function measure(page: Page, fields: Field[]) {
  for (let i = 0; i < 40; i++) {
    const m = await measureOnce(page, fields)
    if (m) return m
    await page.waitForTimeout(250)
  }
  throw new Error('page 1 and its form layer never settled')
}

async function measureOnce(page: Page, fields: Field[]) {
  return page.evaluate((fields) => {
    const div = document.querySelector('.page[data-page-number="1"]') as HTMLElement | null
    const layer = div?.querySelector<HTMLElement>('.annotationLayer')
    if (!div || div.dataset.loaded !== 'true' || div.classList.contains('loading') || !layer || layer.hidden || !layer.querySelector('section')) return null
    const pr = div.getBoundingClientRect()
    const k = div.clientWidth / 612 // the W-9 is 612 points wide
    const left = pr.left + div.clientLeft, top = pr.top + div.clientTop
    const sections = [...div.querySelectorAll<HTMLElement>('.annotationLayer section')]
    let worst = 0
    let which = ''
    const missing: string[] = []
    for (const f of fields) {
      const want = { x: left + f.rect[0] * k, y: top + f.rect[1] * k, w: (f.rect[2] - f.rect[0]) * k, h: (f.rect[3] - f.rect[1]) * k }
      let best: DOMRect | null = null, d = Infinity
      for (const s of sections) {
        const r = s.getBoundingClientRect()
        const dd = Math.hypot(r.x - want.x, r.y - want.y)
        if (dd < d) { d = dd; best = r }
      }
      if (!best || d > 40) { missing.push(f.name); continue }
      // The section, and the control inside it.
      const ctl = [...div.querySelectorAll<HTMLElement>('.annotationLayer section input, .annotationLayer section select, .annotationLayer section textarea')]
        .map((c) => c.getBoundingClientRect()).find((c) => Math.abs(c.x - best!.x) < 3 && Math.abs(c.y - best!.y) < 3)
      for (const [what, r] of (ctl ? [['field', best], ['control', ctl]] : [['field', best]]) as [string, DOMRect][]) {
        const e = Math.max(Math.abs(r.x - want.x), Math.abs(r.y - want.y), Math.abs(r.width - want.w), Math.abs(r.height - want.h))
        if (e > worst) {
          worst = e
          which = `${f.name} (${what}): at ${r.x.toFixed(1)},${r.y.toFixed(1)} ${r.width.toFixed(1)}x${r.height.toFixed(1)}, want ${want.x.toFixed(1)},${want.y.toFixed(1)} ${want.w.toFixed(1)}x${want.h.toFixed(1)}`
        }
      }
    }
    return { worst, which, missing }
  }, fields)
}

test('a PDF\'s form fields sit on their places at every zoom', async ({ page, baseURL }) => {
  const name = unique(test.info(), 'formlayer')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
  const up = await ctx.put('/api/v1/files/content?path=%2Fw9.pdf', { data: fx('fw9.pdf'), headers: { 'X-CSRF-Token': csrf } })
  const id = (await up.json()).id as number
  const all = (await (await ctx.get(`/api/v1/pdf/${id}/fields`, { headers: { 'X-CSRF-Token': csrf } })).json()).fields as Field[]
  // Text fields and check boxes of page 1: lines 1, 2, the tax boxes, the
  // address, the TIN boxes.
  const fields = all.filter((f) => f.page === 1 && f.rect && (f.type === 'text' || f.type === 'checkbox')).slice(0, 12)
  expect(fields.length).toBeGreaterThan(6)

  await page.goto(`/pdf/${id}`)
  await expect(page.locator('.page[data-page-number="1"] .annotationLayer section').first()).toBeAttached({ timeout: 30_000 })
  const zoom = async (label?: string) => {
    if (label) await tool(page, label)
    await page.waitForTimeout(800)
    await expect(page.locator('.page[data-page-number="1"] .annotationLayer section').first()).toBeAttached()
  }
  for (const step of [undefined, 'Zoom in', 'Zoom out', 'Zoom out']) {
    await zoom(step)
    const m = await measure(page, fields)
    expect(m.missing, `fields without an element (${step ?? 'fit'})`).toEqual([])
    expect(m.worst, `largest misplacement in CSS px (${step ?? 'fit'}): ${m.which}`).toBeLessThanOrEqual(2)
  }
  // A typed value stays inside its field, in type no taller than it.
  const first = page.locator('.page[data-page-number="1"] .annotationLayer input[type="text"]').first()
  await first.scrollIntoViewIfNeeded()
  await first.fill('Ada Lovelace')
  const fit = await first.evaluate((el) => {
    const s = el.closest('section')!.getBoundingClientRect(), r = el.getBoundingClientRect()
    return { inside: r.x >= s.x - 1 && r.y >= s.y - 1 && r.right <= s.right + 1 && r.bottom <= s.bottom + 1, font: parseFloat(getComputedStyle(el).fontSize), h: s.height }
  })
  expect(fit.inside).toBe(true)
  expect(fit.font).toBeLessThanOrEqual(fit.h)
})
