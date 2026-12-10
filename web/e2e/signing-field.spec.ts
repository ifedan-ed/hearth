// Sign a PDF in the document's own signature field, at desktop, phone and
// iPhone (WebKit) width. The form, made here, is protected as Word and
// Acrobat protect one for "commenting, filling in form fields and
// signing" (/P -1052: no changes to its content), so a signature placed
// on the page is refused and only one in its field can be made. The
// field stands on the page as a dashed place; a press inside it puts the
// signature in the field, which is then signed with a certificate from
// Hearth and checked: valid, in that field, the form as restricted as
// before. A box signed by hand (a picture, the field then read-only) is
// taken: a press on it, in Fill & Sign or Sign a PDF, says "This box is
// already signed". Needs the PDF engine.
import { expect, test, type Page } from '@playwright/test'
import { watchPolicy } from './helpers'
import { open, person } from './pdfpage'

test.setTimeout(150_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

// signaturePNG draws a signature in the page (a few strokes on a
// transparent canvas) and returns it as base64, as the API takes bytes.
async function signaturePNG(page: Page): Promise<string> {
  return page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 300; c.height = 90
    const x = c.getContext('2d')!
    x.strokeStyle = '#1e2a5a'; x.lineWidth = 4
    x.beginPath(); x.moveTo(10, 60)
    for (let i = 1; i < 12; i++) x.lineTo(10 + i * 24, i % 2 ? 25 : 65)
    x.stroke()
    return c.toDataURL('image/png').split(',')[1]
  })
}

test('sign a protected form in its own signature field', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'sfield')
  const phone = page.viewportSize()!.width < 1024

  // The form: a signature field under a parent, then protected so that
  // only filling and signing (and comments) are allowed.
  await s.json('POST', '/files/folder', { path: '/Forms' })
  const made = await s.json('POST', '/pdf/new', { folder: '/Forms', name: 'Rental', from: 'text', text: 'Rental application\n\nName\n\nSignature' })
  const etag = (await s.json('GET', `/pdf/${made.id}`)).etag as string
  await s.json('POST', `/pdf/${made.id}/edit`, { etag, ops: [
    { op: 'add_field', page: 1, type: 'signature', rect: [150, 220, 400, 270], name: 'Applicant.Signature' },
  ] })
  const prot = await s.json('POST', `/pdf/${made.id}/protect`, { owner: 'owner-pw', changes: 'comment-fill-sign', printing: 'high' })
  const id = (await s.json('GET', `/files/stat?path=${encodeURIComponent(prot.path)}`)).id as number
  const before = await s.json('GET', `/pdf/${id}`)
  expect(before.encrypted).toBe(true)
  expect(before.restricted.place, 'the form refuses content changes').toBeTruthy()
  await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
  await s.json('POST', '/signing/certificates/hearth')

  await page.goto(`/pdf/signing/sign?file=${id}`)
  const layer = page.getByTestId('page-1')
  await expect(layer).toBeVisible({ timeout: 30_000 })
  // The document's empty signature field, as a dashed place.
  const spot = layer.locator('.sign-box.spot')
  await expect(spot).toHaveCount(1)
  await expect(spot).toBeVisible()
  // The pages are laid out to the screen's width before anything is pressed.
  await expect.poll(async () => { const b = (await spot.boundingBox())!; return b.x + b.width <= page.viewportSize()!.width }).toBe(true)
  const where = phone ? page.locator('.sign-self-bar') : page.getByRole('complementary', { name: 'Signing' })
  await expect(where.getByText('Not placed')).toBeVisible()
  await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-1-field.png` })

  // A press inside it puts the signature in the field, in its size.
  const f = (await spot.boundingBox())!
  const l = (await layer.boundingBox())!
  const at = { x: f.x - l.x + f.width / 2, y: f.y - l.y + f.height / 2 }
  if (phone) await layer.tap({ position: at })
  else await layer.click({ position: at })
  await expect(where.getByText('Page 1, field')).toBeVisible()
  await expect(spot).toHaveCount(0)
  const mine = layer.locator('.sign-box.mine')
  const m = (await mine.boundingBox())!
  expect(Math.abs(m.x - f.x) + Math.abs(m.y - f.y) + Math.abs(m.width - f.width) + Math.abs(m.height - f.height), 'the signature fills the field').toBeLessThan(3)
  await expect(mine, 'a signature in a field stays there').not.toHaveClass(/movable/)
  await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-2-in-field.png` })

  // Signed with the certificate from Hearth (chosen by itself: no own one).
  if (phone) await expect(where.getByText('Hearth certificate')).toBeVisible()
  else await expect(where.getByRole('radio', { name: 'My certificate from Hearth' })).toBeChecked()
  await where.getByRole('button', { name: 'Sign', exact: true }).click()
  await expect(page.getByRole('heading', { name: /^Signatures in / })).toBeVisible({ timeout: 60_000 })
  await expect(page.getByText('Valid', { exact: true })).toBeVisible()
  await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-3-verified.png` })

  // In that field; the form as restricted as before, nothing left to sign.
  const v = await s.json('GET', `/signing/verify?file=${id}`)
  expect(v.signatures.map((x: { field: string; status: string }) => `${x.field} ${x.status}`)).toEqual(['Applicant.Signature valid'])
  const after = await s.json('GET', `/pdf/${id}`)
  expect(after.encrypted).toBe(true)
  expect(after.restricted).toEqual(before.restricted)
  expect((await s.json('GET', `/pdf/${id}/needs`)).counts.sign).toBe(0)
})

test('a box signed by hand is taken, in Fill & Sign and Sign a PDF', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'staken')
  const phone = page.viewportSize()!.width < 1024
  await s.json('POST', '/files/folder', { path: '/Forms' })
  const made = await s.json('POST', '/pdf/new', { folder: '/Forms', name: 'Lease', from: 'text', text: 'Lease\n\nName\n\nSignature' })
  let etag = (await s.json('GET', `/pdf/${made.id}`)).etag as string
  await s.json('POST', `/pdf/${made.id}/edit`, { etag, ops: [
    { op: 'add_field', page: 1, type: 'text', rect: [150, 120, 400, 142], name: 'Name' },
    { op: 'add_field', page: 1, type: 'signature', rect: [150, 220, 400, 270], name: 'Signature' },
  ] })
  const prot = await s.json('POST', `/pdf/${made.id}/protect`, { owner: 'owner-pw', changes: 'comment-fill-sign', printing: 'high' })
  const id = (await s.json('GET', `/files/stat?path=${encodeURIComponent(prot.path)}`)).id as number
  // Signed by hand through Fill & Sign's own change.
  const png = await signaturePNG(page)
  etag = (await s.json('GET', `/pdf/${id}`)).etag as string
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: [{ op: 'sign_field', field: 'Signature', png }] })
  const needs = await s.json('GET', `/pdf/${id}/needs`)
  expect(needs.signatures.map((x: { field: string; signed: boolean }) => `${x.field} ${x.signed}`)).toEqual(['Signature true'])

  // Fill & Sign: the name is still to fill; the signed box says it is taken.
  await open(page, id)
  await page.getByRole('button', { name: 'Fill & Sign', exact: true }).click()
  const taken = page.locator('.pdf-shape.signed')
  await expect(taken).toHaveCount(1)
  await taken.scrollIntoViewIfNeeded()
  if (phone) await taken.tap()
  else await taken.click()
  await expect(page.getByText('This box is already signed')).toBeVisible()
  await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-4-fill-sign-taken.png` })

  // Sign a PDF: no dashed place for it, and a press on it places nothing.
  await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png })
  await page.goto(`/pdf/signing/sign?file=${id}`)
  const layer = page.getByTestId('page-1')
  await expect(layer).toBeVisible({ timeout: 30_000 })
  await expect(layer.locator('.sign-box.spot')).toHaveCount(0)
  const l = (await layer.boundingBox())!
  const k = l.width / 612
  const at = { x: 275 * k, y: 245 * k }
  if (phone) await layer.tap({ position: at })
  else await layer.click({ position: at })
  await expect(page.getByText('This box is already signed')).toBeVisible()
  await expect(layer.locator('.sign-box.mine')).toHaveCount(0)
  await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-5-sign-taken.png` })
})
