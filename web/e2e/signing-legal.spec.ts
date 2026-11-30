// Signing to the legal requirements (docs/signing-legal.md), end to end at
// desktop and phone width: the sender choosing each signer's identity
// check; a Hearth account signing in from its link; an outside signer
// passing an emailed code (read from the throwaway Dovecot, E2E_SMTP and
// MAIL_TEST_DOVECOT_IMAP; without them, the link check), agreeing to sign
// electronically, drawing a signature and signing, on the phone project in
// WebKit as an iPhone; the request's page with the checks and the hash
// chain, light and dark; the signing certificate's trail in Verify; paper
// and declining; and the admins' Signing settings.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { devices, expect, request, test, webkit, type Browser, type Page } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { signButton } from './signing-helpers'

test.setTimeout(240_000)

const pdf = readFileSync(new URL('./fixtures/doc.pdf', import.meta.url))
const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''
const mail = !!process.env.E2E_SMTP && !!imap

async function putPDF(baseURL: string, who: string, path: string): Promise<number> {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })
  const h = { 'X-CSRF-Token': (await res.json()).csrf as string }
  expect((await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: pdf, headers: h })).status()).toBeLessThan(300)
  const id = (await (await ctx.get(`/api/v1/files/stat?path=${encodeURIComponent(path)}`)).json()).id as number
  await ctx.dispose()
  return id
}

// codeFor reads the newest signing code mailed to addr from the throwaway
// Dovecot (any address signs in with "pass"), through curl's IMAP.
async function codeFor(addr: string): Promise<string> {
  for (let i = 0; i < 60; i++) {
    try {
      const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
      const ids = (/\* SEARCH ([\d ]+)/.exec(list)?.[1] ?? '').trim().split(' ').filter(Boolean)
      if (ids.length) {
        const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${ids[ids.length - 1]}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
        const m = /Your code: (\d{6})/.exec(msg)
        if (m) return m[1]
      }
    } catch { /* not delivered yet */ }
    await new Promise((r) => setTimeout(r, 500))
  }
  throw new Error(`no code mailed to ${addr}`)
}

// draw makes a signature with a finger (pointer events, as touch gives).
async function draw(page: Page) {
  const pad = page.getByTestId('sign-pad')
  await pad.scrollIntoViewIfNeeded()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
}

async function clickPage(page: Page, n: number, fx: number, fy: number) {
  const layer = page.getByTestId(`page-${n}`)
  await layer.scrollIntoViewIfNeeded()
  const b = (await layer.boundingBox())!
  await page.mouse.click(b.x + b.width * fx, b.y + b.height * fy)
}

// signerPage opens a browser for an outside signer: on the phone project
// WebKit as an iPhone 15 (Safari's engine), else Chromium like the test.
async function signerPage(browser: Browser, phone: boolean, size: { width: number; height: number }) {
  if (phone) {
    const wb = await webkit.launch()
    const ctx = await wb.newContext({ ...devices['iPhone 15'] })
    return { page: await ctx.newPage(), close: () => wb.close() }
  }
  const ctx = await browser.newContext({ viewport: size })
  return { page: await ctx.newPage(), close: () => ctx.close() }
}

test('a request with identity checks, signed and sealed', async ({ page, baseURL, browser }, info) => {
  const phone = info.project.name === 'phone'
  const owner = unique(info, 'own')
  const bob = unique(info, 'bob')
  const carol = `${unique(info, 'carol')}@hearth.test`
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, bob)
  const id = await putPDF(baseURL!, owner, '/Lease.pdf')
  await signIn(page, owner, password)
  await signedIn(page)

  // The sender: a Hearth account (signs in) and someone outside (a code).
  await page.goto(`/pdf/signing/new?file=${id}`)
  await page.getByLabel('Has a Hearth account').check()
  await page.getByLabel('Username').fill(bob)
  await expect(page.getByLabel('Identity check for signer 1')).toHaveValue('account')
  await page.getByRole('button', { name: 'Add a signer' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Carol Outside')
  await page.getByLabel('Email').fill(carol)
  await page.getByLabel('Identity check for signer 2').selectOption(mail ? 'email_code' : 'link')
  await clickPage(page, 1, 0.3, 0.8)
  await page.getByLabel('For', { exact: true }).selectOption({ index: 1 })
  await clickPage(page, 1, 0.7, 0.8)
  await shot(page, info, 'sl01-new-request')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page.getByRole('heading', { name: 'Signers' })).toBeVisible({ timeout: 30_000 })
  const bobLink = await page.getByLabel(`Signing link for ${bob[0].toUpperCase() + bob.slice(1)}`).textContent()
  const carolLink = (await page.getByLabel('Signing link for Carol Outside').textContent())!

  // Bob opens his link signed out: he is asked to sign in, and comes back.
  const inside = await browser.newContext({ viewport: page.viewportSize()! })
  const bp = await inside.newPage()
  await bp.goto(bobLink!)
  await expect(bp.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await shot(bp, info, 'sl02-account-check')
  await bp.getByRole('link', { name: 'Sign in' }).click()
  await bp.getByLabel('Username or email').fill(bob)
  await bp.getByLabel('Password', { exact: true }).fill(password)
  await bp.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(bp.getByRole('heading', { name: 'Agree to sign electronically' })).toBeVisible({ timeout: 30_000 })
  await shot(bp, info, 'sl03-consent')
  await bp.getByRole('button', { name: 'Agree' }).click()
  await draw(bp)
  await bp.getByRole('button', { name: 'Use this' }).click()
  await expect(bp.getByRole('img', { name: 'Your signature here' })).toBeVisible()
  await shot(bp, info, 'sl04-sign')
  await signButton(bp).click()
  await expect(bp.getByText('You have signed.')).toBeVisible({ timeout: 60_000 })
  await inside.close()

  // Carol: on a phone, Safari's engine. Code, agree, draw, sign.
  const s = await signerPage(browser, phone, page.viewportSize()!)
  const cp = s.page
  await cp.goto(carolLink)
  if (mail) {
    await expect(cp.getByRole('heading', { name: 'Confirm it is you' })).toBeVisible()
    await shot(cp, info, 'sl05-code')
    await cp.getByRole('button', { name: 'Send the code' }).click()
    await cp.getByLabel('Code').fill(await codeFor(carol))
    await shot(cp, info, 'sl06-code-typed')
    await cp.getByRole('button', { name: 'Confirm' }).click()
  }
  await expect(cp.getByRole('heading', { name: 'Agree to sign electronically' })).toBeVisible({ timeout: 30_000 })
  await expect(cp.getByLabel('Disclosure')).toContainText('paper')
  await shot(cp, info, 'sl07-consent-iphone')
  await cp.getByRole('button', { name: 'Agree' }).click()
  await draw(cp)
  await shot(cp, info, 'sl08-drawn')
  await cp.getByRole('button', { name: 'Use this' }).click()
  await expect(cp.getByRole('img', { name: 'Your signature here' })).toBeVisible()
  await shot(cp, info, 'sl09-ready')
  await signButton(cp).click()
  await expect(cp.getByText('Everyone has signed.')).toBeVisible({ timeout: 120_000 })
  await expect(cp.getByRole('link', { name: 'Signing certificate', exact: true })).toBeVisible()
  await shot(cp, info, 'sl10-done')
  // No sideways scroll on the signer's page.
  expect(await cp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
  await s.close()

  // The sender's view: each check and its result, the chain intact.
  await page.reload()
  await expect(page.getByText('Signed by everyone')).toBeVisible()
  await expect(page.getByText('Hash chain intact')).toBeVisible()
  await expect(page.getByText(/Signed in to Hearth as/).first()).toBeVisible()
  await expect(page.getByRole('link', { name: 'Signing certificate', exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: 'How it was produced' })).toBeVisible()
  await shot(page, info, 'sl11-request-done')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'sl12-request-done-dark')
  await page.emulateMedia({ colorScheme: 'light' })

  // Verify on the signing certificate: the attached trail, checked.
  const a = await api(baseURL!, owner, password)
  const files = await a.call('GET', '/files/list?path=/') as { children: { name: string; id: number }[] }
  const rec = files.children.find((c) => c.name === 'Lease (signing certificate).pdf')!
  await a.dispose()
  await page.goto(`/pdf/signing/verify?file=${rec.id}`)
  await expect(page.getByText(/Audit trail of request/)).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText('Hash chain intact')).toBeVisible()
  await shot(page, info, 'sl13-verify-record')
})

test('paper and declining', async ({ baseURL, browser, page }, info) => {
  const owner = unique(info, 'own')
  await makeUser(baseURL!, owner)
  const id = await putPDF(baseURL!, owner, '/Offer.pdf')
  const a = await api(baseURL!, owner, password)
  const r = await a.call('POST', '/signing/requests', { fileId: id, ordered: true,
    signers: [{ name: 'Pat Paper', email: 'pat@example.org', verify: 'link' }],
    fields: [{ signer: 0, kind: 'signature', box: { page: 1, x: 60, y: 600, w: 180, h: 50 } }] }) as { id: number; signers: { link: string }[] }
  const ctx = await browser.newContext({ viewport: page.viewportSize()! })
  const sp = await ctx.newPage()
  await sp.goto(r.signers[0].link)
  await sp.getByRole('button', { name: 'Ask for paper instead' }).click()
  await sp.getByLabel('Note to the sender').fill('Please post it')
  await shot(sp, info, 'sl14-paper')
  await sp.getByRole('button', { name: 'Send' }).click()
  await expect(sp.getByText('You asked to sign on paper.')).toBeVisible()
  await sp.getByRole('button', { name: 'Decline' }).click()
  await sp.getByRole('dialog').getByRole('button', { name: 'Decline' }).click()
  await expect(sp.getByText('This request is closed: declined.')).toBeVisible()
  await shot(sp, info, 'sl15-declined')
  await ctx.close()
  const req = await a.call('GET', `/signing/requests/${r.id}`) as { status: string; record: boolean; signers: { declinedReason: string; paperRequestedAt: string }[] }
  expect(req.status).toBe('declined')
  expect(req.signers[0].declinedReason).toBe('Did not agree to sign electronically')
  expect(req.signers[0].paperRequestedAt).toBeTruthy()
  await expect.poll(async () => (await a.call('GET', `/signing/requests/${r.id}`) as { record: boolean }).record).toBe(true)
  await a.dispose()
})

test('the admins\' signing settings', async ({ page }, info) => {
  await signIn(page, 'admin', process.env.E2E_ADMIN_PASSWORD!)
  await signedIn(page)
  await page.goto('/admin/signing')
  await expect(page.getByLabel('Disclosure')).toContainText('electronically')
  await expect(page.getByText('Completed requests')).toBeVisible()
  await shot(page, info, 'sl16-admin-signing')
  await page.getByLabel('Identity evidence').selectOption('30')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved')).toBeVisible()
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'sl17-admin-signing-dark')
})
