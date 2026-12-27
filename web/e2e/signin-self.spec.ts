// Signing in without an admin's help (docs/decisions.md, 2026-12-06,
// "Self-service sign-in"): the name and then the password on two pages,
// a code mailed to a member (Get a code) with the name carried over,
// Guest sign in, Forgot password and its link's page, Create account in
// both of its modes (with a password or a passkey; the waiting person
// told so at sign-in), and an admin adding people by address. The mail is
// read back from the throwaway mail server (MAIL_TEST_DOVECOT=1); the
// tests that need it skip without. Runs at desktop and phone size and in
// WebKit (desktop and iPhone). Screenshots self-*.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, nav, openUserMenu, password, shot, signIn, signedIn, signOut, unique } from './helpers'
import { linkIn, mailOn, newest } from './mailbox'
import { smallTargets } from './signin-designs'

// settings saves the admins' sign-in settings through their API.
async function settings(baseURL: string, body: { emailCodes?: boolean; signup?: 'off' | 'open' | 'approval'; signupDomains?: string[]; signupGroupIds?: number[]; guestsJoin?: boolean }) {
  const admin = await api(baseURL, 'admin', adminPassword())
  await admin.call('PUT', '/admin/signin-settings', { emailCodes: true, signup: 'off', signupDomains: [], signupGroupIds: [], guestsJoin: false, ...body })
  await admin.dispose()
}

// Every test leaves the settings as the other suites expect them.
test.afterEach(async ({ baseURL }) => { await settings(baseURL!, {}) })

// mailed waits for a mail to addr and gives its text.
async function mailed(addr: string, subject: RegExp): Promise<string> {
  let msg = ''
  await expect.poll(() => (msg = newest(addr, subject)), { timeout: 20_000 }).not.toBe('')
  return msg
}

// sound checks what holds on every page here: fields of 16px or more
// (iOS Safari zooms on smaller ones), no sideways scroll, and on a phone
// nothing to press under 44px.
async function sound(page: Page, phone: boolean) {
  for (const field of await page.locator('.sx input:not(.sx-offstage)').all()) expect(parseFloat(await field.evaluate((e) => getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
  if (phone) expect(await smallTargets(page), 'touch targets under 44px').toEqual([])
}

test('the name, then the password, with a passkey on the first page', async ({ page, baseURL }, info) => {
  const name = unique(info, 'two')
  await makeUser(baseURL!, name)
  await page.goto('/')
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
  // The first page asks for the name alone; a passkey is offered on it.
  await expect(page.getByLabel('Password', { exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Sign in with a passkey' })).toBeVisible()
  await sound(page, isPhone(info))
  await shot(page, info, 'self-01-name')
  await page.getByLabel('Username or email').fill(name)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Enter password' })).toBeVisible()
  await expect(page.getByLabel('Password', { exact: true })).toBeFocused()
  await sound(page, isPhone(info))
  await shot(page, info, 'self-02-password')
  // The name is the way back, and is kept.
  await page.getByRole('button', { name: `${name}, change` }).click()
  await expect(page.getByLabel('Username or email')).toHaveValue(name)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await signedIn(page)
})

test('Get a code: a member signs in with a mailed code, the name carried over', async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const name = unique(info, 'cod')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, name, { email: addr })
  await page.goto('/')
  await page.getByLabel('Username or email').fill(name)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Get a code' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Forgot password' })).toBeVisible()
  await sound(page, isPhone(info))
  await shot(page, info, 'self-03-password-ways')
  await page.getByRole('button', { name: 'Get a code' }).click()
  // The code's page shows the name typed; nothing is typed again.
  await expect(page.getByRole('heading', { level: 1, name: 'Enter the code' })).toBeVisible()
  await expect(page.getByRole('button', { name: `${name}, change` })).toBeVisible()
  await expect(page.getByLabel('Code')).toBeFocused()
  await sound(page, isPhone(info))
  await shot(page, info, 'self-04-code')
  const code = (await mailed(addr, /^Your Hearth Suite code: \d{6}/)).match(/^Subject: Your Hearth Suite code: (\d{6})/m)![1]
  // The way back is the password's page, with the name still there.
  await page.getByRole('button', { name: `${name}, change` }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Enter password' })).toBeVisible()
  await expect(page.getByRole('button', { name: `${name}, change` })).toBeVisible()
  // Asked again within the wait: the same code stands.
  await page.getByRole('button', { name: 'Get a code' }).click()
  await page.getByLabel('Code').fill(code)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await signedIn(page)
})

test('Guest sign in: its own page, and a member\'s address there is no dead end', async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const name = unique(info, 'gsi')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, name, { email: addr })
  await page.goto('/')
  await expect(page.getByRole('button', { name: 'Guest sign in' })).toBeVisible()
  // An address typed on the first page comes along.
  await page.getByLabel('Username or email').fill(addr)
  await page.getByRole('button', { name: 'Guest sign in' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Guest sign in' })).toBeVisible()
  await expect(page.getByLabel('Email')).toHaveValue(addr)
  // No password is asked for anywhere on the guests' page.
  await expect(page.locator('.sx input[type="password"]')).toHaveCount(0)
  await sound(page, isPhone(info))
  await shot(page, info, 'self-05-guest')
  await page.getByRole('button', { name: 'Send code' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Enter the code' })).toBeVisible()
  await shot(page, info, 'self-06-guest-code')
  const code = (await mailed(addr, /^Your Hearth Suite code: \d{6}/)).match(/^Subject: Your Hearth Suite code: (\d{6})/m)![1]
  await page.getByLabel('Code').fill(code)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await signedIn(page)
})

test('Forgot password: a mailed link sets a new password, once', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const name = unique(info, 'fgt')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, name, { email: addr })
  await page.goto('/')
  await page.getByLabel('Username or email').fill(name)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await page.getByRole('button', { name: 'Forgot password' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Forgot password' })).toBeVisible()
  // The name typed is carried over.
  await expect(page.getByLabel('Username or email')).toHaveValue(name)
  await sound(page, isPhone(info))
  await shot(page, info, 'self-07-forgot')
  await page.getByRole('button', { name: 'Send link' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Check your mail' })).toBeVisible()
  await shot(page, info, 'self-08-forgot-sent')
  const link = linkIn(await mailed(addr, /Reset your Hearth Suite password/), '/invite/reset')
  expect(link).toMatch(/^\/invite\/reset#[\w-]{43}$/)

  // The link's page, in a browser of its own.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const p = await ctx.newPage()
  await p.goto(link)
  await expect(p.getByRole('heading', { level: 1, name: 'New password' })).toBeVisible()
  await expect(p.getByLabel('Username')).toHaveValue(name)
  // The token is out of the address bar.
  expect(new URL(p.url()).hash).toBe('')
  await sound(p, isPhone(info))
  await shot(p, info, 'self-09-new-password')
  await p.getByLabel('Password', { exact: true }).fill('a brand new password')
  await p.getByRole('button', { name: 'Save' }).click()
  await signedIn(p)
  await ctx.close()

  // Used: the link says so, with the way to the sign-in page.
  await page.goto(link)
  await expect(page.getByRole('alert')).toHaveText('This link can no longer be used')
  await shot(page, info, 'self-10-link-gone')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  // The old password no longer signs in; the new one does.
  await signIn(page, name, password)
  await expect(page.getByRole('alert')).toHaveText('Wrong username or password')
  await signIn(page, name, 'a brand new password')
  await signedIn(page)
})

test('Create account: off until the admins allow it; the mailed link makes the account', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const name = unique(info, 'new')
  const addr = `${name}@hearth.test`
  await page.goto('/')
  await expect(page.getByLabel('Username or email')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Create account' })).toHaveCount(0)

  await settings(baseURL!, { signup: 'open', signupDomains: ['hearth.test'] })
  await page.goto('/')
  // The sign-in page once sign-ups are on: Create account under the form.
  await expect(page.getByRole('button', { name: 'Create account' })).toBeVisible()
  await shot(page, info, 'self-10b-signin-create')
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Create account' })).toBeVisible()
  await page.getByLabel('Name', { exact: true }).fill('Nia New')
  await page.getByLabel('Username').fill(name)
  // An address outside the admins' domains is refused.
  await page.getByLabel('Email').fill(`${name}@elsewhere.test`)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await sound(page, isPhone(info))
  await shot(page, info, 'self-11-create')
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByRole('alert')).toHaveText('This address cannot create an account here')
  await page.getByLabel('Email').fill(addr)
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Check your mail' })).toBeVisible()
  await shot(page, info, 'self-12-create-sent')
  const link = linkIn(await mailed(addr, /Confirm your Hearth Suite account/), '/invite/confirm')
  expect(link).toMatch(/^\/invite\/confirm#[\w-]{43}$/)

  // Another browser: the password chosen is asked, and a wrong one refused.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const other = await ctx.newPage()
  await other.goto(link)
  await expect(other.getByLabel('Password', { exact: true })).toBeVisible()
  await shot(other, info, 'self-13-confirm-password')
  await other.getByLabel('Password', { exact: true }).fill('not the password')
  await other.getByRole('button', { name: 'Create account' }).click()
  await expect(other.getByRole('alert')).toHaveText('Wrong password')
  await ctx.close()

  // The browser that asked: the link signs in.
  await page.goto(link)
  await signedIn(page)
  await expect(page.getByText(', Nia')).toBeVisible()
})

test('Create account, needs approval: the account waits for an admin', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  test.setTimeout(120_000)
  const name = unique(info, 'apr')
  const addr = `${name}@hearth.test`
  await settings(baseURL!, { signup: 'approval' })
  await page.goto('/')
  await page.getByRole('button', { name: 'Create account' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Abe Asks')
  await page.getByLabel('Username').fill(name)
  await page.getByLabel('Email').fill(addr)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Check your mail' })).toBeVisible()
  await shot(page, info, 'self-13c-approval-sent')
  await page.goto(linkIn(await mailed(addr, /Confirm your Hearth Suite account/), '/invite/confirm'))
  await expect(page.getByRole('heading', { level: 1, name: 'Waiting for approval' })).toBeVisible()
  await shot(page, info, 'self-14-waiting')
  // Not an account yet: the right password is told it waits, a wrong one
  // reads as any wrong one.
  await signIn(page, name, 'not the password')
  await expect(page.getByRole('alert')).toHaveText('Wrong username or password')
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('alert')).toHaveText("Your account is waiting for an administrator's approval")
  await sound(page, isPhone(info))
  await shot(page, info, 'self-14b-waiting-signin')

  // The admin: told under the bell, and the list in Users.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const a = await ctx.newPage()
  await signIn(a, 'admin', adminPassword())
  await signedIn(a)
  await (await openUserMenu(a)).getByRole('link', { name: 'Administration' }).click()
  const waiting = a.getByRole('region', { name: 'Waiting for approval' })
  const row = waiting.getByRole('listitem').filter({ hasText: addr })
  await expect(row).toContainText('Abe Asks')
  await shot(a, info, 'self-15-admin-waiting')
  await row.getByRole('button', { name: 'Approve' }).click()
  await expect(row).toHaveCount(0)
  await expect(a.getByRole('button', { name: new RegExp(name) })).toBeVisible()
  await ctx.close()

  // Told by mail, and in with the password chosen.
  await mailed(addr, /Your Hearth Suite account is ready/)
  await signIn(page, name, password)
  await signedIn(page)
})

test('an admin adds people by email; each sets a password from the mailed link', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  test.setTimeout(120_000)
  const one = `${unique(info, 'abe')}@hearth.test`, two = `${unique(info, 'abf')}@hearth.test`
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await (await openUserMenu(page)).getByRole('link', { name: 'Administration' }).click()
  await page.getByRole('button', { name: 'Add by email' }).click()
  const dialog = page.getByRole('dialog', { name: 'Add by email' })
  await dialog.getByLabel('Email addresses').fill(`${one}, ${two}\nnot-an-address`)
  await shot(page, info, 'self-16-add-by-email')
  await dialog.getByRole('button', { name: 'Add', exact: true }).click()
  const done = page.getByRole('dialog', { name: 'Added by email' })
  await expect(done.getByRole('listitem').filter({ hasText: one })).toContainText('Added')
  await expect(done.getByRole('listitem').filter({ hasText: two })).toContainText('Added')
  await expect(done.getByRole('listitem').filter({ hasText: 'not-an-address' })).toContainText('Not an address')
  await shot(page, info, 'self-17-added')
  await done.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByRole('button', { name: new RegExp(one.split('@')[0]) })).toBeVisible()

  // The first person follows the link and sets a password.
  const link = linkIn(await mailed(one, /added you to Hearth Suite/), '/invite/reset')
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const p = await ctx.newPage()
  await p.goto(link)
  await expect(p.getByRole('heading', { level: 1, name: 'Set password' })).toBeVisible()
  await expect(p.getByLabel('Username')).toHaveValue(one.split('@')[0])
  await shot(p, info, 'self-18-set-password')
  await p.getByLabel('Password', { exact: true }).fill(password)
  await p.getByRole('button', { name: 'Save' }).click()
  await signedIn(p)
  await ctx.close()

  // The second never opened the mail: Forgot password mails another link.
  const ctx2 = await browser.newContext({ ...info.project.use, baseURL })
  const q = await ctx2.newPage()
  await q.goto('/')
  await q.getByLabel('Username or email').fill(two)
  await q.getByRole('button', { name: 'Next', exact: true }).click()
  await q.getByRole('button', { name: 'Forgot password' }).click()
  await q.getByRole('button', { name: 'Send link' }).click()
  await q.goto(linkIn(await mailed(two, /Set your Hearth Suite password/), '/invite/reset'))
  await q.getByLabel('Password', { exact: true }).fill(password)
  await q.getByRole('button', { name: 'Save' }).click()
  await signedIn(q)
  await ctx2.close()
})

test('Administration, Sign-in: who may get in by themselves', async ({ page, baseURL }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await (await openUserMenu(page)).getByRole('link', { name: 'Administration' }).click()
  await (await nav(page, 'Administration')).getByRole('link', { name: 'Sign-in', exact: true }).click()
  const form = page.getByRole('region', { name: 'Accounts' })
  // The defaults: members' codes on, creating accounts off.
  await expect(form.getByRole('switch', { name: 'Emailed sign-in codes for members' })).toHaveAttribute('aria-checked', 'true')
  await expect(form.getByLabel('Creating accounts')).toHaveValue('off')
  await expect(form.getByLabel('Allowed email domains')).toHaveCount(0)
  // The choice saves as it changes; the domains have their own button.
  await form.getByLabel('Creating accounts').selectOption('approval')
  await form.getByLabel('Allowed email domains').fill('hearth.test, example.org')
  await shot(page, info, 'self-19-admin-accounts')
  await form.getByRole('button', { name: 'Save domains' }).click()
  await expect(form.getByLabel('Allowed email domains')).toHaveValue('example.org, hearth.test')
  const admin = await api(baseURL!, 'admin', adminPassword())
  expect(await admin.call('GET', '/admin/signin-settings')).toEqual({ emailCodes: true, signup: 'approval', signupDomains: ['example.org', 'hearth.test'], signupGroupIds: [], guestsJoin: false })
  // Default groups: ticked, saved as they change.
  const group = await admin.call('POST', '/admin/groups', { name: unique(info, 'Joiners') }) as { id: number; name: string }
  await page.reload()
  const groups = form.getByRole('group', { name: 'Default groups' })
  await groups.getByLabel(group.name).check()
  await expect(groups.getByLabel(group.name)).toBeChecked()
  await sound(page, isPhone(info))
  await shot(page, info, 'self-19b-admin-default-groups')
  await expect.poll(async () => ((await admin.call('GET', '/admin/signin-settings')) as { signupGroupIds: number[] }).signupGroupIds).toEqual([group.id])
  // Guests' own way, which the domains and groups are of too.
  await form.getByLabel('Creating accounts').selectOption('off')
  await expect(groups).toHaveCount(0)
  const guests = form.getByRole('switch', { name: 'Guests can get a full account' })
  await expect(guests).toHaveAttribute('aria-checked', 'false')
  await guests.click()
  await expect(guests).toHaveAttribute('aria-checked', 'true')
  await expect(groups).toBeVisible()
  await shot(page, info, 'member-05-admin-switch')
  await admin.call('DELETE', `/admin/groups/${group.id}`)
  await admin.dispose()
})

test('Create account with a passkey: made at the mailed link, then the passkey signs in', async ({ page, browser, baseURL, browserName }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  // The virtual authenticator is Chromium's (a CDP session); WebKit has none.
  test.skip(browserName !== 'chromium', 'the virtual authenticator is Chromium only')
  test.setTimeout(120_000)
  const name = unique(info, 'pkn')
  const addr = `${name}@hearth.test`
  await settings(baseURL!, { signup: 'open' })
  // The apps' Create account opens the page there (/?signup).
  await page.goto('/?signup')
  await expect(page.getByRole('heading', { level: 1, name: 'Create account' })).toBeVisible()
  await page.getByLabel('Name', { exact: true }).fill('Pia Passkey')
  await page.getByLabel('Username').fill(name)
  await page.getByLabel('Email').fill(addr)
  await page.getByRole('button', { name: 'Use a passkey instead' }).click()
  await expect(page.getByLabel('Password', { exact: true })).toHaveCount(0)
  await sound(page, isPhone(info))
  await shot(page, info, 'self-11b-create-passkey')
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Check your mail' })).toBeVisible()
  const link = linkIn(await mailed(addr, /Confirm your Hearth Suite account/), '/invite/confirm')

  // Opened in another browser (the mail app's): the passkey is made there.
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const other = await ctx.newPage()
  const cdp = await ctx.newCDPSession(other)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })
  await other.goto(link)
  await expect(other.getByRole('button', { name: 'Create passkey' })).toBeVisible()
  await sound(other, isPhone(info))
  await shot(other, info, 'self-13b-confirm-passkey')
  await other.getByRole('button', { name: 'Create passkey' }).click()
  await signedIn(other)
  await expect(other.getByText(', Pia')).toBeVisible()
  // Signed out, the passkey alone signs in again.
  await signOut(other)
  await other.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await signedIn(other)
  await ctx.close()
})

// A guest becomes a member (docs/decisions.md, 2026-12-27). Screenshots
// member-*.

test('a guest gets a full account in Settings, Account, when the admins allow it', async ({ page, baseURL }, info) => {
  const name = unique(info, 'gm')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, addr, { kind: 'guest', email: addr, displayName: 'Gale Guest' })
  await settings(baseURL!, { guestsJoin: false })
  await signIn(page, addr, password)
  await signedIn(page)
  const offer = page.getByRole('button', { name: 'Get a full account' })
  await page.goto('/settings/account')
  await expect(page.getByRole('heading', { level: 1, name: 'Account' })).toBeVisible()
  await expect(page.getByText('Storage used')).toBeVisible()
  await expect(offer).toHaveCount(0)

  // Allowed: in Settings, Account, and nowhere a guest lands.
  await settings(baseURL!, { guestsJoin: true })
  await expect(async () => { await page.reload(); await expect(offer).toBeVisible({ timeout: 4000 }) }).toPass({ timeout: 30_000 })
  await page.goto('/files')
  await expect(page.getByRole('main')).toBeVisible()
  await expect(page.getByText('full account')).toHaveCount(0)
  await page.goto('/settings/account')
  await offer.scrollIntoViewIfNeeded()
  await shot(page, info, 'member-01-offer')
  await offer.click()
  const form = page.getByRole('dialog', { name: 'Get a full account' })
  await expect(form.getByLabel('Email')).toHaveValue(addr)
  await expect(form.getByLabel('Email')).toHaveAttribute('readonly', '')
  await expect(form.getByLabel('Name', { exact: true })).toHaveValue('Gale Guest')
  await expect(form.getByLabel('Username')).toHaveValue(name)
  for (const field of await form.locator('input').all()) expect(parseFloat(await field.evaluate((e) => getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(isPhone(info) ? 16 : 12)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
  await form.getByLabel('Password', { exact: true }).fill('a new long password')
  await shot(page, info, 'member-02-form')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'member-03-form-dark')
  await page.emulateMedia({ colorScheme: null })
  // Somebody else's username: said, and nothing lost.
  await form.getByLabel('Username').fill('admin')
  await form.getByRole('button', { name: 'Get account' }).click()
  await expect(form.getByRole('alert')).toContainText('Username taken')
  await form.getByLabel('Username').fill(name)
  await form.getByRole('button', { name: 'Get account' }).click()

  // A member, signed in still, at the same place.
  await expect(form).toHaveCount(0, { timeout: 20_000 })
  await expect(page.getByRole('heading', { level: 1, name: 'Account' })).toBeVisible()
  await expect(page.getByText('Storage used')).toBeVisible()
  await expect(offer).toHaveCount(0)
  await shot(page, info, 'member-04-done')
  await signOut(page)
  await signIn(page, name, 'a new long password')
  await signedIn(page)
})

test('a guest gets a full account with a passkey', async ({ page, baseURL, browserName }, info) => {
  test.skip(browserName !== 'chromium', 'the virtual authenticator is Chromium only')
  const name = unique(info, 'gk')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, addr, { kind: 'guest', email: addr })
  await settings(baseURL!, { guestsJoin: true })
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })
  await signIn(page, addr, password)
  await signedIn(page)
  await page.goto('/settings/account')
  await page.getByRole('button', { name: 'Get a full account' }).click()
  const form = page.getByRole('dialog', { name: 'Get a full account' })
  await form.getByRole('button', { name: 'Use a passkey instead' }).click()
  await expect(form.getByLabel('Password', { exact: true })).toHaveCount(0)
  await form.getByRole('button', { name: 'Get account' }).click()
  await expect(form).toHaveCount(0, { timeout: 20_000 })
  await expect(page.getByRole('heading', { level: 1, name: 'Account' })).toBeVisible()
  await signOut(page)
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await signedIn(page)
})

test('an admin makes a guest a member', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const name = unique(info, 'mk')
  const who = `Mika ${name}`
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, addr, { kind: 'guest', email: addr, displayName: who })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/users')
  await page.getByLabel('Search users').fill(addr)
  await page.getByRole('button', { name: new RegExp(who) }).click()
  const dialog = page.getByRole('dialog', { name: who })
  await expect(dialog.getByRole('button', { name: 'Make member' })).toBeVisible()
  await shot(page, info, 'member-06-admin-button')
  await dialog.getByRole('button', { name: 'Make member' }).click()
  await expect(page.getByText('Now a member. Link sent.')).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Make member' })).toHaveCount(0)
  await expect(dialog.getByRole('switch', { name: 'Admin' })).toBeVisible()
  const link = linkIn(await mailed(addr, /added you to Hearth Suite/), '/invite/reset')
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const p = await ctx.newPage()
  await p.goto(link)
  await p.getByLabel('Password', { exact: true }).fill(password)
  await p.getByRole('button', { name: 'Save' }).click()
  await signedIn(p)
  await ctx.close()
})

// The rest of what the manual promises here (admin/signin.md, "Forgotten
// passwords"; admin/users.md, "Approving new accounts" and "Adding people
// by email"; user/getting-started.md).

test('Forgot password: the same answer for no account; the reset signs other browsers out', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  test.setTimeout(120_000)
  // Nobody by that name: the page answers as for an account.
  await page.goto('/')
  await page.getByLabel('Username or email').fill(`${unique(info, 'nobody')}@hearth.test`)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await page.getByRole('button', { name: 'Forgot password' }).click()
  await page.getByRole('button', { name: 'Send link' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Check your mail' })).toBeVisible()

  // Someone signed in elsewhere is signed out by the reset.
  const name = unique(info, 'fgo')
  const addr = `${name}@hearth.test`
  await makeUser(baseURL!, name, { email: addr })
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const elsewhere = await ctx.newPage()
  await signIn(elsewhere, name, password)
  await signedIn(elsewhere)
  await page.goto('/')
  await page.getByLabel('Username or email').fill(addr)
  await page.getByRole('button', { name: 'Next', exact: true }).click()
  await page.getByRole('button', { name: 'Forgot password' }).click()
  await page.getByRole('button', { name: 'Send link' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Check your mail' })).toBeVisible()
  await page.goto(linkIn(await mailed(addr, /Reset your Hearth Suite password/), '/invite/reset'))
  await page.getByLabel('Password', { exact: true }).fill('another new password')
  await page.getByRole('button', { name: 'Save' }).click()
  await signedIn(page)
  // The other browser's session is gone: its next request finds no session.
  expect((await elsewhere.request.get('/api/v1/auth/me')).status()).toBe(401)
  await ctx.close()
})

test('Emailed sign-in codes off: the password page has no Get a code', async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1): without mail the page offers no code anyway')
  const name = unique(info, 'nocode')
  await makeUser(baseURL!, name, { email: `${name}@hearth.test` })
  await settings(baseURL!, { emailCodes: false })
  // Each server process trusts its copy of the settings for 5 seconds
  // (internal/signinways): the page shows the change by then.
  await expect.poll(async () => {
    await page.goto('/')
    await page.getByLabel('Username or email').fill(name)
    await page.getByRole('button', { name: 'Next', exact: true }).click()
    await expect(page.getByLabel('Password', { exact: true })).toBeVisible()
    // Forgot password stays: only the codes are off.
    await expect(page.getByRole('button', { name: 'Forgot password' })).toBeVisible()
    return page.getByRole('button', { name: 'Get a code' }).count()
  }, { timeout: 15_000, intervals: [1_000, 2_000] }).toBe(0)
  // The password still signs in.
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await signedIn(page)
})

test('Create account, needs approval: Decline removes the request and mails nothing', async ({ page, browser, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  test.setTimeout(120_000)
  const name = unique(info, 'dcl')
  const addr = `${name}@hearth.test`
  await settings(baseURL!, { signup: 'approval' })
  await page.goto('/')
  await page.getByRole('button', { name: 'Create account' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Dee Declined')
  await page.getByLabel('Username').fill(name)
  await page.getByLabel('Email').fill(addr)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Create account' }).click()
  await page.goto(linkIn(await mailed(addr, /Confirm your Hearth Suite account/), '/invite/confirm'))
  await expect(page.getByRole('heading', { level: 1, name: 'Waiting for approval' })).toBeVisible()

  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const a = await ctx.newPage()
  await signIn(a, 'admin', adminPassword())
  await signedIn(a)
  await a.goto('/admin/users')
  const row = a.getByRole('region', { name: 'Waiting for approval' }).getByRole('listitem').filter({ hasText: addr })
  await row.getByRole('button', { name: 'Decline' }).click()
  await expect(row).toHaveCount(0)
  await ctx.close()
  await signIn(page, name, password)
  await expect(page.getByRole('alert')).toHaveText('Wrong username or password')
  // No mail but the confirmation.
  await page.waitForTimeout(3_000)
  expect(newest(addr, /ready|declined|refused/i)).toBe('')
})

test('Add by email: groups ticked are joined; an address with an account is shown as such', async ({ page, baseURL }, info) => {
  test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  const have = unique(info, 'hav')
  await makeUser(baseURL!, have, { email: `${have}@hearth.test` })
  const fresh = `${unique(info, 'grp')}@hearth.test`
  const group = unique(info, 'Team ')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const g = await admin.call('POST', '/admin/groups', { name: group })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/users')
  await page.getByRole('button', { name: 'Add by email' }).click()
  const dialog = page.getByRole('dialog', { name: 'Add by email' })
  await dialog.getByLabel('Email addresses').fill(`${fresh} ${have}@hearth.test`)
  await dialog.getByLabel(group).check()
  await dialog.getByRole('button', { name: 'Add', exact: true }).click()
  const done = page.getByRole('dialog', { name: 'Added by email' })
  await expect(done.getByRole('listitem').filter({ hasText: fresh })).toContainText('Added')
  await expect(done.getByRole('listitem').filter({ hasText: `${have}@hearth.test` })).toContainText('Has an account')
  await done.getByRole('button', { name: 'Done' }).click()
  const list = await admin.call('GET', `/admin/users?q=${fresh.split('@')[0]}`) as { users: { username: string; groups: { id: number }[] }[] }
  const made = list.users.find((u) => u.username === fresh.split('@')[0])
  expect((made?.groups ?? []).map((x) => x.id)).toContain(g.id)
  await admin.dispose()
})
