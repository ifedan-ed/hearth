// Sharing with people on other Hearth servers (internal/shares
// federation.go, people.go), on the web: what another server offers
// stands on top of Shared, With you, reached from its notification, with
// Accept and Decline; accepted it opens, is in one's files and is listed
// with Leave share, there and in its menu in Files. An administrator
// connects a server (Administration, Security), and its people are found
// by name in Share with, their address beside them; one that is away
// holds nothing up. The other server is a small stand-in (other-server.ts);
// what it offers is read from links of this same server. Two real servers,
// and the signatures between them, are TestConnectedServers,
// TestPeopleSearchProven and TestOffersProven (internal/httpapi). Runs at
// desktop and phone width and on the iPhone.
import { expect, request, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, confirming, makeUser, password, shot, signedIn, signIn, unique, uploadFile, watchPolicy } from './helpers'
import { otherServer } from './other-server'

// offer has Ana Sousa, on the server there, offer to what a link opens.
async function offer(baseURL: string, info: TestInfo, there: string, to: string, name: string, token: string) {
  const ctx = await request.newContext({ baseURL })
  const owner = `ana@${there}`
  const res = await ctx.post('/ocm/shares', { data: {
    shareWith: `${to}@${baseURL}`, name, providerId: unique(info, 'offer'), owner, ownerDisplayName: 'Ana Sousa', sender: owner, senderDisplayName: 'Ana Sousa',
    shareType: 'user', resourceType: 'file', protocol: { name: 'webdav', webdav: { uri: `${baseURL}/public.php/webdav/`, sharedSecret: token, permissions: ['read'] } },
  } })
  expect(res.status(), await res.text()).toBe(201)
  await ctx.dispose()
}

const offered = (page: Page, name: string) => page.getByRole('list', { name: 'Offered from other servers' }).getByRole('listitem').filter({ hasText: name })
const withYou = (page: Page, name: string) => page.getByRole('list', { name: 'Shared with you' }).getByRole('listitem').filter({ hasText: name })

test('accept, decline and leave what another server offers', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'svo')
  const friend = unique(info, 'svf')
  await makeUser(baseURL!, owner)
  await makeUser(baseURL!, friend)
  const o = await api(baseURL!, owner, password)
  await o.call('POST', '/files/folder', { path: '/Field trip' })
  await uploadFile(baseURL!, owner, '/Field trip/route.txt', Buffer.from('north, then east'))
  await uploadFile(baseURL!, owner, '/Budget 2027.txt', Buffer.from('forty pounds'))
  const link = async (path: string) => (await o.call('POST', '/shares', { path, type: 'link', permissions: 1 })).token as string
  const [trip, budget] = [await link('/Field trip'), await link('/Budget 2027.txt')]
  await o.dispose()
  const there = await otherServer()
  await offer(baseURL!, info, there.address, friend, 'Field trip', trip)
  await offer(baseURL!, info, there.address, friend, 'Old minutes of the committee for the summer fair.txt', budget)
  await offer(baseURL!, info, there.address, friend, 'Budget 2027.txt', budget)

  const bad = watchPolicy(page)
  await signIn(page, friend, password)
  await signedIn(page)
  // The notification leads to the offers.
  await page.getByRole('button', { name: /^Notifications/ }).click()
  await page.getByRole('dialog', { name: 'Notifications' }).getByText('Ana Sousa shared Field trip with you from another server').click()
  await expect(page).toHaveURL(/\/files\/shared$/)
  await expect(offered(page, 'Field trip')).toContainText('Ana Sousa shared Field trip')
  await expect(offered(page, 'Field trip')).toContainText(`ana@${there.address}`)
  await expect(page.getByRole('list', { name: 'Shared with you' })).toHaveCount(0)
  await shot(page, info, 'servers-offers')

  // Declined, it is gone.
  await page.getByRole('button', { name: /^Decline Old minutes/ }).click()
  await expect(offered(page, 'Old minutes')).toHaveCount(0)

  // Accepted, they are under With you, and open: a folder, and a file.
  await page.getByRole('button', { name: 'Accept Field trip' }).click()
  await expect(withYou(page, 'Field trip')).toContainText('Ana Sousa')
  await page.getByRole('button', { name: 'Accept Budget 2027.txt' }).click()
  await expect(withYou(page, 'Budget 2027.txt')).toBeVisible()
  await expect(page.getByRole('list', { name: 'Offered from other servers' })).toHaveCount(0)
  await shot(page, info, 'servers-accepted')
  await withYou(page, 'Budget 2027.txt').getByRole('link').click()
  await expect(page.getByText('forty pounds')).toBeVisible()
  await page.goto('/files/shared')
  await withYou(page, 'Field trip').getByRole('link').click()
  await expect(page.locator('.frow', { hasText: 'route.txt' })).toBeVisible()

  // In one's files as any share, and left from there or from With you.
  await page.goto('/files')
  await expect(page.locator('.frow', { hasText: 'Budget 2027.txt' })).toBeVisible()
  await page.getByRole('button', { name: 'Actions for Field trip' }).click()
  await page.getByRole('menuitem', { name: 'Leave share' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Leave share', exact: true }).click()
  await expect(page.locator('.frow', { hasText: 'Field trip' })).toHaveCount(0)
  await page.goto('/files/shared')
  await expect(withYou(page, 'Budget 2027.txt')).toBeVisible()
  await expect(withYou(page, 'Field trip')).toHaveCount(0)
  await page.getByRole('button', { name: 'Leave share Budget 2027.txt' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Leave share', exact: true }).click()
  await expect(page.getByText('Nothing shared with you')).toBeVisible()
  await page.goto('/files')
  await expect(page.getByRole('button', { name: 'Actions for Budget 2027.txt' })).toHaveCount(0)
  // The other server heard each answer.
  await expect.poll(() => there.got.map((g) => (JSON.parse(g.body) as { notificationType: string }).notificationType).sort())
    .toEqual(['SHARE_ACCEPTED', 'SHARE_ACCEPTED', 'SHARE_DECLINED', 'SHARE_DECLINED', 'SHARE_DECLINED'])
  expect(bad).toEqual([])
  there.close()
})

test('people on a connected server are found', async ({ page, baseURL }, info) => {
  // held: the other server's search does not answer.
  let held = false
  const other = await otherServer({ '/ocm/people': (body) => {
    const { query } = JSON.parse(body) as { query: string }
    return !held && { people: [{ username: 'ines', name: 'Inês Carvalho' }, { username: 'joao', name: 'João Pinto' }].filter((p) => p.name.toLowerCase().includes(query.toLowerCase())) }
  } })
  const there = other.address
  try {
    // The administrator connects it.
    const bad = watchPolicy(page)
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await confirming(page)
    await page.goto('/admin/security')
    const servers = page.getByRole('region', { name: 'Connected servers' })
    const add = async (address: string) => {
      const dialog = page.getByRole('dialog', { name: 'Add server' })
      await dialog.getByLabel('Address').fill(address)
      await dialog.getByRole('button', { name: 'Add server' }).click()
      return dialog
    }
    await servers.getByRole('button', { name: 'Add server' }).click()
    await expect((await add('ana@cloud.example.org')).getByRole('alert')).toContainText('such as cloud.example.org')
    await add(there)
    await expect(servers.getByRole('listitem').filter({ hasText: there })).toBeVisible()
    await shot(page, info, 'servers-connected')

    // Someone shares with a person there, by name.
    const owner = unique(info, 'svp')
    await makeUser(baseURL!, owner)
    await uploadFile(baseURL!, owner, '/Rota.txt', Buffer.from('rota'))
    // The page is left first: signed out, it would go to sign-in by itself.
    await page.goto('about:blank')
    await page.context().clearCookies()
    await signIn(page, owner, password)
    await signedIn(page)
    await page.goto('/files')
    await page.getByRole('button', { name: 'Actions for Rota.txt' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
    await sharing.getByRole('combobox', { name: 'Share with' }).fill('carval')
    const ines = sharing.getByRole('option', { name: /Inês Carvalho/ })
    await expect(ines).toContainText(`ines@${there}`)
    await shot(page, info, 'servers-found')
    await ines.click()
    await expect(sharing.getByRole('listitem').filter({ hasText: `ines@${there}` })).toContainText('Other server')
    expect(other.got.filter((g) => g.path === '/ocm/shares').map((g) => (JSON.parse(g.body) as { shareWith: string }).shareWith)).toEqual([`ines@${there}`])

    // It stops answering: the people here are found all the same.
    held = true
    await sharing.getByRole('combobox', { name: 'Share with' }).fill(owner.slice(0, 3))
    await sharing.getByRole('combobox', { name: 'Share with' }).fill('admin')
    await expect(sharing.getByRole('option', { name: /Ada Admin/ })).toBeVisible({ timeout: 1500 })
    expect(bad).toEqual([])

    // Taken off the list again.
    await page.goto('about:blank')
    await page.context().clearCookies()
    await signIn(page, 'admin', adminPassword())
    await signedIn(page)
    await page.goto('/admin/security')
    await servers.getByRole('button', { name: `Remove ${there}` }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(servers.getByRole('button', { name: `Remove ${there}` })).toHaveCount(0)
  } finally {
    other.close()
  }
})

test('an address typed in full: another server only when it is one, and a refusal is seen', async ({ page, baseURL }, info) => {
  const other = await otherServer()
  try {
    const owner = unique(info, 'svt')
    await makeUser(baseURL!, owner)
    await uploadFile(baseURL!, owner, '/Rota.txt', Buffer.from('rota'))
    const bad = watchPolicy(page)
    await signIn(page, owner, password)
    await signedIn(page)
    await page.goto('/files')
    await page.getByRole('button', { name: 'Actions for Rota.txt' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
    const box = sharing.getByRole('combobox', { name: 'Share with' })

    // A mail address: a guest, and no other server once that was asked.
    const answered = page.waitForResponse((r) => r.url().includes('/shares/recipients/server'))
    await box.fill('kim@mail.invalid')
    await expect(sharing.getByRole('option')).toHaveCount(1)
    await expect(sharing.getByRole('option')).toContainText('Guest')
    expect(await (await answered).json()).toMatchObject({ there: false })
    await expect(sharing.getByRole('option')).toHaveCount(1)

    // One of another server, which is gone as it is picked.
    await box.fill(`ana@${other.address}`)
    const ana = sharing.getByRole('option').filter({ hasText: 'Other server' })
    await expect(ana).toBeVisible()
    other.close()
    await ana.click()
    await expect(sharing.getByRole('alert')).toBeVisible()
    await expect(sharing.getByRole('listbox')).toHaveCount(0)
    await expect(box).toHaveValue(`ana@${other.address}`)
    await shot(page, info, 'servers-refused')
    expect(bad).toEqual([])
  } finally {
    other.close()
  }
})
