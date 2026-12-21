// The PDF screens on an older engine (e2e/old-engine.ts): the built-ins
// pdf.js needs that Chrome 109, Android WebView 124, Firefox ESR 128 and
// iOS 18.0 lack are taken away, so the reader and the PDF workspace draw
// only through Hearth's fills (web/src/lib/compat), on the page and in
// pdf.js's worker. Run by the old-* projects at desktop and phone width
// (Chromium) and on an iPhone (WebKit); E2E_OLD_ENGINE=1 adds the PDF
// workspace's, the reader's and the PDF editor's whole specs.
//
// fixtures/doc.pdf is Hearth's own two-page test PDF.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test } from '@playwright/test'
import { makeUser, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'
import { filledHere, oldEngine } from './old-engine'
import { open, startText } from './pdfpage'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
oldEngine(test)

test('a PDF in the reader and the PDF workspace, edited, on an older engine', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  const name = unique(info, 'old')
  await makeUser(baseURL!, name)
  const id = await uploadFile(baseURL!, name, '/doc.pdf', fx('doc.pdf'))
  await signIn(page, name, password)
  await signedIn(page)

  // The reader: the page drawn and its text laid over it. Check the
  // first save before leaving. WebKit can report an access error on
  // navigation while the reader's final PUT is still returning 200.
  const saved = page.waitForResponse((r) =>
    r.request().method() === 'PUT' && r.url().endsWith(`/reader/${id}/progress`))
  await page.goto(`/reader/${id}`)
  const first = page.locator('.rpdf-page[data-page="1"]')
  await expect(first.locator('canvas')).toBeAttached()
  await expect(first.locator('.textLayer')).toContainText('Hearth test PDF')
  expect(await filledHere(page), 'the reader ran on the fills alone').toEqual([])
  expect((await saved).ok()).toBe(true)
  await shot(page, info, 'old-engine-1-reader')

  // The PDF workspace (pdf.js's own viewer) and its Edit mode.
  await open(page, id)
  await expect(page.locator('.page[data-page-number="1"] .textLayer')).toContainText('Hearth test PDF')
  expect(await filledHere(page), 'the workspace ran on the fills alone').toEqual([])
  await startText(page)
  await shot(page, info, 'old-engine-2-workspace')

  expect(errors, 'no script errors').toEqual([])
  expect(policy).toEqual([])
})
