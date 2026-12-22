// A reviewer who follows a link may have no row to click in this view.
// Details must reopen the selected revision through the same library.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

for (const access of ['owner', 'reader']) test(`Spaces reopens a filtered-out document from Details for the ${access} and refuses stale content`, async ({ page, baseURL }, info) => {
  const owner = unique(info, 'reopen')
  const viewer = access === 'reader' ? unique(info, 'reader') : owner
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Review ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const root = `/spaces/${space.id}`
  if (access === 'reader') {
    const guest = await makeUser(baseURL!, viewer)
    const perms = await o.call('GET', root + '/permissions?kind=space&object=' + space.id)
    await o.call('PUT', root + '/permissions', {
      object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: guest.id, level: 'read' }],
    })
  }
  const lib = await o.call('POST', root + '/libraries', { title: 'Review', showInFiles: false })
  const base = root + '/libraries/' + lib.id
  const file = await o.call('PUT', base + '/content?path=/report.txt', Buffer.from('Selected report'))
  await o.call('PUT', base + '/content?path=/archive.bin', Buffer.from([0, 1, 2]))
  await o.call('POST', root + '/views', {
    libraryId: lib.id, title: 'Archive', columns: ['name'], isDefault: true,
    filters: [{ column: 'name', op: 'eq', value: 'archive.bin' }],
  })

  const policy = watchPolicy(page)
  await signIn(page, viewer, password)
  await signedIn(page)
  let lookups = 0
  page.on('request', (request) => {
    const url = new URL(request.url())
    if (url.pathname === '/api/v1' + base || url.pathname === '/api/v1' + base + '/doc') lookups++
  })
  const url = `/spaces/${space.slug}/libraries/${lib.id}`
  await page.goto(url + '?file=report.txt&expectedFileId=' + file.id)
  const dialog = page.getByRole('dialog', { name: 'report.txt' })
  const text = dialog.locator('.viewer-text')
  const details = page.getByRole('complementary', { name: 'File details' })
  const reopen = details.getByRole('button', { name: 'Open', exact: true })
  const grid = page.getByRole('grid', { name: 'Files' })
  await expect(text).toHaveText('Selected report')
  const initial = lookups
  await dialog.getByRole('button', { name: 'Details' }).click()
  await expect(reopen).toBeVisible()
  await expect(grid.getByRole('button', { name: 'report.txt' })).toHaveCount(0)
  await expect(details.getByRole('button', { name: 'Check out' })).toHaveCount(access === 'reader' ? 0 : 1)
  await shotThemes(page, info, 'spaces-reopen-' + access)
  await reopen.click()
  await expect(text).toHaveText('Selected report')
  await expect(details).toBeHidden()
  expect(lookups).toBe(initial)

  await dialog.getByRole('button', { name: 'Details' }).click()
  await expect(reopen).toBeVisible()
  // Editors bind both file and revision. A read grant gets no editor
  // revision token, but a different file at that path must still fail.
  if (access === 'reader') await o.call('POST', base + '/move', { from: '/report.txt', to: '/original.txt' })
  const next = await o.call('PUT', base + '/content?path=/report.txt', Buffer.from('Replacement'))
  if (access === 'reader') expect(next.id).not.toBe(file.id)
  else {
    expect(next.id).toBe(file.id)
    expect(next.reviewEtag).not.toBe(file.reviewEtag)
  }
  await o.dispose()
  await reopen.click()
  // The file chosen, not what now has its name: the reader's was moved and
  // opens as it was, the owner's was edited and opens at its new version.
  const now = page.getByRole('dialog', { name: access === 'reader' ? 'original.txt' : 'report.txt' })
  await expect(now.locator('.viewer-text')).toHaveText(access === 'reader' ? 'Selected report' : 'Replacement')
  await now.getByRole('button', { name: 'Close' }).click()
  await expect(now).toBeHidden()
  await expect(page).toHaveURL(url)
  // A link that names the revision opens that one or none.
  if (access === 'owner') {
    await page.goto(url + `?file=report.txt&expectedFileId=${file.id}&expectedEtag=${file.reviewEtag}`)
    await expect(page.getByText(/Document unavailable|The document changed/)).toBeVisible()
    await expect(text).toHaveCount(0)
  }
  await grid.getByRole('button', { name: 'archive.bin' }).click()
  await expect(details.getByRole('link', { name: 'Download' })).toBeVisible()
  await expect(reopen).toHaveCount(0)
  expect(policy).toEqual([])
})
