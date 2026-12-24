// Printing a PDF in Chrome and Edge on a computer: a PDF of exactly the
// chosen pages, in a hidden frame the browser prints as a PDF
// (screens/pdf/print/send.ts). Chromium's headless shell has no PDF
// viewer, so this runs in Chromium itself.
import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { watchPolicy } from './helpers'
import { open, person } from './pdfpage'
import { makePdf } from './pdfgen'
import { dialog, lastPdf, pressPrint, read, record, send } from './pdfprint'

test.use({ channel: 'chromium' })
test.beforeEach(({}, info) => { test.skip(info.project.name !== 'desktop', "Chrome's PDF viewer, on a computer") })
test.setTimeout(180_000)

const fx = (n: string) => readFileSync(new URL(`fixtures/${n}`, import.meta.url))

test('the frame holds exactly the chosen pages, as a PDF', async ({ page, baseURL }, info) => {
  await record(page)
  const csp = watchPolicy(page)
  const s = await person(page, info, baseURL!, 'printframe')
  const id = await s.upload('/Report.pdf', makePdf(Array.from({ length: 12 }, (_, i) => ({ w: i === 4 ? 600 : 400, h: i === 4 ? 400 : 600, lines: [`Page number ${i + 1}`] }))))
  await open(page, id)
  expect(await page.evaluate(() => navigator.pdfViewerEnabled)).toBe(true)
  const sent: string[] = []
  page.on('request', (r) => { if (r.url().startsWith('http') && !r.url().includes('/assets/')) sent.push(`${r.method()} ${r.url()}`) })
  await pressPrint(page, info)
  const d = dialog(page)
  await d.getByRole('radio', { name: 'Pages', exact: true }).check()
  await d.getByLabel('Page numbers').fill('1-3, 5, 8-10')
  await send(page)
  const got = await read(await lastPdf(page))
  expect(got.map((p) => p.text)).toEqual([1, 2, 3, 5, 8, 9, 10].map((n) => `Page number ${n}`))
  expect(got.map((p) => p.width)).toEqual([400, 400, 400, 600, 400, 400, 400])
  // Made in the browser: the server is asked for nothing.
  expect(sent.filter((r) => !r.startsWith('GET'))).toEqual([])

  // The browser really shows it: the page's policy lets its viewer in.
  await page.evaluate(() => {
    const f = document.querySelector<HTMLElement>('.pdf-print-frame')!
    f.style.cssText = 'visibility:visible;width:900px;height:700px;z-index:1000'
  })
  await page.waitForTimeout(2500)
  await page.screenshot({ path: `screenshots/${info.project.name}/pdf-print-frame.png` })
  expect(csp).toEqual([])
})

test('marks left out, a typed value kept, a protected copy still protected', async ({ page, baseURL }, info) => {
  await record(page)
  const s = await person(page, info, baseURL!, 'printframemarks')
  const id = await s.upload('/W-9.pdf', fx('fw9.pdf'))
  const etag = (await s.json('GET', `/pdf/${id}`)).etag
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: [{ op: 'note', page: 1, point: [200, 200], text: 'Check this' }] })
  await open(page, id)
  const field = page.locator('.annotationLayer input[type="text"]').first()
  await field.fill('Alex Morgan')
  const d = dialog(page)
  const print = async (marks: boolean) => {
    await pressPrint(page, info)
    await d.getByRole('radio', { name: /^Current page/ }).check()
    await d.getByRole('checkbox', { name: 'Comments and marks' }).setChecked(marks)
    await send(page)
    const pages = await read(await lastPdf(page))
    expect(pages).toHaveLength(1)
    return pages[0].notes
  }
  const all = await print(true)
  expect(all.map((n) => n.kind)).toContain('Text')
  expect(all.map((n) => n.value)).toContain('Alex Morgan')
  const without = await print(false)
  expect(without.map((n) => n.kind)).not.toContain('Text')
  expect(without.map((n) => n.value)).toContain('Alex Morgan')
  expect(without.filter((n) => n.kind === 'Widget')).toHaveLength(all.filter((n) => n.kind === 'Widget').length)
  // Printing saved nothing: the value is still to be saved.
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled()
})

test('300 pages less one, without freezing the tab', async ({ page, baseURL }, info) => {
  await record(page)
  const s = await person(page, info, baseURL!, 'printframelong')
  const id = await s.upload('/Long.pdf', fx('long-300.pdf'))
  await open(page, id)
  await pressPrint(page, info)
  await dialog(page).getByRole('radio', { name: 'Pages', exact: true }).check()
  await dialog(page).getByLabel('Page numbers').fill('2-300')
  await page.evaluate(() => {
    const w = window as unknown as { gap: number }
    w.gap = 0
    let last = performance.now()
    const tick = (t: number) => { w.gap = Math.max(w.gap, t - last); last = t; requestAnimationFrame(tick) }
    requestAnimationFrame(tick)
  })
  const t = Date.now()
  await send(page)
  const gap = await page.evaluate(() => (window as unknown as { gap: number }).gap)
  console.log(`[${info.project.name}] 299 of 300 pages in ${Date.now() - t} ms, longest frame ${Math.round(gap)} ms`)
  expect(gap).toBeLessThan(1000)
  expect(await read(await lastPdf(page))).toHaveLength(299)
})
