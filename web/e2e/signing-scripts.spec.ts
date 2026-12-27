// Signers named in other scripts, end to end: a Yoruba signer (dots below
// and tones, ẹ́ with no precomposed form) signs a PDF themselves, and an
// Arabic signer signs a request with name, initials, date and text fields,
// each drawn in their script (no ? in place of the letters). The engine draws each
// name in the visible signature from the fonts in PDF_FONTS_DIR; before,
// it refused the name and nobody so named could sign. Each signed file
// verifies, and the signed page is shown in Hearth's viewer (pdf.js), so
// the screenshots show the names as drawn. Needs the PDF engine
// (scripts/build-pdf-engine.sh) and the Noto fonts in typst/fonts.
import { readFileSync } from 'node:fs'
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { signButton, intoFile, verifySigned } from './signing-helpers'

test.setTimeout(150_000)

const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))
const yoruba = 'Adéṣọlá Ọlọ́rùn-Ẹ̀kọ́'
const arabic = 'محمد عبد الله'

// putPDF stores the fixture PDF for who and returns its id.
async function putPDF(baseURL: string, who: string, path: string): Promise<number> {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })
  const h = { 'X-CSRF-Token': (await res.json()).csrf as string }
  const put = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: pdf, headers: h })
  expect(put.status(), await put.text()).toBeLessThan(300)
  const st = await ctx.get(`/api/v1/files/stat?path=${encodeURIComponent(path)}`)
  const id = (await st.json()).id as number
  await ctx.dispose()
  return id
}

// draw makes a signature stroke on the pad (mouse, or touch on phones).
async function draw(page: Page) {
  const pad = page.getByTestId('sign-pad')
  await expect(pad).toBeVisible()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
}

// clickPage clicks a point on a document page (fractions of its size).
async function clickPage(page: Page, n: number, fx: number, fy: number) {
  const layer = page.getByTestId(`page-${n}`)
  await layer.scrollIntoViewIfNeeded()
  const b = (await layer.boundingBox())!
  await page.mouse.click(b.x + b.width * fx, b.y + b.height * fy)
}

// showSigned opens the signed file in the viewer (pdf.js) and saves a
// picture of its first page, the signature's appearance drawn on it:
// screenshots/<project>/<name>.png.
async function showSigned(page: Page, info: TestInfo, id: number, name: string) {
  await page.goto(`/pdf/${id}`)
  // pdf.js marks a page data-loaded once it is drawn at its final size.
  const first = page.locator('.page[data-page-number="1"][data-loaded="true"]')
  await expect(first.locator('canvas').first()).toBeVisible({ timeout: 30_000 })
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await page.waitForTimeout(800)
  // The signatures sit low on the page: its foot in view, as the reader
  // sees it (a page taller than the window is drawn only where shown).
  await first.evaluate((el) => el.scrollIntoView({ block: 'end' }))
  await page.waitForTimeout(800)
  await page.screenshot({ path: `screenshots/${info.project.name}/${name}.png` })
}

test('a Yoruba signer signs a PDF themselves', async ({ page, baseURL }, info) => {
  const who = unique(info, 'yo')
  await makeUser(baseURL!, who, { displayName: yoruba })
  const id = await putPDF(baseURL!, who, '/Adehun.pdf')
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/signing/certificates/hearth')
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)

  await page.goto(`/pdf/signing/sign?file=${id}`)
  await expect(page.getByRole('heading', { name: 'Adehun.pdf' })).toBeVisible()
  // On a phone the document comes first and the signing steps are folded
  // into the bar at the bottom: opened to make the signature, closed to
  // place it on the page, opened again for the reason (as signing.spec).
  const phone = page.viewportSize()!.width < 1024
  const bar = page.locator('.sign-self-bar')
  const steps = page.getByRole('complementary', { name: 'Signing' })
  if (phone) await bar.getByRole('button', { expanded: false }).click()
  await page.getByRole('button', { name: 'New signature' }).click()
  await draw(page)
  await page.getByRole('dialog', { name: 'Add a signature' }).getByRole('button', { name: 'Use this' }).click()
  if (phone) await steps.getByRole('button', { name: 'Close' }).click()
  await clickPage(page, 1, 0.55, 0.8)
  if (phone) {
    await expect(bar.getByText('Page 1')).toBeVisible()
    await bar.getByRole('button', { expanded: false }).click()
  }
  await page.getByLabel('Reason (optional)').fill('Mo fọwọ́ sí i')
  await intoFile(page)
  await page.getByRole('button', { name: 'Sign', exact: true }).click()
  await verifySigned(page, id)
  await expect(page.getByRole('heading', { name: 'Signatures in Adehun.pdf' })).toBeVisible({ timeout: 60_000 })
  await expect(page.getByText('Valid', { exact: true })).toBeVisible()
  await expect(page.getByText(yoruba).first()).toBeVisible()
  await shot(page, info, 'ss1-verify-yoruba')

  await showSigned(page, info, id, 'ss2-signed-yoruba')
})

test('an Arabic signer signs a request with name, initials, date and text fields', async ({ page, baseURL, browser }, info) => {
  const owner = unique(info, 'own')
  const signer = unique(info, 'ar')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, signer, { displayName: arabic })
  const id = await putPDF(baseURL!, owner, '/Aqd.pdf')
  await signIn(page, owner, password)
  await signedIn(page)

  await page.goto(`/pdf/signing/new?file=${id}`)
  await page.getByLabel('Has a Hearth account').check()
  await page.getByLabel('Username').fill(signer)
  await clickPage(page, 1, 0.3, 0.55)
  // The kind chosen applies to the next place clicked: the signer's name,
  // initials, the date and a text field they fill in.
  for (const [kind, fx, fy] of [['name', 0.3, 0.68], ['initials', 0.65, 0.68], ['date', 0.3, 0.78], ['text', 0.3, 0.88]] as const) {
    await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: kind[0].toUpperCase() + kind.slice(1) }).click()
    await clickPage(page, 1, fx, fy)
  }
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })

  const inside = await browser.newContext({ ...info.project.use, viewport: page.viewportSize()! })
  const sp = await inside.newPage()
  await signIn(sp, signer, password)
  await signedIn(sp)
  await sp.goto('/pdf/signing')
  await sp.getByRole('link', { name: /Aqd/ }).click()
  await sp.getByRole('button', { name: 'Agree' }).click()
  await draw(sp)
  await sp.getByRole('button', { name: 'Use this' }).click()
  await sp.getByLabel('Your initials').fill('م.ع.')
  await sp.getByLabel('Text', { exact: true }).fill('أوافق على الشروط، لاغوس 2026')
  await signButton(sp).click()
  // The only signer: the request completes, its record set by Typst.
  await expect(sp.getByText('Everyone has signed.')).toBeVisible({ timeout: 90_000 })
  await expect(sp.getByText('Signing certificate', { exact: true })).toBeVisible()
  await shot(sp, info, 'ss3-signed-arabic')
  await inside.close()

  await page.reload()
  await expect(page.getByText('Signed by everyone')).toBeVisible({ timeout: 30_000 })
  const a = await api(baseURL!, owner, password)
  const files = await a.call('GET', '/files/list?path=/') as { children: { name: string; id: number }[] }
  const signed = files.children.find((c) => c.name === 'Aqd (signed).pdf')!
  await a.dispose()
  await page.goto(`/pdf/signing/verify?file=${signed.id}`)
  await expect(page.getByText('Valid', { exact: true }).first()).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText(arabic).first()).toBeVisible()
  await shot(page, info, 'ss4-verify-arabic')

  // Every field was drawn in its script: none is marked as drawn with ?
  // (PdfCraft's PCUndrawn) and the document asks no viewer to redraw.
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  await ctx.post('/api/v1/auth/signin', { data: { login: owner, password } })
  const bytes = (await (await ctx.get(`/api/v1/files/content?path=${encodeURIComponent('/Aqd (signed).pdf')}`)).body()).toString('latin1')
  await ctx.dispose()
  expect(bytes.startsWith('%PDF')).toBe(true)
  expect(bytes.includes('/PCUndrawn'), 'a field drawn with ?').toBe(false)
  await showSigned(page, info, signed.id, 'ss5-request-arabic')
})
