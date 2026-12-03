// A backlog for text recognition, for measuring that it never slows the
// app (docs/performance.md, "Text recognition in the background"): with
// E2E_OCR_BACKLOG=N, N scanned PDFs of three pages each (pictures of
// text, no text layer, each one different bytes) are put in a new
// person's files, and the recognition rates raised so the "ocr" lane
// reads without a pause. The spec does not wait for them: the speed
// specs then run against the same server (E2E_BASE_URL) while the lane
// works. Skipped without the variable, so the everyday run never makes
// the backlog. Named to sort first: one run of it with the speed specs
// (--workers 1) makes the backlog and then measures while it is read,
// which is how scripts/ocr-speed.sh and a run on the test machine do it.
import { expect, test } from '@playwright/test'
import { adminPassword, api, makeUser, password, unique } from './helpers'

const n = Number(process.env.E2E_OCR_BACKLOG || 0)

test('make a backlog of scans for text recognition', async ({ page, baseURL }, info) => {
  test.skip(!n, 'E2E_OCR_BACKLOG not set')
  test.setTimeout(30 * 60_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const st = (await admin.call('GET', '/admin/index')) as { ocrPossible: boolean; settings: Record<string, unknown> }
  expect(st.ocrPossible, 'the PDF engine and its models').toBe(true)
  await admin.call('PUT', '/admin/index', { ...st.settings, ocr: true, ocrRateDay: 10000, ocrRateNight: 10000 })
  const who = unique(info, 'scans')
  await makeUser(baseURL!, who)
  const c = await api(baseURL!, who, password)
  await c.call('POST', '/files/folder', { path: '/Scans' })
  await page.goto('/')
  for (let i = 0; i < n; i++) {
    const ids: number[] = []
    for (let p = 1; p <= 3; p++) {
      // A page of a letter drawn in the browser's canvas, at about
      // 150 dpi; the number makes every file's bytes its own.
      const png = await page.evaluate(([i, p]) => {
        const c = document.createElement('canvas')
        c.width = 1240
        c.height = 1754
        const g = c.getContext('2d')!
        g.fillStyle = '#fff'
        g.fillRect(0, 0, c.width, c.height)
        g.fillStyle = '#111'
        g.font = '28px serif'
        for (let l = 0; l < 40; l++) g.fillText(`Letter ${i} page ${p}, line ${l}: the patient was seen on the ward and given amoxicillin.`, 80, 120 + l * 38)
        return c.toDataURL('image/png').split(',')[1]
      }, [i, p])
      const path = `/Scans/letter-${i}-${p}.png`
      await c.raw('PUT', '/files/content?path=' + encodeURIComponent(path), Buffer.from(png, 'base64'), 'image/png')
      ids.push(((await c.call('GET', '/files/stat?path=' + encodeURIComponent(path))) as { id: number }).id)
    }
    await c.call('POST', '/pdf/new', { folder: '/Scans', name: `Letter ${i}`, from: 'images', images: ids })
  }
  await c.dispose()
  await admin.dispose()
})
