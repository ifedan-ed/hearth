// Settings, Backups: a person adds a backup of one folder to their own
// WebDAV storage, encrypted to their age key (the one warning confirmed),
// checks it, backs up now and finds the .age copies at the target. Needs
// a throwaway WebDAV server (TEST_WEBDAV_URL, as scripts/test-external.sh
// and scripts/test-backup.sh start); skipped without one.
import { expect, request, test } from '@playwright/test'
import { gotoSettings, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const recipient = 'age1hwfzm3umrql9esw34r3hzmngsdekw8wz7l8ar5jhgf6cdyk3vpmqlfrxqs'

test('a person backs up a folder to their own WebDAV, encrypted', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const dav = process.env.TEST_WEBDAV_URL
  test.skip(!dav, 'no WebDAV test server (TEST_WEBDAV_URL)')
  const auth = 'Basic ' + Buffer.from(`${process.env.TEST_WEBDAV_USER}:${process.env.TEST_WEBDAV_PASSWORD}`).toString('base64')
  const who = unique(info, 'pb')
  const folder = `${dav}/${who}`
  const davCtx = await request.newContext({ extraHTTPHeaders: { Authorization: auth } })
  expect((await davCtx.fetch(folder, { method: 'MKCOL' })).status()).toBeLessThan(300)
  await makeUser(baseURL!, who)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: who, password } })).json()).csrf as string
  await ctx.post('/api/v1/files/folder', { data: { path: '/Docs' }, headers: { 'X-CSRF-Token': csrf } })
  await ctx.put(`/api/v1/files/content?path=${encodeURIComponent('/Docs/plan.md')}`, { data: '# The plan', headers: { 'X-CSRF-Token': csrf } })
  await ctx.put(`/api/v1/files/content?path=${encodeURIComponent('/elsewhere.txt')}`, { data: 'not chosen', headers: { 'X-CSRF-Token': csrf } })
  await ctx.dispose()

  await signIn(page, who, password)
  await signedIn(page)
  await gotoSettings(page, 'Backups')
  await expect(page.getByText('No backups')).toBeVisible()
  await shot(page, info, 'personal-backups-1-empty')
  await page.getByRole('button', { name: 'Add backup' }).click()
  const d = page.getByRole('dialog', { name: 'Add backup' })
  await d.getByLabel('Name').fill('My WebDAV')
  await d.getByLabel('Kind').selectOption('webdav')
  await d.getByLabel('Address').fill(folder)
  await d.getByLabel('Username').fill(process.env.TEST_WEBDAV_USER!)
  await d.getByLabel('Password').fill(process.env.TEST_WEBDAV_PASSWORD!)
  await d.getByLabel('Folders').fill('/Docs')
  await d.getByRole('button', { name: 'Add', exact: true }).click()
  await d.getByLabel('Encrypt to age public key').fill(recipient)
  await shot(page, info, 'personal-backups-2-form')
  await d.getByRole('button', { name: 'Save' }).click()
  // The one warning about the key, confirmed.
  await page.getByRole('dialog', { name: 'Encrypt' }).getByRole('button', { name: 'Encrypt' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  const card = page.getByRole('region', { name: 'My WebDAV' })
  await card.getByRole('button', { name: 'Check' }).click()
  await expect(card.getByText('Working')).toBeVisible({ timeout: 30_000 })
  await card.getByRole('button', { name: 'Back up now' }).click()
  await expect(card.getByText('Done')).toBeVisible({ timeout: 60_000 })
  await expect(card.getByText(/1 written/)).toBeVisible()
  await shot(page, info, 'personal-backups-3-done')

  // At the target: the chosen folder's file, encrypted; nothing else.
  const got = await davCtx.get(`${folder}/Docs/plan.md.age`)
  expect(got.status()).toBe(200)
  expect((await got.body()).subarray(0, 21).toString()).toBe('age-encryption.org/v1')
  expect((await davCtx.get(`${folder}/elsewhere.txt`)).status()).toBe(404)
  await davCtx.dispose()
})
