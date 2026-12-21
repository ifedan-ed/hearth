// New folder in the folder pickers (web/src/screens/files/NewFolder.tsx):
// - Mail's Save all to Files (files/PickFolder.tsx, which uploads,
//   link uploads and the PDF tools share): a name already taken is
//   refused under the field, Escape closes the field and not the dialog,
//   Enter makes the folder and opens it, and Save here saves into it;
// - Files' Move (files/parts.tsx's picker): the same, by Create, and the
//   file lands in the new folder.
// Mail through the throwaway Dovecot (MAIL_TEST_DOVECOT=1). At desktop,
// phone and in WebKit on an iPhone and a desktop. Screenshots picknew-*.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { connectDovecot, dovecot, mailFiles, openMail, putFile, row } from './mail'

/** Nothing wider than the window (the field and its buttons on a phone). */
async function noSideways(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0)
}

/** The field New folder opens in a picker. */
const nameField = (pick: Locator) => pick.getByRole('textbox', { name: 'New folder name' })

test('Mail Save all: New folder refuses a taken name, Escape cancels, Enter makes and opens it', async ({ page, baseURL }, info) => {
  test.skip(!dovecot().imap, 'needs the throwaway mail server (MAIL_TEST_DOVECOT=1)')
  test.setTimeout(240_000)
  const who = unique(info, 'pnf')
  const sender = unique(info, 'pns')
  await makeUser(baseURL!, who)
  await makeUser(baseURL!, sender)
  const me = `${who}-b@dovecot.test`
  const them = `${sender}-s@dovecot.test`
  await connectDovecot(baseURL!, who, password, [me])
  const [theirs] = await connectDovecot(baseURL!, sender, password, [them])
  await putFile(baseURL!, sender, password, '/invoice.txt', 'Invoice 42')
  await putFile(baseURL!, sender, password, '/receipt.txt', 'Receipt 41')
  const subject = `Papers ${unique(info, 'p')}`
  await mailFiles(baseURL!, sender, theirs, them, me, subject, ['/invoice.txt', '/receipt.txt'])

  const a = await api(baseURL!, who, password)
  await a.call('POST', '/files/folder', { path: '/Invoices' })
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await expect(row(page, subject)).toBeVisible({ timeout: 60_000 })
  await row(page, subject).click()
  await page.getByRole('button', { name: 'Save all to Files' }).click()
  const pick = page.getByRole('dialog', { name: 'Save all to Files' })
  await expect(pick.getByRole('button', { name: 'Invoices' })).toBeVisible()

  // A taken name: refused under the field, the dialog and the name stay.
  await pick.getByRole('button', { name: 'New folder', exact: true }).click()
  await expect(nameField(pick)).toBeFocused()
  await nameField(pick).fill('Invoices')
  await nameField(pick).press('Enter')
  await expect(pick.getByRole('alert')).toHaveText('Something with this name is already there')
  await expect(nameField(pick)).toHaveValue('Invoices')
  await expect(pick.getByRole('button', { name: 'Save here' })).toBeDisabled()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'picknew-mail-taken')

  // Escape closes the field, not the dialog.
  await nameField(pick).press('Escape')
  await expect(nameField(pick)).toHaveCount(0)
  await expect(pick).toBeVisible()
  await expect(pick.getByRole('button', { name: 'New folder', exact: true })).toBeFocused()
  await expect(pick.getByRole('button', { name: 'Save here' })).toBeEnabled()

  // Enter makes it here and opens it: Save here then saves into it.
  await pick.getByRole('button', { name: 'New folder', exact: true }).click()
  await nameField(pick).fill('Tax 2026')
  await shot(page, info, 'picknew-mail-naming')
  await nameField(pick).press('Enter')
  await expect(nameField(pick)).toHaveCount(0)
  await expect(pick.getByRole('navigation', { name: 'Folder' }).getByRole('button', { name: 'Tax 2026' })).toBeVisible()
  await expect(pick.getByText('No folders inside')).toBeVisible()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'picknew-mail-opened')
  await pick.getByRole('button', { name: 'Save here' }).click()
  await expect(page.getByText('Saved 2 files to /Tax 2026')).toBeVisible()
  const listed = await a.call('GET', `/files/list?path=${encodeURIComponent('/Tax 2026')}`) as { children: { name: string }[] }
  expect(listed.children.map((c) => c.name).sort()).toEqual(['invoice.txt', 'receipt.txt'])
  await a.dispose()
})

test('Files Move: New folder makes the folder, opens it, and the file moves into it', async ({ page, baseURL }, info) => {
  const who = unique(info, 'pnm')
  await makeUser(baseURL!, who)
  await putFile(baseURL!, who, password, '/notes.txt', 'Some notes')
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/files/folder', { path: '/Projects' })
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for notes.txt' }).click()
  await page.getByRole('menuitem', { name: 'Move' }).click()
  const pick = page.getByRole('dialog', { name: 'Move to' })
  const move = pick.getByRole('button', { name: 'Move here' })
  const add = pick.getByRole('button', { name: 'New folder', exact: true })
  const create = pick.getByRole('button', { name: 'Create', exact: true })
  await expect(add).toBeVisible()
  await expect(move).toBeDisabled()
  await pick.getByRole('listitem').filter({ hasText: 'Projects' }).click()
  await expect(pick.getByText('No folders')).toBeVisible()
  await expect(move).toBeEnabled()

  // A bad name is said at once; Create waits for a good one.
  await add.click()
  await nameField(pick).fill('a/b')
  await expect(pick.getByRole('alert')).toHaveText('Not a valid name')
  await expect(create).toBeDisabled()
  await expect(move).toBeDisabled()

  // A slow Create must neither allow a move to Projects nor select the
  // old destination when the user has cancelled and begun a new name.
  await nameField(pick).fill('Earlier')
  const endpoint = '**/api/v1/files/folder'
  let release!: () => void
  const held = new Promise<void>((resolve) => { release = resolve })
  await page.route(endpoint, async (route) => { await held; await route.continue() }, { times: 1 })
  const sent = page.waitForRequest(endpoint)
  const reply = page.waitForResponse(endpoint)
  try {
    await create.click()
    await sent
    await expect(nameField(pick)).not.toBeEditable()
    await expect(move).toBeDisabled()
    await pick.getByRole('button', { name: 'Cancel new folder' }).click()
    await expect(move).toBeEnabled()
    await add.click()
    await nameField(pick).fill('Spring')
  } finally {
    release()
  }
  const earlier = await reply
  expect(earlier.ok()).toBe(true)
  await earlier.finished()
  await expect(nameField(pick)).toHaveValue('Spring')
  await expect(move).toBeDisabled()
  if (isPhone(info)) await noSideways(page)
  await shot(page, info, 'picknew-move-naming')
  let destinationLists = 0
  page.on('request', (req) => {
    const url = new URL(req.url())
    if (url.pathname === '/api/v1/files/list' && url.searchParams.get('path') === '/Projects/Spring') destinationLists++
  })
  await create.click()
  await expect(pick.getByRole('navigation', { name: 'Folder' }).getByRole('button', { name: 'Spring' })).toBeVisible()
  await shot(page, info, 'picknew-move-opened')
  await move.click()
  await expect(page.getByText('notes.txt moved')).toBeVisible()
  expect(destinationLists, 'only the picker needs a destination listing').toBe(1)
  const listed = await a.call('GET', `/files/list?path=${encodeURIComponent('/Projects/Spring')}`) as { children: { name: string }[] }
  expect(listed.children.map((c) => c.name)).toEqual(['notes.txt'])
  await a.dispose()
})
