// Archives in Files (internal/archives): Compress with a password from a
// row's menu, the zip's Contents in its details pane, Extract asking for
// the password, a wrong one said on the field, then extracted into a
// folder of the zip's name; and only the items chosen in Contents. The
// work runs in the jobs process, its progress in the transfers panel.
// At desktop, phone and iPhone (WebKit) widths.
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

async function rowAction(page: Page, name: string, action: string) {
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: action }).click()
}

const row = (page: Page, name: string) => page.locator('.files-main [role="row"]').filter({ has: page.getByRole('link', { name, exact: true }) })

test('compress with a password, look inside, extract with the password', async ({ page, baseURL }, info) => {
  const who = unique(info, 'arc')
  await makeUser(baseURL!, who)
  const me = await api(baseURL!, who, password)
  try {
    await me.call('POST', '/files/folder', { path: '/Docs' })
    await me.call('POST', '/files/folder', { path: '/Docs/Inner' })
    for (const [p, body] of [['/Docs/a.txt', 'alpha'], ['/Docs/Inner/b.txt', 'beta']]) {
      await me.raw('PUT', `/files/content?path=${encodeURIComponent(p)}`, Buffer.from(body), 'text/plain')
    }
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/files')
    await expect(row(page, 'Docs')).toBeVisible()

    // Compress, with a password.
    await rowAction(page, 'Docs', 'Compress')
    const dlg = page.getByRole('dialog', { name: 'Compress' })
    await expect(dlg.getByLabel('Name')).toHaveValue('Docs.zip')
    await dlg.getByLabel('Password (optional)').fill('open sesame')
    await shot(page, info, 'archives-01-compress')
    await dlg.getByRole('button', { name: 'Compress' }).click()
    await expect(dlg).toBeHidden()
    await expect(row(page, 'Docs.zip')).toBeVisible({ timeout: 30_000 })
    const panel = page.getByRole('region', { name: 'Transfers' })
    await expect(panel.locator('li.done')).toHaveCount(1)
    await shot(page, info, 'archives-02-made')
    await panel.getByRole('button', { name: 'Close' }).click()

    // Its contents, without extracting it.
    await page.getByRole('button', { name: 'Actions for Docs.zip' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const details = page.getByRole('complementary', { name: 'Details' })
    const head = details.getByRole('button', { name: 'Contents' })
    await head.click()
    const contents = details.getByRole('listbox', { name: 'Contents' })
    await expect(contents.getByRole('option')).toHaveCount(4)
    await expect(contents.getByText('b.txt')).toBeVisible()
    await shot(page, info, 'archives-03-contents')
    await details.getByRole('button', { name: 'Close details' }).click()

    // Extract: the password is asked for; a wrong one is said on the field.
    await rowAction(page, 'Docs.zip', 'Extract')
    const ex = page.getByRole('dialog', { name: 'Extract' })
    const pw = ex.getByLabel('Password', { exact: true })
    await expect(pw).toBeVisible()
    await expect(ex.getByLabel('Extract to “Docs”')).toBeChecked()
    await pw.fill('wrong guess')
    await ex.getByRole('button', { name: 'Extract' }).click()
    await expect(ex.getByRole('alert')).toHaveText('Wrong password')
    await shot(page, info, 'archives-04-wrong')
    await pw.fill('open sesame')
    await ex.getByRole('button', { name: 'Extract' }).click()
    await expect(ex).toBeHidden()
    await expect(row(page, 'Docs (2)')).toBeVisible({ timeout: 30_000 })
    // The folder shows while its files still come out.
    const inner = () => me.call('GET', '/files/list?path=' + encodeURIComponent('/Docs (2)/Docs/Inner')).then((l) => l.children.map((c: { name: string }) => c.name), () => [])
    await expect.poll(inner).toEqual(['b.txt'])
    await shot(page, info, 'archives-05-extracted')
  } finally {
    await me.dispose()
  }
})

test('extract only the items chosen in Contents', async ({ page, baseURL }, info) => {
  const who = unique(info, 'arcc')
  await makeUser(baseURL!, who)
  const me = await api(baseURL!, who, password)
  try {
    await me.call('POST', '/files/folder', { path: '/Set' })
    for (const n of ['one.txt', 'two.txt']) await me.raw('PUT', `/files/content?path=/Set/${n}`, Buffer.from(n), 'text/plain')
    await me.call('POST', '/files/archives/compress', { paths: ['/Set'], name: 'Set' })
    await signIn(page, who, password)
    await signedIn(page)
    await page.goto('/files')
    await expect(row(page, 'Set.zip')).toBeVisible({ timeout: 30_000 })
    await page.getByRole('button', { name: 'Actions for Set.zip' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const details = page.getByRole('complementary', { name: 'Details' })
    await details.getByRole('button', { name: 'Contents' }).click()
    const contents = details.getByRole('listbox', { name: 'Contents' })
    await contents.getByRole('option').filter({ hasText: 'two.txt' }).click()
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Extract' }).click()
    const ex = page.getByRole('dialog', { name: 'Extract two.txt' })
    await ex.getByLabel('Extract here').check()
    await shot(page, info, 'archives-06-chosen')
    await ex.getByRole('button', { name: 'Extract' }).click()
    await expect(ex).toBeHidden()
    // The folder is made before its file lands: wait for the job's end.
    await expect(page.getByRole('region', { name: 'Transfers' }).locator('li.done')).toHaveCount(1, { timeout: 30_000 })
    expect((await me.call('GET', '/files/list?path=/')).children.map((c: { name: string }) => c.name).sort()).toEqual(['Set', 'Set (2)', 'Set.zip'])
    const got = await me.call('GET', '/files/list?path=' + encodeURIComponent('/Set (2)'))
    expect(got.children.map((c: { name: string }) => c.name)).toEqual(['two.txt'])
  } finally {
    await me.dispose()
  }
})
