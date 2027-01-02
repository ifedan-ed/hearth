// Signing end to end, at desktop and phone width: making signatures
// (drawn, typed, uploaded), certificates (one's own PKCS#12, one from
// Hearth), signing a PDF oneself and verifying it, the Signatures tab in
// Files, and a request to two signers: a Hearth account through its inbox
// and someone outside through the link the owner sees (the test server
// sends no mail; the Go tests read the mailed link). Needs the PDF engine
// (scripts/build-pdf-engine.sh); with E2E_PDF_TSA_URL (go run ./scripts/tsa)
// signatures are timestamped and reach B-LT.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { expect, request, test, type Page } from '@playwright/test'
import { api, makeUser, nav, openApp, password, shot, section, signIn, signedIn, unique, watchPolicy } from './helpers'
import { signButton, signedCopy, verifySigned } from './signing-helpers'

test.setTimeout(120_000)
const level = process.env.E2E_PDF_TSA_URL ? 'B-LT' : 'B-B'

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))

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

// draw makes a signature stroke on the pad.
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

test('signatures and certificates', async ({ page, baseURL }, info) => {
  const who = unique(info, 'sig')
  await makeUser(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  // Signing is a section of the PDF app's navigation.
  await openApp(page, 'PDF')
  await (await nav(page, 'PDF')).getByRole('link', { name: 'To sign' }).click()
  await expect(page).toHaveURL(/\/pdf\/signing$/)
  await expect(page.getByRole('heading', { name: 'To sign' })).toBeVisible()
  await expect(page.getByText('Nothing to sign.')).toBeVisible()
  await shot(page, info, 'sg1-to-sign')

  await (await nav(page, 'PDF')).getByRole('link', { name: 'My signatures' }).click()
  await page.getByRole('button', { name: 'Add a signature' }).click()
  const dlg = page.getByRole('dialog', { name: 'Add a signature' })
  await draw(page)
  await shot(page, info, 'sg2-draw')
  await dlg.getByRole('button', { name: 'Use this' }).click()
  await expect(page.getByRole('img', { name: 'Signature (drawn)' })).toBeVisible()

  // Typed, in a script face.
  await page.getByRole('button', { name: 'Add a signature' }).click()
  await dlg.getByRole('tab', { name: 'Type' }).click()
  await dlg.getByLabel('Your name').fill('Sam Signer')
  await dlg.getByRole('radio', { name: 'Sam Signer' }).nth(1).click()
  await shot(page, info, 'sg3-type')
  await dlg.getByRole('button', { name: 'Use this' }).click()
  await expect(page.getByRole('img', { name: 'Signature (typed)' })).toBeVisible()

  // Uploaded: a picture with a white background.
  await page.getByRole('button', { name: 'Add initials' }).click()
  const ini = page.getByRole('dialog', { name: 'Add initials' })
  await ini.getByRole('tab', { name: 'Upload' }).click()
  const png = Buffer.from(await page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 200; c.height = 80
    const x = c.getContext('2d')!
    x.fillStyle = '#fff'; x.fillRect(0, 0, 200, 80)
    x.fillStyle = '#123'; x.font = '48px serif'; x.fillText('SS', 40, 60)
    return c.toDataURL('image/png').split(',')[1]
  }), 'base64')
  await ini.locator('input[type=file]').setInputFiles({ name: 'initials.png', mimeType: 'image/png', buffer: png })
  await expect(ini.getByRole('img', { name: /background removed/ })).toBeVisible()
  await shot(page, info, 'sg4-upload')
  await ini.getByRole('button', { name: 'Use this' }).click()
  await expect(page.getByRole('img', { name: 'Initials (image)' })).toBeVisible()
  await expect(page.getByText('Default', { exact: true })).toHaveCount(2)
  await shot(page, info, 'sg5-my-signatures')

  // Certificates: one from Hearth, and one's own PKCS#12.
  await (await nav(page, 'PDF')).getByRole('link', { name: 'Certificates' }).click()
  await expect(page.getByText('trusted only where Hearth\'s authority certificate is installed', { exact: false })).toBeVisible()
  await page.getByRole('button', { name: 'Get a certificate' }).click()
  await expect(page.getByRole('button', { name: 'Renew' })).toBeVisible()
  const dir = mkdtempSync(join(tmpdir(), 'sign-e2e-'))
  try {
    execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', join(dir, 'k.pem'), '-out', join(dir, 'c.pem'), '-days', '30', '-subj', '/CN=Sam Own Cert'], { stdio: 'ignore' })
    execFileSync('openssl', ['pkcs12', '-export', '-inkey', join(dir, 'k.pem'), '-in', join(dir, 'c.pem'), '-out', join(dir, 'id.p12'), '-passout', 'pass:secret'], { stdio: 'ignore' })
    await page.locator('input[type=file]').setInputFiles(join(dir, 'id.p12'))
    await page.getByLabel('Its password').fill('secret')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByText('CN=Sam Own Cert').first()).toBeVisible()
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
  await shot(page, info, 'sg6-certificates')
})

test('sign a PDF yourself, verify it, the Files tab', async ({ page, baseURL }, info) => {
  const who = unique(info, 'self')
  await makeUser(baseURL!, who)
  const id = await putPDF(baseURL!, who, '/Agreement.pdf')
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/signing/certificates/hearth')
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)

  // By its old address (Signing was an app of its own): the same place
  // inside PDF, with the file kept.
  await page.goto(`/signing/sign?file=${id}`)
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/sign\\?file=${id}$`))
  await expect(page.getByRole('heading', { name: 'Agreement.pdf' })).toBeVisible()
  const phone = page.viewportSize()!.width < 1024
  const sheets = process.env.PDF_EDIT_SHOTS
  const look = async (name: string) => { if (sheets) await page.screenshot({ path: `${sheets}/${info.project.name}-${name}.png` }) }
  // On a phone: a back arrow and the file's name; the document first,
  // full width; the steps folded into a bar with Sign in reach.
  const bar = page.locator('.sign-self-bar')
  if (phone) {
    await expect(page.getByRole('button', { name: 'Back' })).toBeVisible()
    await expect(bar.getByText('Not placed')).toBeVisible()
    // On a touch screen the signature's ghost stands on the first page.
    await expect(page.getByTestId('page-1').locator('.sign-ghost')).toBeVisible()
    const view = page.viewportSize()!
    const first = (await page.getByTestId('page-1').boundingBox())!
    expect(first.y, 'the document comes first').toBeLessThan(view.height / 3)
    expect(first.width, 'full width, inside the page gutters').toBeGreaterThanOrEqual(view.width - 48)
    const sign = (await bar.getByRole('button', { name: 'Sign', exact: true }).boundingBox())!
    expect(sign.y + sign.height, 'Sign in reach').toBeLessThanOrEqual(view.height)
    expect(sign.height).toBeGreaterThanOrEqual(44)
    await look('sg-phone-1-document-first')
    await bar.getByRole('button', { expanded: false }).click()
    await expect(page.getByRole('complementary', { name: 'Signing' })).toBeVisible()
    await look('sg-phone-2-steps-open')
  }
  await page.getByRole('button', { name: 'New signature' }).click()
  await draw(page)
  const adding = page.getByRole('dialog', { name: 'Add a signature' })
  await adding.getByRole('button', { name: 'Use this' }).click()
  // The dialog closes once the signature is saved (a request): until then
  // it is modal and takes the pointer, so a hover sent before would never
  // reach the page (the ghost below was missing on a slow run).
  await expect(adding).toBeHidden()
  if (phone) await page.getByRole('complementary', { name: 'Signing' }).getByRole('button', { name: 'Close' }).click()
  // No sentence says where to press (AGENTS.md, "Screen text"): the
  // signature's ghost follows the pointer, centred on it, as a press will
  // place it.
  await expect(page.getByText(/where your signature goes|to place/i)).toHaveCount(0)
  if (!phone) {
    const pg = (await page.getByTestId('page-1').boundingBox())!
    await page.mouse.move(pg.x + pg.width * 0.5, pg.y + pg.height * 0.5)
    const ghost = page.getByTestId('page-1').locator('.sign-ghost')
    await expect(ghost).toBeVisible()
    const g = (await ghost.boundingBox())!
    expect(Math.abs(g.x + g.width / 2 - (pg.x + pg.width * 0.5))).toBeLessThan(3)
    await look('sg-desktop-ghost')
  }
  await clickPage(page, 1, 0.65, 0.6)
  await expect(page.locator('.sign-ghost')).toHaveCount(0)
  await expect(page.getByRole('img', { name: 'Your signature here' })).toBeVisible()
  // The placed box is dragged where it goes and sized from its corner in
  // its own shape (Maintainer, 2026-11-27: it could only be moved by a click).
  const sig = page.locator('.sign-box.mine')
  const b0 = (await sig.boundingBox())!
  await page.mouse.move(b0.x + b0.width / 2, b0.y + b0.height / 2)
  await page.mouse.down()
  await page.mouse.move(b0.x + b0.width / 2 - 60, b0.y + b0.height / 2 - 40, { steps: 6 })
  await page.mouse.up()
  const b1 = (await sig.boundingBox())!
  expect(Math.abs(b1.x - (b0.x - 60))).toBeLessThan(3)
  expect(Math.abs(b1.y - (b0.y - 40))).toBeLessThan(3)
  const corner = (await sig.locator('.sign-resize').boundingBox())!
  await page.mouse.move(corner.x + corner.width / 2, corner.y + corner.height / 2)
  await page.mouse.down()
  await page.mouse.move(corner.x + corner.width / 2 + 40, corner.y + corner.height / 2, { steps: 6 })
  await page.mouse.up()
  const b2 = (await sig.boundingBox())!
  expect(b2.width).toBeGreaterThan(b1.width + 20)
  expect(Math.abs(b2.width / b2.height - b1.width / b1.height)).toBeLessThan(0.05)
  if (phone) {
    await expect(bar.getByText('Page 1')).toBeVisible()
    await look('sg-phone-3-placed')
    await bar.getByRole('button', { expanded: false }).click()
  }
  await page.getByLabel('Reason (optional)').fill('Approved')
  if (phone) await look('sg-phone-4-reason')
  await expect(page.getByRole('checkbox', { name: 'Save as a copy' })).toBeChecked()
  await shot(page, info, 'sg7-sign-yourself')
  const t0 = Date.now()
  await page.getByRole('button', { name: 'Sign', exact: true }).click()
  // A copy next to it: the original is as it was.
  await verifySigned(page, await signedCopy(page, id), 'toast')
  await expect(page.getByRole('heading', { name: 'Signatures in Agreement (signed).pdf' })).toBeVisible({ timeout: 60_000 })
  console.log(`signed and verified in ${Date.now() - t0} ms (${level})`)
  await expect(page.getByText('Valid', { exact: true })).toBeVisible()
  await expect(page.getByText(level, { exact: true })).toBeVisible()
  await shot(page, info, 'sg8-verify')
  await look('sg-phone-5-verify')

  // The Signatures tab of the file's details in Files.
  await openApp(page, 'Files')
  await page.getByRole('button', { name: 'Actions for Agreement (signed).pdf' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const d = page.getByRole('complementary', { name: 'Details' })
  await section(d, 'Signatures')
  await expect(d.getByText('Valid', { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(d.getByRole('link', { name: 'Request signatures' })).toBeVisible()
  await shot(page, info, 'sg9-files-tab')
})

test('a request to two signers', async ({ page, baseURL, browser }, info) => {
  const owner = unique(info, 'own')
  const bob = unique(info, 'bob')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, bob)
  const id = await putPDF(baseURL!, owner, '/Lease.pdf')
  await signIn(page, owner, password)
  await signedIn(page)

  await page.goto(`/pdf/signing/new?file=${id}`)
  await expect(page.getByRole('heading', { name: 'Request signatures: Lease.pdf' })).toBeVisible()
  await page.getByLabel('Has a Hearth account').check()
  await page.getByLabel('Username').fill(bob)
  await page.getByRole('button', { name: 'Add a signer' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Carol Outside')
  await page.getByLabel('Email').fill('carol@example.org')
  await page.getByLabel('Identity check for signer 2').selectOption('link')
  await page.getByLabel('Message').fill('Please sign by Friday.')
  await clickPage(page, 1, 0.3, 0.8)
  await page.getByRole('radiogroup', { name: 'For' }).getByRole('radio').nth(1).click()
  await clickPage(page, 1, 0.7, 0.8)
  await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: 'Date' }).click()
  await clickPage(page, 1, 0.7, 0.9)
  await shot(page, info, 'sg10-new-request')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText('Waiting for signatures')).toBeVisible()
  const carolLink = await page.getByLabel('Signing link for Carol Outside').textContent()
  expect(carolLink).toMatch(/\/sign\/[A-Za-z0-9_-]+$/)
  await shot(page, info, 'sg11-request')

  // Carol cannot sign before Bob.
  const outside = await browser.newContext({ viewport: page.viewportSize()! })
  const cp = await outside.newPage()
  await cp.goto(carolLink!)
  await expect(cp.getByText('Others sign before you')).toBeVisible()
  await shot(cp, info, 'sg12-link-waiting')

  // Bob signs from his inbox.
  const inside = await browser.newContext({ viewport: page.viewportSize()! })
  const bp = await inside.newPage()
  await signIn(bp, bob, password)
  await signedIn(bp)
  await bp.goto('/pdf/signing')
  await bp.getByRole('link', { name: /Lease/ }).click()
  await expect(bp.getByRole('heading', { name: 'Lease' })).toBeVisible()
  await bp.getByRole('button', { name: 'Agree' }).click()
  await draw(bp)
  await bp.getByRole('button', { name: 'Use this' }).click()
  await shot(bp, info, 'sg13-link-sign')
  await signButton(bp).click()
  await expect(bp.getByText('You have signed.')).toBeVisible({ timeout: 60_000 })
  await inside.close()

  // Carol, outside Hearth: typed signature, then done.
  await cp.reload()
  await cp.getByRole('button', { name: 'Agree' }).click()
  await cp.getByRole('tab', { name: 'Type' }).click()
  await cp.getByLabel('Your name').fill('Carol Outside')
  await cp.getByRole('button', { name: 'Use this' }).click()
  await signButton(cp).click()
  await expect(cp.getByText('Everyone has signed.')).toBeVisible({ timeout: 90_000 })
  await expect(cp.getByRole('link', { name: 'Signed document' })).toBeVisible()
  await shot(cp, info, 'sg14-link-done')
  await outside.close()

  await page.reload()
  await expect(page.getByText('Signed by everyone')).toBeVisible()
  await expect(page.getByRole('link', { name: '/Lease (signed).pdf' })).toBeVisible()
  await expect(page.getByText('Completed', { exact: true })).toBeVisible()
  await shot(page, info, 'sg15-request-done')

  // The signed file verifies: both signatures valid.
  const a = await api(baseURL!, owner, password)
  const files = await a.call('GET', '/files/list?path=/') as { children: { name: string; id: number }[] }
  const signed = files.children.find((c) => c.name === 'Lease (signed).pdf')!
  await a.dispose()
  await page.goto(`/pdf/signing/verify?file=${signed.id}`)
  // The two signatures; the archive timestamp beside them is from the test
  // authority, which Hearth does not trust, so it is intact but unknown.
  await expect(page.getByText('Valid', { exact: true })).toHaveCount(2, { timeout: 30_000 })
  await shot(page, info, 'sg16-verify-request')
})

// A request's text field with rules (internal/fieldrules): the sender
// names it and chooses its content in Request signatures; the signer sees
// a wrong answer named under the field and cannot sign until it is right.
test('a request\'s text field with rules', async ({ page, baseURL, browser }, info) => {
  const owner = unique(info, 'rul')
  await makeUser(baseURL!, owner)
  const id = await putPDF(baseURL!, owner, '/Order.pdf')
  await signIn(page, owner, password)
  await signedIn(page)
  await page.goto(`/pdf/signing/new?file=${id}`)
  await expect(page.getByRole('heading', { name: 'Request signatures: Order.pdf' })).toBeVisible()
  await page.getByLabel('Name', { exact: true }).fill('Carol Outside')
  await page.getByLabel('Email').fill('carol@example.org')
  await page.getByLabel('Identity check for signer 1').selectOption('link')
  await clickPage(page, 1, 0.3, 0.8)
  await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: 'Text' }).click()
  await clickPage(page, 1, 0.3, 0.6)
  await page.locator('.sign-box:not(.sign-ghost)', { hasText: 'Text' }).first().click()
  // The press picks the field and opens its menu of signers; the text
  // field's own settings are in the bar once the menu is closed.
  await expect(page.getByRole('menu')).toBeVisible()
  await page.keyboard.press('Escape')
  const picked = page.getByLabel('Selected field')
  await picked.getByLabel('Name').fill('Email address')
  await picked.getByLabel('Content').selectOption('email')
  await expect(page.getByText(/Click on the page/)).toHaveCount(0)
  await shot(page, info, 'sg30-request-rules')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  const link = await page.getByLabel('Signing link for Carol Outside').textContent()

  const signerZone = new Date().getUTCHours() < 12 ? 'Pacific/Pago_Pago' : 'Pacific/Kiritimati'
  const outside = await browser.newContext({ viewport: page.viewportSize()!, timezoneId: signerZone })
  const cp = await outside.newPage()
  await cp.goto(link!)
  await cp.getByRole('button', { name: 'Agree' }).click()
  await cp.getByRole('tab', { name: 'Type' }).click()
  await cp.getByLabel('Your name').fill('Carol Outside')
  await cp.getByRole('button', { name: 'Use this' }).click()
  await cp.getByLabel('Email address').fill('carol at example')
  await expect(cp.getByText('Enter an email address, such as name@example.com.')).toBeVisible()
  const signNow = cp.getByRole('button', { name: 'Sign', exact: true }).filter({ visible: true }).first()
  await expect(signNow).toBeDisabled()
  await shot(cp, info, 'sg31-signer-rule')
  await cp.getByLabel('Email address').fill('carol@example.org')
  await expect(signNow).toBeEnabled()
  // The signer's own day goes along, for date fields (this browser's is never UTC's, but in the hour before noon).
  const sent = cp.waitForRequest((r) => r.method() === 'POST' && /\/sign\/[^/]+\/sign$/.test(r.url()))
  await signButton(cp).click()
  expect((await sent).postDataJSON().today).toBe(new Date().toLocaleDateString('sv', { timeZone: signerZone }))
  await expect(cp.getByText('Everyone has signed.')).toBeVisible({ timeout: 90_000 })
  await outside.close()
})

// The server signs and its answer is lost on the way: the page shows that it
// is signed, not the form again.
test('signed, and the answer lost', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'lost')
  await makeUser(baseURL!, owner)
  const id = await putPDF(baseURL!, owner, '/Lost.pdf')
  const a = await api(baseURL!, owner, password)
  const r = await a.call('POST', '/signing/requests', { fileId: id, ordered: true, signers: [{ name: 'Lee', email: 'lee@example.org', verify: 'link' }],
    fields: [{ signer: 0, kind: 'signature', box: { page: 1, x: 60, y: 600, w: 180, h: 50 } }] }) as { signers: { link: string }[] }
  await a.dispose()
  await page.route(/\/api\/v1\/sign\/[^/]+\/sign$/, async (route) => { await route.fetch(); await route.abort() })
  await page.goto(new URL(r.signers[0].link).pathname)
  await page.getByRole('button', { name: 'Agree' }).click()
  await draw(page)
  await page.getByRole('button', { name: 'Use this' }).click()
  await signButton(page).click()
  await expect(page.getByText('Everyone has signed.')).toBeVisible({ timeout: 90_000 })
})
