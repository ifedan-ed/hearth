// Administration, Get the apps (internal/appreleases): made-up builds in
// the run's releases folder (E2E_APP_RELEASES, the server's
// APP_RELEASES_DIR), Hearth's and Hearth Talk's apart, listed latest first
// with older versions below; an
// Android build downloads through the page; Install asks for an iOS link,
// which a Hearth on http refuses. Desktop, phone and iPhone; on phones
// the mobile audit's rules too. Screenshots
// app-releases-*.
import { expect, test } from '@playwright/test'
import { createHash } from 'node:crypto'
import { mkdirSync, renameSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { adminPassword, isPhone, shot, signIn, signedIn, watchPolicy } from './helpers'
import { audit } from './phone-audit'

const dir = process.env.E2E_APP_RELEASES!

// Hearth's entries carry no app, as the script wrote them before Talk;
// Talk's first build is the newest entry and has its own numbering.
const builds = [
  { app: 'talk', platform: 'android', version: '0.1.0', build: 1, file: 'android/talk-0.1.0-1.apk', body: 'talk apk '.repeat(20000), bundleId: 'com.maintainer.hearth.talk' },
  { platform: 'android', version: '1.3.0', build: 9, file: 'android/hearth-1.3.0-9.apk', body: 'new apk '.repeat(40000) },
  { platform: 'ios', version: '1.3.0', build: 9, file: 'ios/hearth-1.3.0-9.ipa', body: 'ipa '.repeat(90000) },
  { platform: 'android', version: '1.2.0', build: 8, file: 'android/hearth-1.2.0-8.apk', body: 'old apk '.repeat(30000) },
]

// Written as the release script does: the builds, then the index by a
// rename. Every project writes the same bytes, so parallel runs agree.
test.beforeAll(() => {
  const releases = builds.map((b, i) => {
    mkdirSync(join(dir, b.platform), { recursive: true })
    writeFileSync(join(dir, b.file), b.body)
    return {
      ...(b.app ? { app: b.app } : {}),
      platform: b.platform, version: b.version, build: b.build, commit: ['8c0d2e5', '4f2a9c1', '4f2a9c1', '1b7e3d0'][i],
      date: ['2026-12-03T12:00:00Z', '2026-11-29T12:00:00Z', '2026-11-29T12:05:00Z', '2026-11-20T09:30:00Z'][i], file: b.file,
      sha256: createHash('sha256').update(b.body).digest('hex'), size: Buffer.byteLength(b.body),
      signer: 'AA:BB', bundleId: b.bundleId ?? 'com.maintainer.hearth',
    }
  })
  const tmp = join(dir, `.index.${process.pid}.tmp`)
  writeFileSync(tmp, JSON.stringify({ schema: 1, releases }))
  renameSync(tmp, join(dir, 'index.json'))
})

test('an admin gets the apps', async ({ page }, info) => {
  await watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/apps')
  await expect(page.getByRole('heading', { name: 'Get the apps', level: 1 })).toBeVisible()
  // Both apps have builds, so each is named; Talk's never mixes into Hearth's.
  await expect(page.getByRole('heading', { name: 'Hearth Talk', level: 2 })).toBeVisible()
  const android = page.getByRole('region', { name: 'Hearth Android', exact: true })
  const ios = page.getByRole('region', { name: 'Hearth iOS', exact: true })
  const talk = page.getByRole('region', { name: 'Hearth Talk Android', exact: true })
  await expect(android.getByRole('list', { name: 'Hearth Android latest' })).toContainText('1.3.0 (9)')
  await expect(android.getByRole('list', { name: 'Hearth Android older versions' })).toContainText('1.2.0 (8)')
  await expect(android.getByRole('list', { name: 'Hearth Android latest' })).toContainText('4f2a9c1')
  await expect(ios.getByRole('list', { name: 'Hearth iOS latest' })).toContainText('1.3.0 (9)')
  await expect(ios.getByRole('list', { name: 'Hearth iOS older versions' })).toHaveCount(0)
  await expect(talk.getByRole('list', { name: 'Hearth Talk Android latest' })).toContainText('0.1.0 (1)')
  await expect(page.getByRole('region', { name: 'Hearth Talk iOS', exact: true })).toHaveCount(0)
  await shot(page, info, 'app-releases')
  // The phone rules, as the mobile audit holds every screen to them.
  if (isPhone(info)) expect(await audit(page, info, 'admin-apps')).toEqual([])

  // The download is the build itself, with Android's type.
  const href = await android.getByRole('list', { name: 'Hearth Android latest' }).getByRole('link', { name: 'Download' }).getAttribute('href')
  expect(href).toBe('/api/v1/apps/native/release-files/android%2Fhearth-1.3.0-9.apk')
  const res = await page.request.get(href!)
  expect(res.status()).toBe(200)
  expect(res.headers()['content-type']).toBe('application/vnd.android.package-archive')
  expect((await res.body()).length).toBe(Buffer.byteLength(builds[1].body))

  // The test server is on http, where iOS refuses installs.
  await ios.getByRole('button', { name: 'Install' }).click()
  await expect(page.getByText('Installs need Hearth on https')).toBeVisible()
  await shot(page, info, 'app-releases-install-refused')
})
