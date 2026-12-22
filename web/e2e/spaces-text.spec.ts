// Open real library text directly, including an approved historical
// revision in a library that is not mounted in Files.
import { readFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test('Spaces opens text as literal text through the selected grant and keeps Download and Details', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'txt')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Text ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = await o.call('POST', `/spaces/${space.id}/libraries`, { title: 'Reports', showInFiles: false })
  const base = `/spaces/${space.id}/libraries/${lib.id}`
  const name = 'R&D + 50%.TXT'
  const literal = 'Résumé ✓\n<strong>Text, not a heading</strong>\n' + 'field'.repeat(80)
  const bytes = Buffer.from('\uFEFF' + literal.replaceAll('\n', '\r\n'))
  const file = await o.call('PUT', base + '/content?path=' + encodeURIComponent('/' + name), bytes)
  expect(file.reviewEtag).toBeTruthy()
  await o.call('PUT', base + '/content?path=/binary.txt', Buffer.from([1, 0, 3]))
  await o.dispose()

  const policy = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  const reads: URL[] = []
  page.on('request', (req) => {
    const url = new URL(req.url())
    if (url.pathname === '/api/v1' + base + '/content' || url.pathname === '/api/v1/files/content') reads.push(url)
  })
  await page.goto(`/spaces/${space.slug}/libraries/${lib.id}`)
  const grid = page.getByRole('grid', { name: 'Files' })
  await grid.getByRole('button', { name }).click()
  const dialog = page.getByRole('dialog', { name })
  const text = dialog.locator('.viewer-text')
  await expect(text).toBeVisible()
  expect(await text.textContent()).toBe(literal)
  await expect(text.locator('strong')).toHaveCount(0)
  expect(await text.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  expect(reads).toHaveLength(1)
  expect(reads[0].searchParams.get('expectedFileId')).toBe(String(file.id))
  const saved = page.waitForEvent('download')
  await dialog.getByRole('button', { name: 'Download' }).click()
  expect((await readFile((await (await saved).path())!)).equals(bytes)).toBe(true)
  await shot(page, info, 'spaces-text-reader')
  await dialog.getByRole('button', { name: 'Details' }).click()
  await expect(dialog).toBeHidden()
  await page.getByRole('complementary', { name: 'File details' }).getByRole('button', { name: 'Close details' }).click()

  // Text that is not UTF-8 is shown, never edited.
  await grid.getByRole('button', { name: 'binary.txt' }).click()
  const binary = page.getByRole('dialog', { name: 'binary.txt' })
  await expect(binary.getByRole('button', { name: 'Close' })).toBeVisible()
  await binary.getByRole('button', { name: 'Close' }).click()
  await expect(binary).toBeHidden()
  expect(policy).toEqual([])
})

test('a reader opens the approved text from a deep link while a replacement awaits review', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'txto')
  const member = unique(info, 'txtm')
  const reader = unique(info, 'txtr')
  await makeUser(baseURL!, owner)
  const editor = await makeUser(baseURL!, member)
  const guest = await makeUser(baseURL!, reader)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Text review ') })
  await o.call('PUT', `/teams/${team.team.id}/members/${editor.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const perms = await o.call('GET', `/spaces/${space.id}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `/spaces/${space.id}/permissions`, {
    object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: guest.id, level: 'read' }],
  })
  const lib = await o.call('POST', `/spaces/${space.id}/libraries`, { title: 'Policies', showInFiles: false, contentApproval: true })
  const target = `/spaces/${space.id}/libraries/${lib.id}/content?path=/terms.txt`
  const first = await o.call('PUT', target, Buffer.from('Published terms'))
  await o.dispose()
  const m = await api(baseURL!, member, password)
  const next = await m.call('PUT', target, Buffer.from('Confidential draft'))
  await m.dispose()
  expect(next.id).toBe(first.id)
  expect(next.approval).toBe('pending')

  await signIn(page, reader, password)
  await signedIn(page)
  const url = `/spaces/${space.slug}/libraries/${lib.id}`
  await page.goto(url + '?file=terms.txt&expectedFileId=' + first.id)
  const dialog = page.getByRole('dialog', { name: 'terms.txt' })
  await expect(dialog.locator('.viewer-text')).toHaveText('Published terms')
  await expect(dialog).not.toContainText('Confidential draft')
  await expect(dialog.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  const saved = page.waitForEvent('download')
  await dialog.getByRole('button', { name: 'Download' }).click()
  expect(await readFile((await (await saved).path())!, 'utf8')).toBe('Published terms')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(page).toHaveURL(url)
})
