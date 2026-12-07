// The app's hand-off of the phone profile, end to end: the native app
// (signed in as one person) makes the profile's one-time link and opens
// it in the browser, as the iPhone app does (UIApplication.open of the
// link itself: no page or redirect before it; /api is no app link). The
// browser is signed in as somebody else (2026-12-07: the app as one member,
// Safari as the admin account). The profile that comes out is the app's
// person's: their user name, their password, never the browser's.
import { expect, request, test } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { makeUser, password, signIn, signedIn, unique } from './helpers'

test('the app\'s profile link decides the account, not the browser\'s session', async ({ page, baseURL }, info) => {
  const appUser = unique(info, 'ho-app')
  const webUser = unique(info, 'ho-web')
  await makeUser(baseURL!, appUser)
  await makeUser(baseURL!, webUser)

  // The app: its own session (X-Hearth-Client: app, Bearer), then the link.
  const app = await request.newContext({ baseURL, extraHTTPHeaders: { 'X-Hearth-Client': 'app' } })
  const signin = await app.post('/api/v1/auth/signin', { data: { login: appUser, password } })
  expect(signin.status(), await signin.text()).toBe(200)
  const token = (await signin.json()).token as string
  const made = await app.post('/api/v1/native/dav-profile', { data: { device: 'iPhone', mailboxes: [] }, headers: { Authorization: `Bearer ${token}` } })
  expect(made.status(), await made.text()).toBe(201)
  const { url, id } = await made.json() as { url: string; id: number }
  expect(new URL(url).pathname).toMatch(/^\/api\/v1\/native\/dav-profile\/[A-Za-z0-9_-]+$/)

  // The browser, signed in as the other person, opens exactly that link.
  await signIn(page, webUser, password)
  await signedIn(page)
  const [download] = await Promise.all([page.waitForEvent('download'), page.goto(url).catch(() => null)])
  expect(download.suggestedFilename()).toBe('Hearth.mobileconfig')
  const profile = readFileSync((await download.path())!, 'utf8')
  expect(profile).toContain(`/remote.php/dav/principals/users/${appUser}/`)
  expect(profile).not.toContain(webUser)

  // Its password is the app's person's, and the app password the app made.
  const secret = profile.split('<key>CalDAVPassword</key>')[1].split('<string>')[1].split('</string>')[0]
  const dav = await request.newContext({ baseURL, httpCredentials: { username: appUser, password: secret } })
  const found = await dav.fetch('/remote.php/dav/', { method: 'PROPFIND', headers: { Depth: '0' } })
  expect(found.status()).toBe(207)
  await dav.dispose()
  const asApp = await app.get(`/api/v1/native/dav-accounts/${id}`, { headers: { Authorization: `Bearer ${token}` } })
  expect(asApp.status()).toBe(200)
  // The browser's person got no app password from it.
  const mine = await page.request.get('/api/v1/me/security')
  expect(await mine.text()).not.toContain('Contacts and calendars')
  await app.dispose()
})
