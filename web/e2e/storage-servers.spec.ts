// External storage end to end through the screens (docs/manual/admin/
// storage.md, "Adding external storage"; user/settings.md, "External
// storage"), against a real server: the test server itself, which speaks
// WebDAV and the sync apps' protocol. One person keeps a Shared folder;
// an admin mounts it for one group as "Hearth or compatible server" with
// an app password, a member of that group opens it in Files, reads the
// file there and uploads one, and the upload lands in the owner's folder.
// Then a member adds the same folder for themselves as WebDAV in Settings
// > External storage. The other kinds (SFTP, SMB, FTP, S3) are proven
// against their own servers by TestMountsOnRealServers
// (`x86run go-test WORKTREE --external ./internal/httpapi`).
import { expect, request, test, type Page } from '@playwright/test'
import { adminPassword, api, gotoSettings, makeUser, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

// owner makes a person with a Shared folder holding hello.txt, and an
// app password for Files and DAV (Settings > App passwords).
async function owner(baseURL: string, name: string) {
  await makeUser(baseURL, name)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })
  const csrf = (await res.json()).csrf as string
  const dir = await ctx.post('/api/v1/files/folder', { data: { path: '/Shared' }, headers: { 'X-CSRF-Token': csrf } })
  expect(dir.status(), await dir.text()).toBeLessThan(300)
  await uploadFile(baseURL, name, '/Shared/hello.txt', Buffer.from('hello from the owner'))
  const ap = await ctx.post('/api/v1/me/app-passwords', { data: { name: 'Mount', scope: 'dav' }, headers: { 'X-CSRF-Token': csrf } })
  expect(ap.status(), await ap.text()).toBe(200)
  const { secret, loginName } = (await ap.json()) as { secret: string; loginName: string }
  const list = async (path: string) => {
    const r = await ctx.get(`/api/v1/files/list?path=${encodeURIComponent(path)}`)
    return (((await r.json()).children ?? []) as { name: string }[]).map((c) => c.name)
  }
  return { name, secret, loginName, list, dispose: () => ctx.dispose() }
}

// addStorage fills in the Add storage dialog as the manual's steps say.
async function addStorage(page: Page, name: string, kind: string, fields: Record<string, string>, group?: string) {
  await page.getByRole('button', { name: 'Add storage' }).click()
  const d = page.getByRole('dialog', { name: 'Add storage' })
  await d.getByLabel('Kind').selectOption({ label: kind })
  await d.getByLabel('Folder name').fill(name)
  for (const [label, value] of Object.entries(fields)) await d.getByLabel(label, { exact: true }).fill(value)
  if (group) await d.getByRole('group', { name: 'Only for groups' }).getByLabel(group).check()
  return d
}

// openAndWork opens the mount in Files, finds the owner's file and
// uploads one of its own.
async function openAndWork(page: Page, folder: string, upload: string) {
  await page.goto('/files/all/' + encodeURIComponent(folder))
  await expect(page.getByText('hello.txt')).toBeVisible()
  await page.getByLabel('Choose files').setInputFiles({ name: upload, mimeType: 'text/plain', buffer: Buffer.from('written through the mount') })
  await expect(page.getByText(upload)).toBeVisible()
}

test('external storage on a real server: an admin\'s for a group, and a member\'s own', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const policy = watchPolicy(page)
  const src = await owner(baseURL!, unique(info, 'own'))
  const group = unique(info, 'Projects ')
  const member = unique(info, 'mem')
  const outsider = unique(info, 'out')
  const admin = await api(baseURL!, 'admin', adminPassword())
  const g = await admin.call('POST', '/admin/groups', { name: group }) as { id: number }
  await makeUser(baseURL!, member, { groupIds: [g.id] })
  await makeUser(baseURL!, outsider)

  // The admin's mount, for the group only.
  const shared = unique(info, 'Projects files ')
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/storage')
  const d = await addStorage(page, shared, 'Hearth or compatible server',
    { 'Server address': baseURL!, Username: src.loginName, 'App password': src.secret, Folder: 'Shared' }, group)
  await shot(page, info, 'storage-servers-admin-form')
  await d.getByRole('button', { name: 'Save', exact: true }).click()
  const row = page.locator('.list li', { hasText: shared })
  await row.getByRole('button', { name: 'Check' }).click()
  await expect(row.getByText('Working')).toBeVisible()

  // A member of the group: the folder in Files, the owner's file in it,
  // and an upload that reaches the owner.
  const mctx = await browser.newContext({ ...info.project.use, baseURL })
  const mp = await mctx.newPage()
  await signIn(mp, member, password)
  await signedIn(mp)
  await openAndWork(mp, shared, 'from-member.txt')
  await shot(mp, info, 'storage-servers-member-files')
  await expect.poll(() => src.list('/Shared')).toContain('from-member.txt')

  // Someone outside the group does not see it.
  const octx = await browser.newContext({ ...info.project.use, baseURL })
  const op = await octx.newPage()
  await signIn(op, outsider, password)
  await signedIn(op)
  const root = await op.request.get('/api/v1/files/list?path=%2F')
  expect(JSON.stringify(await root.json())).not.toContain(shared)
  await octx.close()

  // The admin removes it: gone for the member, the files stay with the owner.
  await row.getByRole('button', { name: new RegExp(shared) }).click()
  await page.getByRole('dialog', { name: shared }).getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove' }).click()
  await expect(row).toHaveCount(0)
  expect(await src.list('/Shared')).toContain('from-member.txt')

  // The member's own mount: the same folder over WebDAV.
  const mine = unique(info, 'My WebDAV ')
  await gotoSettings(mp, 'External storage')
  const md = await addStorage(mp, mine, 'WebDAV',
    { Address: `${baseURL}/remote.php/dav/files/${encodeURIComponent(src.name)}/Shared`, Username: src.loginName, Password: src.secret })
  await md.getByRole('button', { name: 'Save', exact: true }).click()
  const mrow = mp.locator('.list li', { hasText: mine })
  await mrow.getByRole('button', { name: 'Check' }).click()
  await expect(mrow.getByText('Working')).toBeVisible()
  await shot(mp, info, 'storage-servers-own')
  await openAndWork(mp, mine, 'from-own-mount.txt')
  await expect.poll(() => src.list('/Shared')).toContain('from-own-mount.txt')
  await gotoSettings(mp, 'External storage')
  await mrow.getByRole('button', { name: new RegExp(mine) }).click()
  await mp.getByRole('dialog', { name: mine }).getByRole('button', { name: 'Remove' }).click()
  await mp.getByRole('dialog', { name: 'Remove' }).getByRole('button', { name: 'Remove' }).click()
  await expect(mrow).toHaveCount(0)
  await mctx.close()
  await src.dispose()
  // The group would show in every later run's Only for groups.
  await admin.call('DELETE', `/admin/groups/${g.id}`)
  await admin.dispose()
  expect(policy).toEqual([])
})
