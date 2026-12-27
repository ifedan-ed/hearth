// A guest and the PDFs shared with them (Maintainer, 2026-12-27: can guests
// edit and sign them?). The guest is one with an address, signed in with
// the code mailed to it. A PDF shared Can edit: filled in and saved, then
// signed, both into the file, as they cannot add beside it; the owner has
// the change, the signature and the earlier versions. A folder shared Can
// edit: copies next to the PDF. Can view: read only. Needs the PDF engine
// and the throwaway mail server (MAIL_TEST_DOVECOT=1); skipped without the
// mail. Pictures go to screenshots/guest-pdf.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { EDIT, EDIT_FOLDER, lease, nameField, people, pressSign, startSigning, VIEW, wide } from './guest-pdf'
import { adminPassword, api, openDetails, password, section, signedIn, signIn, unique, watchPolicy } from './helpers'
import { mailOn } from './mailbox'
import { open, tool } from './pdfpage'

test.setTimeout(180_000)
test.skip(!mailOn, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

const look = (page: Page, info: TestInfo, name: string) => page.screenshot({ path: `screenshots/guest-pdf/${info.project.name}-${name}.png` })

test('one PDF a guest may edit: saved and signed into the file', async ({ page, baseURL, browser }, info) => {
  const { name, owner, guest, enter } = await people(page, info, baseURL!)
  const id = await lease(owner, '/')
  await owner.json('POST', '/shares', { path: '/Lease.pdf', type: 'user', withId: guest.id, permissions: EDIT })
  const original = await owner.raw('/Lease.pdf')
  // The newest earlier version (older ones made within seconds are thinned).
  const before = async () => {
    const { versions } = await owner.json('GET', `/files/versions?path=${encodeURIComponent('/Lease.pdf')}`) as { versions: { id: number }[] }
    return owner.get(`/files/versions/${versions[0].id}/content?path=${encodeURIComponent('/Lease.pdf')}`)
  }
  await enter()
  await page.goto('/files')
  await expect(page.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: 'Lease.pdf' })).toContainText('Can edit')

  await open(page, id)
  await nameField(page).fill('Ada Example')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  await look(page, info, '1-one-file-saved')
  const fields = (await owner.json('GET', `/pdf/${id}/fields`)).fields as { name: string; value: string }[]
  expect(fields.find((f) => f.name === 'Name')?.value, 'the owner has what the guest typed').toBe('Ada Example')
  expect((await before()).equals(original), 'the version before the guest').toBe(true)
  const filled = await owner.raw('/Lease.pdf')

  // What would make a new file is not offered: there is nowhere for it.
  const none = async (names: string[]) => { for (const name of names) await expect(page.getByRole('button', { name, exact: true }), name).toHaveCount(0) }
  await tool(page, 'More tools')
  await expect(page.getByRole('button', { name: 'Watermark', exact: true })).toBeVisible()
  await none(['Export', 'Pages to pictures', 'Print layout', 'Password'])
  await tool(page, 'Pages')
  await expect(page.getByRole('button', { name: 'Blank page', exact: true })).toBeVisible()
  await none(['Copy to new PDF', 'Split…', 'Save options', 'Save as a copy', 'Redact'])
  await tool(page, 'Pages')

  const steps = await startSigning(page)
  // No file can be added beside it: no choice of a copy is shown.
  await expect(steps.getByRole('checkbox', { name: /Save as a copy/ })).toHaveCount(0)
  await look(page, info, '2-one-file-sign')
  const out = await pressSign(page)
  expect(out.fileId, 'signed into the file').toBe(id)
  await expect(page).toHaveURL(new RegExp(`/pdf/${id}$`))

  // The owner: the signed file, and the one before the signature.
  expect((await owner.raw('/Lease.pdf')).equals(filled)).toBe(false)
  expect((await before()).equals(filled), 'the version before the signature').toBe(true)
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const own = await ctx.newPage()
  await signIn(own, name, password)
  await signedIn(own)
  await open(own, id)
  await expect(nameField(own)).toHaveValue('Ada Example', { timeout: 30_000 })
  await own.goto('/files')
  const list = await section(await openDetails(own, 'Lease.pdf'), 'Versions')
  await expect(list).toBeVisible()
  await look(own, info, '3-one-file-owner')
  await ctx.close()
})

test('a folder a guest may edit: signed and saved as copies next to it', async ({ page, baseURL }, info) => {
  const { owner, guest, enter } = await people(page, info, baseURL!)
  await owner.json('POST', '/files/folder', { path: '/Letting' })
  const id = await lease(owner, '/Letting')
  await owner.json('POST', '/shares', { path: '/Letting', type: 'user', withId: guest.id, permissions: EDIT_FOLDER })
  const original = await owner.raw('/Letting/Lease.pdf')
  await enter()

  await open(page, id)
  const steps = await startSigning(page)
  await expect(steps.getByRole('checkbox', { name: 'Save as a copy' })).toBeChecked()
  await steps.getByRole('checkbox', { name: 'Save as a copy' }).scrollIntoViewIfNeeded()
  await look(page, info, '4-folder-sign')
  const signed = await pressSign(page)
  expect(signed.path).toMatch(/\/Lease \(signed\)\.pdf$/)
  await expect(page).toHaveURL(new RegExp(`/pdf/${signed.fileId}$`))

  await open(page, id)
  await nameField(page).fill('Ada Example')
  if (wide(page)) {
    await page.getByRole('button', { name: 'Save options' }).click()
    await page.getByRole('menuitem', { name: 'Save as a copy' }).click()
  } else await tool(page, 'Save as a copy')
  await expect(page.getByText('Saved as Lease (copy).pdf', { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(nameField(page)).toHaveValue('Ada Example', { timeout: 30_000 })
  await look(page, info, '5-folder-copy')

  // The owner has both next to the original, which is as it was.
  expect((await owner.raw('/Letting/Lease.pdf')).equals(original)).toBe(true)
  const copy = await owner.json('GET', `/files/stat?path=${encodeURIComponent('/Letting/Lease (copy).pdf')}`)
  const fields = (await owner.json('GET', `/pdf/${copy.id}/fields`)).fields as { name: string; value: string }[]
  expect(fields.find((f) => f.name === 'Name')?.value).toBe('Ada Example')
  await owner.json('GET', `/files/stat?path=${encodeURIComponent('/Letting/Lease (signed).pdf')}`)
})

test('a PDF a guest may view: nothing offered that cannot work', async ({ page, baseURL }, info) => {
  const { owner, guest, enter } = await people(page, info, baseURL!)
  const id = await lease(owner, '/')
  await owner.json('POST', '/shares', { path: '/Lease.pdf', type: 'user', withId: guest.id, permissions: VIEW })
  await enter()
  await open(page, id)
  const none = async (names: (string | RegExp)[]) => {
    for (const name of names) for (const role of ['button', 'link'] as const) await expect(page.getByRole(role, { name, exact: true }), String(name)).toHaveCount(0)
  }
  const changes = ['Save', 'Save options', 'Save as a copy', 'Sign', 'Fill & Sign', 'Redact', 'Edit text and pictures', 'Prepare form', 'Request signatures']
  await none(changes)
  if (!wide(page)) {
    await page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'More', exact: true }).click()
    await expect(page.getByRole('group', { name: 'More' }).getByRole('button', { name: 'Search', exact: true })).toBeVisible()
    await none(changes)
    await look(page, info, '6-view-more')
    await page.keyboard.press('Escape')
  }
  await tool(page, 'More tools')
  await expect(page.getByRole('button', { name: 'Compare', exact: true })).toBeVisible()
  await none(['Password', 'Export', 'Pages to pictures', 'Print layout', 'Watermark', 'Make smaller', 'Repair'])
  await look(page, info, '7-view-tools')

  // The signing page by its address: it says so, and Sign is off.
  await page.goto(`/pdf/signing/sign?file=${id}`)
  await expect(page.getByText('Read only', { exact: true }).filter({ visible: true }).first()).toBeVisible({ timeout: 30_000 })
  await expect(page.getByRole('button', { name: 'Sign', exact: true })).toBeDisabled()
  await expect(page.getByRole('checkbox', { name: /Save as a copy/ })).toHaveCount(0)

  // Signing's own pages: no certificate from Hearth, and nothing to send.
  await page.goto('/pdf/signing/certificates')
  await expect(page.getByRole('heading', { name: 'Your own certificate' })).toBeVisible({ timeout: 30_000 })
  await none(['Get a certificate'])
  if (!wide(page)) await page.getByRole('button', { name: 'Open navigation' }).first().click()
  await expect(page.getByRole('link', { name: 'Verify', exact: true })).toBeVisible()
  await none(['Sent', 'Request signatures'])
})

test('owner and guest save the same PDF: the later one is told, and keeps it in a copy', async ({ page, baseURL, browser }, info) => {
  const { name, owner, guest, enter } = await people(page, info, baseURL!)
  await owner.json('POST', '/files/folder', { path: '/Letting' })
  const id = await lease(owner, '/Letting')
  const value = async (path: string) => {
    const { id } = await owner.json('GET', `/files/stat?path=${encodeURIComponent(path)}`)
    return ((await owner.json('GET', `/pdf/${id}/fields`)).fields as { name: string; value: string }[]).find((f) => f.name === 'Name')?.value
  }
  await owner.json('POST', '/shares', { path: '/Letting', type: 'user', withId: guest.id, permissions: EDIT_FOLDER })
  await enter()
  const ctx = await browser.newContext({ ...info.project.use, baseURL })
  const own = await ctx.newPage()
  await signIn(own, name, password)
  await signedIn(own)
  await open(own, id)
  await open(page, id)
  await nameField(page).fill('From the guest')
  await nameField(own).fill('From the owner')
  await own.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(own.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('alert').filter({ hasText: 'This PDF was changed since you opened it. Your changes are not saved. Save as a copy keeps them.' })).toBeVisible({ timeout: 30_000 })
  await look(page, info, '8-changed-since')
  await expect(nameField(page)).toHaveValue('From the guest')
  expect(await value('/Letting/Lease.pdf')).toBe('From the owner')
  if (wide(page)) {
    await page.getByRole('button', { name: 'Save options' }).click()
    await page.getByRole('menuitem', { name: 'Save as a copy' }).click()
  } else await tool(page, 'Save as a copy')
  await expect(page.getByText('Saved as Lease (copy).pdf', { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(page.getByRole('alert').filter({ hasText: 'changed since' })).toHaveCount(0)
  expect(await value('/Letting/Lease (copy).pdf')).toBe('From the guest')
  expect(await value('/Letting/Lease.pdf')).toBe('From the owner')
  await ctx.close()
})

test('the share taken back while a guest is typing: told so, nothing saved', async ({ page, baseURL }, info) => {
  const { owner, guest, enter } = await people(page, info, baseURL!)
  const id = await lease(owner, '/')
  const before = await owner.raw('/Lease.pdf')
  const share = await owner.json('POST', '/shares', { path: '/Lease.pdf', type: 'user', withId: guest.id, permissions: EDIT })
  await enter()
  const save = page.getByRole('button', { name: 'Save', exact: true })
  const told = async (words: string, shot: string) => {
    await save.click()
    await expect(page.getByRole('alert').filter({ hasText: words })).toBeVisible({ timeout: 30_000 })
    await expect(nameField(page)).toHaveValue('Too late')
    await look(page, info, shot)
    expect((await owner.raw('/Lease.pdf')).equals(before)).toBe(true)
  }
  await open(page, id)
  await nameField(page).fill('Too late')
  await owner.json('PATCH', `/shares/${share.id}`, { permissions: VIEW })
  await told('You can only read this file. Your changes are not saved.', '9-now-view')
  await owner.json('DELETE', `/shares/${share.id}`)
  await told('You no longer have access to this PDF. Your changes are not saved.', '10-withdrawn')
})

test('the PDF start page: making and uploading only for a guest who may add somewhere', async ({ page, baseURL }, info) => {
  const { owner, guest, enter } = await people(page, info, baseURL!)
  await lease(owner, '/')
  await owner.json('POST', '/shares', { path: '/Lease.pdf', type: 'user', withId: guest.id, permissions: EDIT })
  await owner.json('POST', '/files/folder', { path: '/Letting' })
  const share = await owner.json('POST', '/shares', { path: '/Letting', type: 'user', withId: guest.id, permissions: VIEW })
  await enter()
  const start = async (at = '/pdf') => {
    // The rights are known once the top of their files is listed.
    const listed = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/v1/files/list')
    await page.goto(at)
    await listed
    await expect(page.getByRole('button', { name: 'Open a PDF' })).toBeVisible({ timeout: 30_000 })
    await expect(page.getByRole('link', { name: /Lease\.pdf/ }).first()).toBeVisible({ timeout: 30_000 })
  }
  const newPDF = page.getByRole('button', { name: 'New PDF', exact: true }).filter({ visible: true })
  const upload = page.getByRole('button', { name: 'Upload', exact: true })
  const navigation = async () => {
    if (!wide(page)) await page.getByRole('button', { name: 'Open navigation' }).first().click()
    await expect(page.getByRole('link', { name: 'Recent', exact: true })).toBeVisible()
  }
  const merge = page.getByRole('link', { name: 'Merge', exact: true })
  const convert = page.getByRole('link', { name: 'Convert to PDF', exact: true })

  // One PDF they may edit, and a folder they may view.
  await start()
  await expect(newPDF).toHaveCount(0)
  await expect(upload).toHaveCount(0)
  await look(page, info, '11-start-nowhere')
  await navigation()
  for (const it of [newPDF, merge, convert]) await expect(it).toHaveCount(0)
  for (const t of ['new', 'merge', 'convert']) {
    await start(`/pdf?tool=${t}`)
    await expect(page.getByRole('dialog')).toHaveCount(0)
  }

  // The folder Can edit: they are there, and an upload asks which folder.
  await owner.json('PATCH', `/shares/${share.id}`, { permissions: EDIT_FOLDER })
  await start()
  await expect(newPDF).toBeVisible()
  await look(page, info, '12-start-folder')
  await page.locator('input[type=file][accept*=pdf]').setInputFiles({ name: 'Mine.pdf', mimeType: 'application/pdf', buffer: await owner.raw('/Lease.pdf') })
  const to = page.getByRole('dialog', { name: 'Upload to' })
  await to.getByRole('button', { name: 'Letting' }).click()
  await to.getByRole('button', { name: 'Upload', exact: true }).click()
  await expect.poll(() => owner.json('GET', `/files/stat?path=${encodeURIComponent('/Letting/Mine.pdf')}`).then(() => true, () => false), { timeout: 30_000 }).toBe(true)
  await navigation()
  await expect(merge).toBeVisible()

  // Only a space they may add to.
  await owner.json('DELETE', `/shares/${share.id}`)
  const { team } = await owner.json('POST', '/teams', { name: unique(info, 'Crew ') })
  await owner.json('PUT', `/teams/${team.id}/members/${guest.id}`, { role: 'member' })
  await start()
  await expect(newPDF).toBeVisible()
  await expect(upload).toBeVisible()
})

test('a guest switched off while typing is told they were signed out', async ({ page, baseURL }, info) => {
  const { owner, guest, enter } = await people(page, info, baseURL!)
  const id = await lease(owner, '/')
  const before = await owner.raw('/Lease.pdf')
  await owner.json('POST', '/shares', { path: '/Lease.pdf', type: 'user', withId: guest.id, permissions: EDIT })
  await enter()
  await open(page, id)
  await nameField(page).fill('Too late')
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('PATCH', `/admin/users/${guest.id}`, { disabled: true })
  await admin.dispose()
  await expect(page.getByRole('alert')).toHaveText('You were signed out', { timeout: 30_000 })
  await look(page, info, '13-switched-off')
  expect((await owner.raw('/Lease.pdf')).equals(before)).toBe(true)
  // Said once.
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
})
