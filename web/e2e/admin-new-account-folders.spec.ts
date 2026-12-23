// Administration, Files, Folders for new accounts (internal/starterfolders):
// the list edited and saved, a reserved name refused with the server's
// words, and a new account that starts with the folder, an ordinary one
// its owner deletes for good. The test server starts with no folders
// (scripts/e2e-server.sh), so every other spec's accounts start empty;
// only the desktop run changes the list, and empties it again.
import { expect, test, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const at = '/admin/files/new-account-folders'
const row = (page: Page, name: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name, exact: true }) })

test('folders for new accounts', async ({ page, baseURL }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/files')
  const form = page.getByRole('form', { name: 'Folders for new accounts' })
  const add = form.getByRole('button', { name: 'Add folder' })
  await expect(add).toBeVisible()
  await expect(page.getByLabel('Largest download, in GB')).toBeVisible()
  if (info.project.name !== 'desktop') {
    await shot(page, info, '50-admin-new-account-folders')
    return
  }
  const admin = await api(baseURL!, 'admin', adminPassword())
  try {
    await expect(form.getByRole('textbox')).toHaveCount(0)
    const doc = unique(info, 'Papers ')
    await add.click()
    await form.getByLabel('Folder 1', { exact: true }).fill(doc)
    await add.click()
    await form.getByLabel('Folder 2', { exact: true }).fill('copilot')
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(form.getByRole('alert')).toContainText("copilot is kept for Hearth's own use")
    await form.getByRole('button', { name: 'Remove copilot' }).click()
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Saved', { exact: true })).toBeVisible()
    await expect(form.getByRole('button', { name: 'Save' })).toHaveCount(0)
    await shot(page, info, '50-admin-new-account-folders')
    await page.reload()
    await expect(form.getByLabel('Folder 1', { exact: true })).toHaveValue(doc)
    await expect(form.getByRole('textbox')).toHaveCount(1)
    expect((await admin.call('GET', at)).names).toEqual([doc])

    // A new account starts with it; deleted, it stays deleted.
    const member = unique(info, 'nf')
    await makeUser(baseURL!, member)
    await page.context().clearCookies()
    await signIn(page, member, password)
    await signedIn(page)
    await page.goto('/files')
    await expect(row(page, doc)).toBeVisible()
    await shot(page, info, '51-new-account-files')
    const me = await api(baseURL!, member, password)
    await me.call('DELETE', '/files?path=' + encodeURIComponent('/' + doc))
    const top = await me.call('GET', '/files/list?path=/')
    await me.dispose()
    expect((top.children as { name: string }[]).map((c) => c.name)).not.toContain(doc)
    await page.reload()
    await expect(row(page, doc)).toHaveCount(0)
  } finally {
    await admin.call('PUT', at, { names: [] })
    await admin.dispose()
  }
})
