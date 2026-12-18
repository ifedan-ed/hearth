// A space's document library in the browser: upload, folders, a column and
// its values, a view, check-out seen by another member, check-in, versions,
// content approval hiding a member's file from a reader until the owner
// approves it, and a hold refusing deletion.
import { expect, test, type Page } from '@playwright/test'
import { makePdf } from './pdfgen'
import { api, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

async function open(page: Page, url: string) {
  await page.goto(url)
  await expect(page.getByRole('grid', { name: 'Files' }).or(page.getByText('No files'))).toBeVisible()
}

test('a library PDF opens in place and keeps Details and Download separate', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'view')
  await makeUser(baseURL!, owner)
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Read ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  await o.dispose()
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, `/spaces/${space.slug}/libraries/${lib}`)
  const name = 'R&D + 50%.PDF'
  const buffer = makePdf(['First', 'Second'].map((line) => ({ w: 360, h: 420, lines: [line] })))
  await page.getByLabel('Files to upload').setInputFiles({ name, mimeType: 'application/pdf', buffer })
  await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name }).click()
  const dialog = page.getByRole('dialog', { name })
  const second = dialog.locator('canvas[data-page="2"]')
  await second.scrollIntoViewIfNeeded()
  await expect(second).not.toHaveAttribute('width', '612')
  await expect(dialog.getByRole('link', { name: 'Download' })).toHaveAttribute('href', /download=1/)
  await dialog.getByRole('button', { name: 'Details' }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('button', { name: 'Check out', exact: true })).toBeVisible()
})

test('a space library: columns, views, check-out, versions, approval, holds', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(120_000)
  const owner = unique(info, 'lo')
  const member = unique(info, 'lm')
  const reader = unique(info, 'lr')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const m = await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  const r = await makeUser(baseURL!, reader, { displayName: 'Rita Reader' })

  // A team (so its space and Documents library exist), the member in it,
  // the reader given read on the space.
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Docs ') })
  await o.call('PUT', `/teams/${team.team.id}/members/${m.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const perms = await o.call('GET', `/spaces/${space.id}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `/spaces/${space.id}/permissions`, { object: { kind: 'space', id: space.id }, grants: [...perms.grants, { kind: 'user', id: r.id, level: 'read' }] })
  const lib = (await o.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id
  await o.dispose()
  const url = `/spaces/${space.slug}/libraries/${lib}`

  const policy = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  await open(page, url)
  await shot(page, info, 'spaces-library-empty')

  // Upload two files and make a folder.
  await page.getByLabel('Files to upload').setInputFiles(['e2e/fixtures/notes.txt', 'e2e/fixtures/photo.png'])
  const files = page.getByRole('grid', { name: 'Files' })
  await expect(files.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeVisible()
  await page.getByRole('button', { name: 'New folder' }).click()
  const nf = page.getByRole('dialog', { name: 'New folder' })
  await nf.getByLabel('Name').fill('Reports')
  await nf.getByRole('button', { name: 'Create' }).click()
  await files.getByRole('button', { name: 'Reports' }).click()
  const crumbs = page.getByRole('navigation', { name: 'Folder' })
  await expect(crumbs.getByRole('button', { name: 'Reports' })).toBeVisible()
  await expect(page.getByText('No files')).toBeVisible()
  await shot(page, info, 'spaces-library-folder')
  await crumbs.getByRole('button', { name: 'Documents' }).click()
  await expect(files.getByRole('button', { name: 'Reports' })).toBeVisible()

  // A Choice column, and its value on a file.
  await page.getByRole('button', { name: 'Add column' }).click()
  const cd = page.getByRole('dialog', { name: 'Add column' })
  await cd.getByLabel('Name').fill('Status')
  await cd.getByLabel('Type').selectOption('choice')
  await cd.getByLabel('Choices, one per line').fill('Draft\nFinal')
  await shot(page, info, 'spaces-library-add-column')
  await cd.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(cd).toBeHidden()
  await files.getByRole('button', { name: 'notes.txt' }).click()
  const side = page.getByRole('complementary', { name: 'File details' })
  await side.getByLabel('Status').selectOption('Final')
  await side.getByRole('button', { name: 'Save properties' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  // On a phone the table shows names only.
  if (info.project.name === 'desktop') await expect(files.getByRole('gridcell', { name: 'Final' })).toBeVisible()
  await shot(page, info, 'spaces-library-details')
  await side.getByRole('button', { name: 'Close details' }).click()

  // A view of the final files.
  await page.getByRole('button', { name: 'Create view' }).click()
  const vd = page.getByRole('dialog', { name: 'Create view' })
  await vd.getByLabel('View name').fill('Final')
  await vd.getByRole('button', { name: 'Add a condition' }).click()
  await vd.getByLabel('Column').selectOption('status')
  await vd.getByLabel('Value').fill('Final')
  await shot(page, info, 'spaces-library-view-dialog')
  await vd.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('combobox', { name: 'View', exact: true })).toHaveValue(/\d+/)
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeHidden()
  await expect(files.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await shot(page, info, 'spaces-library-view')
  await page.getByRole('combobox', { name: 'View', exact: true }).selectOption({ label: 'All documents' })
  await expect(files.getByRole('button', { name: 'photo.png' })).toBeVisible()

  // Check out: the member sees who has it and cannot upload over it.
  await files.getByRole('button', { name: 'notes.txt' }).click()
  await side.getByRole('button', { name: 'Check out' }).click()
  await expect(files.getByRole('img', { name: 'Checked out by Olive Owner' })).toBeVisible()
  const mctx = await browser.newContext()
  const mp = await mctx.newPage()
  await signIn(mp, member, password)
  await signedIn(mp)
  await open(mp, url)
  await expect(mp.getByRole('img', { name: 'Checked out by Olive Owner' })).toBeVisible()
  await mp.getByLabel('Files to upload').setInputFiles('e2e/fixtures/notes.txt')
  await expect(mp.getByText('Someone else has this file checked out')).toBeVisible()
  await shot(mp, info, 'spaces-library-checked-out')

  // Check in with a comment; a new upload makes a version; restore it.
  await side.getByRole('button', { name: 'Check in' }).click()
  const ci = page.getByRole('dialog', { name: 'Check in' })
  await ci.getByLabel('Comment').fill('Edited')
  await ci.getByRole('button', { name: 'Check in' }).click()
  await expect(side.getByText('Check-in comment: Edited')).toBeVisible()
  await page.getByLabel('Files to upload').setInputFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('second version') })
  await expect(page.getByText('notes.txt uploaded')).toBeVisible()
  await side.getByRole('tab', { name: 'Versions' }).click()
  const versions = side.getByRole('list', { name: 'Versions' })
  await expect(versions.getByRole('listitem')).not.toHaveCount(0)
  await shot(page, info, 'spaces-library-versions')
  await versions.getByRole('button', { name: /^Restore version/ }).first().click()
  await expect(page.getByText('Version restored')).toBeVisible()
  await side.getByRole('button', { name: 'Close details' }).click()

  // Content approval: a member's upload waits; the reader does not see it.
  await page.getByRole('button', { name: 'Library settings' }).click()
  const ls = page.getByRole('dialog', { name: 'Library settings' })
  await ls.getByLabel('Content approval').check()
  await shot(page, info, 'spaces-library-settings')
  await ls.getByRole('button', { name: 'Save' }).click()
  await expect(ls).toBeHidden()
  await mp.reload()
  await mp.getByLabel('Files to upload').setInputFiles({ name: 'member.txt', mimeType: 'text/plain', buffer: Buffer.from('from milo') })
  await expect(mp.getByRole('grid', { name: 'Files' }).getByText('Pending')).toBeVisible()
  await mctx.close()
  const rctx = await browser.newContext()
  const rp = await rctx.newPage()
  await signIn(rp, reader, password)
  await signedIn(rp)
  await open(rp, url)
  await expect(rp.getByRole('button', { name: 'notes.txt' })).toBeVisible()
  await expect(rp.getByRole('button', { name: 'member.txt' })).toBeHidden()
  await expect(rp.getByRole('button', { name: 'Upload' })).toBeHidden()
  await shot(rp, info, 'spaces-library-reader')
  await page.reload()
  await files.getByRole('button', { name: 'member.txt' }).click()
  await side.getByRole('button', { name: 'Approve' }).click()
  await expect(page.getByText('Approved', { exact: true })).toBeVisible()
  await side.getByRole('button', { name: 'Close details' }).click()
  await rp.reload()
  await expect(rp.getByRole('button', { name: 'member.txt' })).toBeVisible()
  await rctx.close()

  // A hold keeps a file from deletion.
  await files.getByRole('button', { name: 'photo.png' }).click()
  await side.getByRole('button', { name: 'Hold', exact: true }).click()
  await expect(files.getByRole('img', { name: 'On hold' })).toBeVisible()
  await side.getByRole('button', { name: 'Delete' }).click()
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(side.getByText('This is on hold and cannot be deleted or moved')).toBeVisible()
  await shot(page, info, 'spaces-library-held')
  expect(policy).toEqual([])
})
