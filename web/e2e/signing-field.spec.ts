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
import { expect, test, type APIResponse } from '@playwright/test'
import { makeUser, unique, watchPolicy, watchPopupPolicy } from './helpers'
import { canvasOf, open, person, session, tool } from './pdfpage'
import { signaturePNG } from './pdf-input'
import { intoFile, verifySigned } from './signing-helpers'

test.setTimeout(150_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

// The source is blank, so ink on the viewer's second page can only have
// come from the saved signature. No navigation or reload after Sign.
for (const entry of ['original', 'renamed copy', 'original from the picker'] as const) {
  const copy = entry === 'renamed copy'
  const picker = entry === 'original from the picker'
  test(`picture signing opens the signed page of the ${entry} and Back skips signing`, async ({ page, baseURL }, info) => {
    const s = await person(page, info, baseURL!, 'spicture')
    const phone = page.viewportSize()!.width < 1024
    const pdf = { folder: '/', from: 'blank', pages: 2 }
    const { id } = await s.json('POST', '/pdf/new', { ...pdf, name: 'Form.pdf' }) as { id: number }
    if (copy) await s.json('POST', '/pdf/new', { ...pdf, name: 'Form (signed).pdf' })
    const before = (await s.json('GET', `/pdf/${id}`)).etag
    await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
    const file = page.getByRole('option', { name: /^Form\.pdf/ })
    if (picker) {
      await page.goto('/pdf/signing/sign')
      await file.click()
    } else {
      await open(page, id)
      if (phone) await tool(page, 'Sign')
      else await page.getByRole('link', { name: 'Sign', exact: true }).click()
    }
    const steps = page.getByRole('complementary', { name: 'Signing' })
    const bar = page.locator('.sign-self-bar')
    if (phone) await bar.getByRole('button', { expanded: false }).tap()
    await expect(steps.getByRole('radio', { name: 'None: the picture only' })).toBeChecked()
    await steps.getByRole('checkbox', { name: 'Save as a copy' }).setChecked(copy)
    if (phone) await steps.getByRole('button', { name: 'Close' }).tap()

    const second = page.getByTestId('page-2')
    if (phone) await second.tap()
    else await second.click()
    const controls = phone ? bar : steps
    await expect(controls.getByText('Page 2', { exact: true })).toBeVisible()
    const submit = controls.getByRole('button', { name: 'Sign', exact: true })
    let posts = 0
    page.on('request', (r) => {
      if (r.method() === 'POST' && new URL(r.url()).pathname === '/api/v1/signing/sign') posts++
    })
    const result = page.waitForResponse('**/api/v1/signing/sign', { timeout: 60_000 })
    if (phone) await submit.tap()
    else if (copy) await submit.dblclick()
    else await submit.click()
    const response = await result
    expect(response.ok()).toBe(true)
    const out = await response.json() as { fileId: number; level: string; path: string }
    expect(out.level).toBe('picture')
    expect(out.path).toBe(copy ? '/Form (signed) 2.pdf' : '/Form.pdf')
    expect(out.fileId === id).toBe(!copy)
    // Signed over the PDF it was opened from, that PDF is gone back to, at
    // the signature's page.
    const signed = new RegExp(copy || picker ? `/pdf/${out.fileId}\\?page=2$` : `/pdf/${id}$`)
    await expect(page).toHaveURL(signed)
    await expect(page.locator('.pdf-name')).toHaveText(out.path.slice(1), { timeout: 30_000 })
    const canvas = page.locator(canvasOf(2)).first()
    await expect(canvas).toBeInViewport({ timeout: 30_000 })
    await expect.poll(() => canvas.evaluate((el: HTMLCanvasElement) => {
      if (!el.width || !el.height) return false
      const pixels = el.getContext('2d')!.getImageData(0, 0, el.width, el.height).data
      for (let i = 0; i < pixels.length; i += 4) {
        if (pixels[i + 3] > 220 && pixels[i] < 180 && pixels[i + 2] > pixels[i] + 20) return true
      }
      return false
    }), { timeout: 30_000 }).toBe(true)
    await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-picture-${picker ? 'picker' : copy ? 'copy' : 'original'}.png` })
    expect((await s.json('GET', `/pdf/${id}`)).etag === before).toBe(copy)
    if (!copy && !picker) {
      expect(posts).toBe(1)
      return
    }
    await page.goBack()
    if (picker) {
      await expect(page).toHaveURL(/\/pdf\/signing\/sign$/)
      await expect(file).toBeVisible()
    } else {
      await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
      await expect(page.locator('.pdf-name')).toHaveText('Form.pdf')
    }
    await page.goForward()
    await expect(page).toHaveURL(signed)
    expect(posts).toBe(1)
  })
}

// The server has saved the copy, but the browser gets no usable receipt.
// Hold the actual response until another session has seen the file. An
// abort before route.fetch() would only test a write that never happened.
for (const reply of ['lost', 'truncated']) {
  test(`a ${reply} signed copy reply prompts before another save`, async ({ page, baseURL }, info) => {
    const s = await person(page, info, baseURL!, 'sretry')
    const phone = page.viewportSize()!.width < 1024
    const folder = '/Forms'
    await s.json('POST', '/files/folder', { path: folder })
    const make = (name: string) => s.json('POST', '/pdf/new', { folder, name, from: 'blank', pages: 2 })
    const { id } = await make('Lease.pdf')
    await make('Lease (signed).pdf')
    const list = async () => {
      const { children } = await s.json('GET', `/files/list?path=${encodeURIComponent(folder)}`)
      return (children as { id: number; name: string; etag: string }[])
        .map(({ id, name, etag }) => ({ id, name, etag })).sort((a, b) => a.id - b.id)
    }
    const before = await list()
    await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
    await open(page, id)
    if (phone) await tool(page, 'Sign')
    else await page.getByRole('link', { name: 'Sign', exact: true }).click()
    const steps = page.getByRole('complementary', { name: 'Signing' })
    const bar = page.locator('.sign-self-bar')
    if (phone) await bar.getByRole('button', { expanded: false }).tap()
    await steps.getByRole('checkbox', { name: 'Save as a copy' }).check()
    if (phone) await steps.getByRole('button', { name: 'Close' }).tap()
    const layer = page.getByTestId('page-2')
    if (phone) await layer.tap()
    else await layer.click()
    const submit = (phone ? bar : steps).getByRole('button', { name: 'Sign', exact: true })
    const press = () => phone ? submit.tap() : submit.click()
    const endpoint = '**/api/v1/signing/sign'
    const posts: unknown[] = []
    let send!: (res: Promise<APIResponse>) => void
    let release!: () => void
    const saved = new Promise<APIResponse>((resolve) => { send = resolve })
    const held = new Promise<void>((resolve) => { release = resolve })
    await page.route(endpoint, async (route) => {
      posts.push(route.request().postDataJSON())
      if (posts.length > 1) return route.continue()
      send(route.fetch({ timeout: 60_000 }))
      await held
      if (reply === 'lost') await route.abort()
      else await route.fulfill({ status: 200, contentType: 'application/json', body: '{"fileId":' })
    })

    let committed: Awaited<ReturnType<typeof list>>
    try {
      const [response] = await Promise.all([saved, press()])
      expect(response.status()).toBe(200)
      const out = await response.json()
      expect(out).toMatchObject({ path: '/Forms/Lease (signed) 2.pdf', level: 'picture' })
      expect(posts).toEqual([expect.objectContaining({ fileId: id, copy: true, box: expect.objectContaining({ page: 2 }) })])
      committed = await list()
      expect(committed.filter((f) => f.id !== out.fileId)).toEqual(before)
      expect(committed.find((f) => f.id === out.fileId)?.name).toBe('Lease (signed) 2.pdf')
      await expect(submit).toBeDisabled()
      // A real second press while the first reply is in transit.
      // A locator click would wait for the control to become enabled.
      const b = (await submit.boundingBox())!
      const x = b.x + b.width / 2, y = b.y + b.height / 2
      if (phone) await page.touchscreen.tap(x, y)
      else await page.mouse.click(x, y)
    } finally {
      release()
    }

    const warning = steps.getByRole('alert')
    await expect(warning).toBeInViewport({ ratio: 1 })
    await expect(layer.locator('.sign-box.mine')).toHaveCount(1)
    await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-copy-${reply}.png` })
    await press()
    const question = steps.getByRole('group', { name: 'Save another copy' })
    // Without a guard this press opens a third numbered file. Wait for
    // either outcome before checking the folder, so a slow write counts.
    await expect(question.or(page.locator('.pdf-name'))).toBeVisible({ timeout: 60_000 })
    expect(await list(), 'an unconfirmed retry must not add another file').toEqual(committed)
    await expect(question).toBeInViewport({ ratio: 1 })
    await page.screenshot({ path: `screenshots/signing-field/${info.project.name}-copy-${reply}-confirm.png` })
    await question.getByRole('button', { name: 'Cancel' }).click()
    await expect(warning).toContainText('A signed copy may already exist')
    const link = warning.getByRole('link', { name: 'Open folder' })
    const policy = await watchPopupPolicy(page.context())
    const [tab] = await Promise.all([page.context().waitForEvent('page'), phone ? link.tap() : link.click()])
    await expect(tab).toHaveURL(/\/files\/all\/Forms$/)
    await expect(tab.getByRole('link', { name: 'Lease (signed) 2.pdf', exact: true })).toBeVisible()
    await tab.close()
    expect(policy).toEqual([])
    await expect(page).toHaveURL(new RegExp(`/pdf/signing/sign\\?file=${id}$`))
    await expect(layer.locator('.sign-box.mine')).toHaveCount(1)
    const copy = steps.getByRole('checkbox', { name: 'Save as a copy' })
    await copy.uncheck()
    await press()
    await steps.getByRole('group', { name: 'Sign original' }).getByRole('button', { name: 'Cancel' }).click()
    await copy.check()
    expect(posts).toHaveLength(1)

    // A deliberate second save still works with the original placement.
    await press()
    const [retry] = await Promise.all([
      page.waitForResponse(endpoint, { timeout: 60_000 }),
      question.getByRole('button', { name: 'Save another copy' }).click(),
    ])
    expect(retry.status()).toBe(200)
    expect(posts).toEqual([posts[0], posts[0]])
    const out = await retry.json()
    expect(out.path).toBe('/Forms/Lease (signed) 3.pdf')
    await expect(page).toHaveURL(new RegExp(`/pdf/${out.fileId}\\?page=2$`))
    expect((await list()).filter((f) => f.id !== out.fileId)).toEqual(committed)
    await page.goBack()
    await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))
  })
}

test('a refused signed copy shows the error and retries the same placement once creation is allowed', async ({ page, baseURL }, info) => {
  const reader = await person(page, info, baseURL!, 'sreader')
  const { user } = await reader.json('GET', '/auth/me')
  const owner = await makeUser(baseURL!, unique(info, 'sowner'))
  const files = await session(baseURL!, owner.username)
  await files.json('POST', '/files/folder', { path: '/Forms' })
  const { id } = await files.json('POST', '/pdf/new', { folder: '/Forms', name: 'Terms.pdf', from: 'blank' })
  const before = (await files.json('GET', `/pdf/${id}`)).etag
  const share = await files.json('POST', '/shares', { path: '/Forms', type: 'user', withId: user.id, permissions: 1 })
  await reader.json('POST', `/shares/${share.id}/place`)
  // Neither the file nor its folder takes anything: said before a try.
  await page.goto(`/pdf/signing/sign?file=${id}`)
  await expect(page.getByTestId('page-1')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText('Read only', { exact: true }).filter({ visible: true }).first()).toBeVisible()
  await expect(page.getByRole('checkbox', { name: /Save as a copy/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Sign', exact: true })).toBeDisabled()
  // The right to add was there when the form opened, and is taken since.
  await files.json('PATCH', `/shares/${share.id}`, { permissions: 5 })
  await reader.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
  await page.goto(`/pdf/signing/sign?file=${id}`)
  const layer = page.getByTestId('page-1')
  const phone = page.viewportSize()!.width < 1024
  if (phone) await layer.tap()
  else await layer.click()
  const steps = page.getByRole('complementary', { name: 'Signing' })
  if (phone) await expect(steps).toBeHidden()
  const submit = page.getByRole('button', { name: 'Sign', exact: true })
  const post = () => Promise.all([
    page.waitForResponse('**/api/v1/signing/sign', { timeout: 60_000 }),
    phone ? submit.tap() : submit.click(),
  ]).then(([response]) => response)
  await files.json('PATCH', `/shares/${share.id}`, { permissions: 1 })
  const denied = await post()
  expect(denied.status()).toBe(403)
  const first = denied.request().postDataJSON()
  expect(first.copy).toBe(true)
  const error = steps.getByRole('alert')
  await expect(error).toHaveText('You need permission to create a signed copy in this folder. Ask the owner for access, then try again.')
  await expect(error).toBeInViewport({ ratio: 1 })
  if (phone) {
    const bar = await page.locator('.sign-self-bar').boundingBox()
    const alert = await error.boundingBox()
    expect(alert!.y + alert!.height).toBeLessThan(bar!.y)
  }
  const copy = steps.getByRole('checkbox', { name: /Save as a copy/ })
  await expect(copy).toBeChecked()
  await expect(copy).toBeDisabled()
  await expect(layer.locator('.sign-box.mine')).toHaveCount(1)

  // The owner adds Create, still withholding Update. Reuse the field
  // and mark on screen, then open the one successful copy.
  await files.json('PATCH', `/shares/${share.id}`, { permissions: 5 })
  const saved = await post()
  expect(saved.ok()).toBe(true)
  expect(saved.request().postDataJSON()).toEqual(first)
  const out = await saved.json()
  expect(out.path).toBe('/Forms/Terms (signed).pdf')
  await expect(page).toHaveURL(new RegExp(`/pdf/${out.fileId}$`))
  await expect(page.locator(canvasOf(1)).first()).toBeVisible({ timeout: 30_000 })
  expect((await files.json('GET', `/pdf/${id}`)).etag).toBe(before)
})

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
  if (phone) await where.getByRole('button', { expanded: false }).tap()
  await intoFile(page)
  if (phone) await page.getByRole('complementary', { name: 'Signing' }).getByRole('button', { name: 'Close' }).tap()
  await where.getByRole('button', { name: 'Sign', exact: true }).click()
  await verifySigned(page, id)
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

// A long document: its pages are drawn as they come near the window, not
// all at once (a canvas of its own size is a drawn one).
test('the pages of a long document are drawn as they come near', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'slong')
  const { id } = await s.json('POST', '/pdf/new', { folder: '/', name: 'Long.pdf', from: 'blank', pages: 30 }) as { id: number }
  await page.goto(`/pdf/signing/new?file=${id}`)
  const pages = page.locator('.sign-pages canvas')
  const drawn = () => pages.evaluateAll((all) => all.filter((c) => (c as HTMLCanvasElement).width !== 300).length)
  await expect(pages).toHaveCount(30)
  await expect.poll(drawn).toBeGreaterThan(0)
  await page.waitForTimeout(1500)
  expect(await drawn()).toBeLessThan(12)
  await pages.last().scrollIntoViewIfNeeded()
  await expect.poll(() => pages.last().evaluate((c) => (c as HTMLCanvasElement).width !== 300)).toBe(true)
})
