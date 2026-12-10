// Sign-in, sign-out, wrong passwords and the first screen.
import { expect, test } from '@playwright/test'
import { makeUser, password, shot, signIn, signedIn, signOut, unique } from './helpers'

test('sign in and out', async ({ page, baseURL }, info) => {
  const name = unique(info, 'sam')
  await makeUser(baseURL!, name, { email: `${name}@example.com` })
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  // The tab says the site's name, signed out and (after a screen's own
  // name) signed in.
  await expect(page).toHaveTitle('Hearth Suite')
  await shot(page, info, '01-sign-in')

  await signIn(page, name, 'not the password')
  await expect(page.getByRole('alert')).toHaveText('Wrong username or password')
  await expect(page.getByLabel('Password', { exact: true })).toHaveValue('')
  await shot(page, info, '02-sign-in-wrong-password')

  // By email, in another case.
  await signIn(page, `${name.toUpperCase()}@EXAMPLE.COM`, password)
  await signedIn(page)
  await expect(page.getByText(`, ${name[0].toUpperCase() + name.slice(1)}`)).toBeVisible()
  await expect(page).toHaveTitle(/^(\(\d+\+?\) )?.+ - Hearth Suite$/)
  await shot(page, info, '03-home')

  // The first screen came with the page: a reload paints Home with no
  // request for who is signed in.
  const calls: string[] = []
  page.on('request', (r) => { if (r.url().includes('/api/v1/auth/me')) calls.push(r.url()) })
  await page.reload()
  await signedIn(page)
  expect(calls).toEqual([])

  await signOut(page)
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
})

test('a disabled account is told so only with the right password', async ({ page, baseURL }, info) => {
  const name = unique(info, 'dis')
  const u = await makeUser(baseURL!, name)
  const { api, adminPassword } = await import('./helpers')
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PATCH', `/admin/users/${u.id}`, { disabled: true })
  await admin.dispose()
  await signIn(page, name, password)
  await expect(page.getByRole('alert')).toHaveText('This account is disabled')
})

// The page itself, in each of its designs and states: signin-designs.spec.ts.

test('a stranger\'s wrong tries never keep the owner out of their own browser', async ({ page, browser, baseURL }, info) => {
  const name = unique(info, 'kd')
  await makeUser(baseURL!, name)
  // The owner signs in once on this browser, which is then a known
  // device of the account (internal/auth known.go), and signs out.
  await signIn(page, name, password)
  await signedIn(page)
  await signOut(page)

  // A stranger elsewhere: two wrong tries free, the third earns a wait,
  // and then even the right password waits.
  const other = await browser.newContext({ baseURL, viewport: page.viewportSize() })
  const stranger = await other.newPage()
  for (let i = 1; i <= 3; i++) {
    await signIn(stranger, name, 'not the password')
    await expect(stranger.getByRole('alert')).toHaveText(i < 3 ? 'Wrong username or password' : 'Too many tries. Wait 1 minute.')
  }
  await shot(stranger, info, '04-sign-in-too-many-tries')
  await signIn(stranger, name, password)
  await expect(stranger.getByRole('alert')).toHaveText('Too many tries. Wait 1 minute.')
  await other.close()

  // The owner's own browser is not held back.
  await signIn(page, name, password)
  await signedIn(page)
})
