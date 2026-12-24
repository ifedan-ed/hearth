// Encryption (phase 4a): a folder encrypted at rest from its details, and
// an end-to-end folder made, filled, shared with a second person and read
// by them, all through the screens, at desktop and phone width. Fails on
// any Content Security Policy or Trusted Types violation (the encryption
// worker and its WebAssembly must load under the page's policy).
import { expect, request, test, type Page } from '@playwright/test'
import { expectInside, makeUser, password, shot, section, signIn, signedIn, unique, watchPolicy } from './helpers'

const passphrase = 'correct horse battery staple'

function watch(page: Page) {
  const bad = watchPolicy(page)
  page.on('pageerror', (e) => bad.push(e.message))
  return bad
}

async function client(baseURL: string, login: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login, password } })).json()).csrf as string
  return { ctx, h: { 'X-CSRF-Token': csrf } }
}

// go moves within the app without reloading the page (a reload locks the
// keys again, by design).
async function go(page: Page, path: string) {
  await page.evaluate((p) => { history.pushState(null, '', p); dispatchEvent(new PopStateEvent('popstate')) }, path)
}

async function details(page: Page, name: string, tab: string) {
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const d = page.getByRole('complementary', { name: 'Details' })
  await section(d, tab)
  return d
}

// setUpKeys makes end-to-end keys in Settings and keeps the recovery key.
async function setUpKeys(page: Page) {
  await page.goto('/settings/encryption')
  await page.getByLabel('Passphrase', { exact: true }).fill(passphrase)
  await page.getByLabel('Passphrase again').fill(passphrase)
  await page.getByRole('button', { name: 'Set up keys' }).click()
  const key = page.getByTestId('recovery-key')
  await expect(key).toHaveText(/^[0-9A-Z]{4}(-[0-9A-Z]{4})+$|^[0-9A-Z ]+$/, { timeout: 30_000 })
  const text = await key.textContent()
  await page.getByLabel('I have kept my recovery key').check()
  await page.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Fingerprint', { exact: true })).toBeVisible()
  return text!
}

test('a folder encrypted at rest', async ({ page, baseURL }, info) => {
  const who = unique(info, 'enr')
  await makeUser(baseURL!, who)
  const { ctx, h } = await client(baseURL!, who)
  await ctx.post('/api/v1/files/folder', { data: { path: '/Taxes' }, headers: h })
  await ctx.put('/api/v1/files/content?path=%2FTaxes%2F2025.txt', { data: 'income and outgoings', headers: h })
  const bad = watch(page)
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  const d = await details(page, 'Taxes', 'Encryption')
  await expect(d.getByTestId('crypt-state')).toHaveText('Not encrypted')
  await d.getByRole('button', { name: 'Encrypt at rest' }).click()
  await expect(d.getByTestId('crypt-state')).toHaveText('Encrypted at rest', { timeout: 20_000 })
  await shot(page, info, '90-encryption-at-rest')
  // Everything still reads as before.
  const got = await ctx.get('/api/v1/files/content?path=%2FTaxes%2F2025.txt')
  expect(await got.text()).toBe('income and outgoings')
  await expect(page.getByText('Encrypted', { exact: true }).first()).toBeVisible()
  await ctx.dispose()
  expect(bad).toEqual([])
})

test('an end-to-end folder shared between two people', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const owner = unique(info, 'eno')
  const friend = unique(info, 'enf')
  await makeUser(baseURL!, owner, { displayName: 'Erin Owner' })
  await makeUser(baseURL!, friend, { displayName: 'Finn Friend' })
  const { ctx, h } = await client(baseURL!, owner)
  await ctx.post('/api/v1/files/folder', { data: { path: '/Vault' }, headers: h })

  // The friend sets up keys first (sharing needs them).
  const other = await browser.newContext({ ...info.project.use })
  const fp = await other.newPage()
  const badFriend = watch(fp)
  await signIn(fp, friend, password)
  await signedIn(fp)
  await setUpKeys(fp)
  await shot(fp, info, '91-encryption-keys')

  const bad = watch(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await setUpKeys(page)
  // In the app from here on: the keys stay unlocked in this tab (a reload
  // asks for the passphrase again, by design).
  await go(page, '/files')
  let d = await details(page, 'Vault', 'Encryption')
  await d.getByRole('button', { name: 'Encrypt end to end' }).click()
  await d.getByRole('button', { name: 'Turn on end-to-end encryption' }).click()
  await expect(d.getByTestId('crypt-state')).toHaveText('End-to-end encrypted', { timeout: 20_000 })
  await shot(page, info, '92-encryption-e2ee-on')
  await page.getByRole('button', { name: 'Close details' }).click()

  // Upload into it: sealed on the device, a random name on the server.
  await go(page, '/files/all/Vault')
  await expect(page.getByText('End-to-end encrypted: files and names')).toBeVisible()
  const secret = 'the plans, encrypted in the browser '.repeat(40000) // ~1.4 MB: two chunks and more
  await page.getByLabel('Choose files to encrypt and upload').setInputFiles({ name: 'Plans.txt', mimeType: 'text/plain', buffer: Buffer.from(secret) })
  await expect(page.getByRole('button', { name: 'Plans.txt', exact: true }).first()).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '93-encryption-e2ee-folder')
  const listing = await (await ctx.get('/api/v1/files/list?path=%2FVault')).json()
  expect(listing.children).toHaveLength(1)
  expect(listing.children[0].name).toMatch(/^[0-9a-f]{32}$/)
  const stored = await (await ctx.get(`/api/v1/files/content?path=${encodeURIComponent('/Vault/' + listing.children[0].name)}`)).body()
  expect(stored.subarray(0, 4).toString()).toBe('HRTH')
  expect(stored.includes(Buffer.from('the plans'))).toBe(false)
  // The server refuses a plain name here.
  const plain = await ctx.put('/api/v1/files/content?path=%2FVault%2Fleak.txt', { data: 'x', headers: h })
  expect(plain.status()).toBe(409)

  // Share it with the friend: their fingerprint is shown first.
  await go(page, '/files')
  d = await details(page, 'Vault', 'Sharing')
  await d.getByRole('combobox').fill(friend)
  await d.getByRole('option', { name: new RegExp(friend) }).click()
  await expect(page.getByText(/Their key fingerprint/)).toBeVisible()
  await shot(page, info, '94-encryption-share')
  await page.getByRole('button', { name: 'Share', exact: true }).click()
  await expect(d.getByRole('listitem').filter({ hasText: 'Finn Friend' })).toBeVisible({ timeout: 20_000 })
  await expect(d.getByRole('button', { name: 'Link', exact: true })).toHaveCount(0)

  // The friend finds it in their files at once (listed under Shared with
  // its place), opens it (after unlocking in this tab) and downloads it.
  await fp.goto('/files/shared')
  const withYou = fp.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Vault' })
  await expect(withYou.getByRole('button', { name: 'Add to My files' })).toHaveCount(0)
  await withYou.getByRole('link', { name: 'Vault' }).click()
  await expect(fp).toHaveURL(/\/files\/all\/Vault/)
  await fp.getByLabel('Encryption passphrase').fill(passphrase)
  await fp.getByRole('button', { name: 'Unlock' }).click()
  await expect(fp.getByRole('button', { name: 'Plans.txt', exact: true }).first()).toBeVisible({ timeout: 30_000 })
  await shot(fp, info, '95-encryption-recipient')
  // Opened in place, with the key the folder gives them too.
  await fp.getByRole('button', { name: 'Plans.txt', exact: true }).first().click()
  const plans = fp.getByRole('dialog', { name: 'Plans.txt' })
  await expect(plans.getByText('the plans, encrypted in the browser').first()).toBeVisible({ timeout: 30_000 })
  await plans.getByRole('button', { name: 'Close' }).click()
  await fp.getByRole('button', { name: 'Actions for Plans.txt' }).click()
  const [download] = await Promise.all([fp.waitForEvent('download'), fp.getByRole('menuitem', { name: 'Download' }).click()])
  expect(download.suggestedFilename()).toBe('Plans.txt')
  const path = await download.path()
  const { readFileSync } = await import('node:fs')
  expect(readFileSync(path).toString()).toBe(secret)

  await other.close()
  await ctx.dispose()
  expect(bad).toEqual([])
  expect(badFriend).toEqual([])
})

// The admin's overview says plainly that nothing has been reviewed, and
// measures end-to-end encryption on this machine (docs/performance.md): the
// run goes on while one is elsewhere in Hearth or in another browser tab,
// and its result is still there on return.
test('the admin overview and the speed on this machine', async ({ page, browserName }, info) => {
  test.setTimeout(240_000)
  const bad = watch(page)
  await signIn(page, 'admin', process.env.E2E_ADMIN_PASSWORD!)
  await signedIn(page)
  await page.goto('/admin/encryption')
  await expect(page.getByTestId('not-reviewed')).toContainText('Not independently reviewed yet')
  const speed = page.getByRole('region', { name: 'Speed on this device' })
  const state = speed.getByRole('status')
  await expect(state).toHaveText('Not measured')
  await speed.getByRole('button', { name: 'Measure' }).click()
  await expect(state).toHaveText('Measuring…')
  await go(page, '/admin/jobs')
  await expect(speed).toHaveCount(0)
  await go(page, '/admin/encryption')
  await expect(state).toHaveText(/Measuring…|Measured/)
  await expect(state).toHaveText('Measured', { timeout: 120_000 })
  await expect(speed.getByText('Yes', { exact: true })).toBeVisible()
  const figures = await speed.innerText()
  console.log(`crypt speed [${info.project.name}]: ${figures.replace(/\n/g, ' ')}`)
  await go(page, '/admin/jobs')
  await expect(speed).toHaveCount(0)
  await go(page, '/admin/encryption')
  await expect.poll(() => speed.innerText()).toBe(figures)
  for (const card of await page.locator('.settings-card').all()) await expectInside(card)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  await shot(page, info, '96-encryption-admin')
  if (browserName === 'chromium') {
    // A tab left in the background is stopped by the browser after a while
    // and goes on when it is shown again.
    const cdp = await page.context().newCDPSession(page)
    await speed.getByRole('button', { name: 'Measure' }).click()
    await expect(state).toHaveText('Measuring…')
    await cdp.send('Page.setWebLifecycleState', { state: 'frozen' })
    await new Promise((r) => setTimeout(r, 2000))
    await cdp.send('Page.setWebLifecycleState', { state: 'active' })
    await expect(state).toHaveText('Measured', { timeout: 120_000 })
  }
  expect(bad).toEqual([])
})
