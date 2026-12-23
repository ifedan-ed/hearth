// Spaces (phase 4, sharing step S5): the app menu rule (only for people in
// a team with a space, or given one), the Spaces home, making a space and
// a hub, a team's space joining it, settings and access, the sections and
// Members, contents and search, the team page's link, approvals, and a
// viewer's Files: the space under Spaces, its library read only, the
// access list of its file. The pages, library and list screens have their
// own specs (spaces-*.spec.ts).
import { expect, test, type Page } from '@playwright/test'
import { api, makeUser, nav, openApp, openDetails, password, section, shot, signIn, signedIn, unique, uploadFile } from './helpers'

// inLauncher reports whether the launcher lists an app, looking under
// "All apps" too: past the first eight apps the rest are there (the
// launcher's first view held only those eight, and Spaces, ninth for an
// owner, was never found in it).
async function inLauncher(page: Page, name: string) {
  await page.getByRole('button', { name: 'Apps', exact: true }).click()
  const menu = page.getByRole('navigation', { name: 'All apps' })
  await expect(menu).toBeVisible()
  const more = menu.getByRole('button', { name: 'All apps' })
  if (await more.count()) await more.click()
  const there = await menu.getByRole('link', { name: new RegExp(`^${name}`) }).count()
  await page.keyboard.press('Escape')
  return there > 0
}

test('spaces: menu, home, hub, settings, access, sections, members, contents, search, approvals, Files', async ({ page, browser, baseURL }, info) => {
  const owner = unique(info, 'so')
  const member = unique(info, 'sm')
  const reader = unique(info, 'sr')
  const stranger = unique(info, 'ss')
  const o = await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const m = await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  await makeUser(baseURL!, reader, { displayName: 'Rita Reader' })
  await makeUser(baseURL!, stranger, { displayName: 'Stan Stranger' })
  const oa = await api(baseURL!, owner, password)
  const team = (await oa.call('POST', '/teams', { name: `Harbour ${owner}`, description: 'Boats and berths' })).team
  await oa.call('PUT', `/teams/${team.id}/members/${m.id}`, { role: 'member' })
  const space = await oa.call('GET', `/space-of-team/${team.id}`)

  // A stranger has no Spaces in the app menu.
  const sctx = await browser.newContext()
  const sp = await sctx.newPage()
  await signIn(sp, stranger, password)
  await signedIn(sp)
  expect(await inLauncher(sp, 'Spaces')).toBe(false)
  await sctx.close()

  // The owner has: the Spaces home lists the team's space.
  await signIn(page, owner, password)
  await signedIn(page)
  expect(await inLauncher(page, 'Spaces')).toBe(true)
  await openApp(page, 'Spaces')
  await expect(page.getByRole('heading', { name: 'Spaces', level: 1 })).toBeVisible()
  await expect(page.locator('.space-card', { hasText: team.name })).toBeVisible()
  await shot(page, info, 'spaces-01-home')

  // A space, made a hub with a link.
  await page.getByRole('button', { name: 'New space' }).click()
  const d = page.getByRole('dialog', { name: 'New space' })
  await expect(d.getByLabel('Everyone may read it (not guests)')).not.toBeChecked()
  await d.getByLabel('Name').fill(`News ${owner}`)
  await d.getByLabel('Description').fill('Company news')
  await shot(page, info, 'spaces-02-create')
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { name: `News ${owner}`, level: 1 })).toBeVisible()
  await expect(page.locator('.space-sub')).toHaveText('Space')
  await shot(page, info, 'spaces-03-communication')
  await (await nav(page, 'Space')).getByRole('link', { name: 'Settings' }).click()
  await page.getByLabel('This space is a hub').check()
  await page.getByRole('button', { name: 'Add link' }).click()
  await page.getByLabel('Link 1 title').fill('Policies')
  await page.getByLabel('Link 1 address').fill('/files')
  await shot(page, info, 'spaces-04-settings')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await expect(page.locator('.space-topnav').getByRole('link', { name: 'Policies' })).toBeVisible()

  // The team's space joins the hub: the hub's bar shows above it.
  await page.goto(`/spaces/${space.slug}/settings`)
  await page.getByLabel('Joined hub').selectOption({ label: `News ${owner}` })
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  const hubBar = page.getByRole('navigation', { name: `Hub News ${owner}` })
  await expect(hubBar).toBeVisible()
  await expect(hubBar.getByRole('link', { name: 'Policies' })).toBeVisible()

  // Access: give the reader Can view by name.
  await page.getByRole('button', { name: 'Manage access' }).click()
  const pd = page.getByRole('dialog', { name: /^Permissions:/ })
  await expect(pd.getByRole('list', { name: 'Who has access' })).toBeVisible()
  await pd.getByRole('button', { name: 'Grant access' }).click()
  const gd = page.getByRole('dialog', { name: 'Grant access' })
  await gd.getByLabel('Person').fill(reader)
  await gd.getByRole('button', { name: /Rita Reader/ }).click()
  await expect(pd.getByText('Rita Reader')).toBeVisible()
  await shot(page, info, 'spaces-05-permissions')
  await pd.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(pd.getByRole('button', { name: 'Save', exact: true })).toBeDisabled()
  await pd.getByRole('button', { name: 'Close' }).click()

  // Members may share (the space's sharing switch).
  await page.getByLabel('Members who can edit may share').check()
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect.poll(async () => (await oa.call('GET', `/spaces/${space.id}`)).membersShare).toBe(true)

  // The sections: Files with the library, Pages, Tables and Forms (a
  // manager sees them empty, to add to), Members.
  const sn = await nav(page, 'Space')
  for (const caption of ['Files', 'Pages', 'Tables', 'Forms', 'Members']) await expect(sn.getByText(caption, { exact: true }).first()).toBeVisible()
  await expect(sn.getByRole('link', { name: 'Documents' })).toBeVisible()
  await expect(sn.getByRole('link', { name: 'New table' })).toBeVisible()
  await shot(page, info, 'spaces-05b-sections')
  await sn.getByRole('link', { name: 'Members' }).click()
  // People, each once with their strongest role (the team's grants opened
  // into its owner and member), then the grants they come through.
  const members = page.getByRole('list', { name: 'People' })
  await expect(members.getByRole('listitem').filter({ hasText: 'Rita Reader' })).toContainText('Can view')
  await expect(members.getByRole('listitem').filter({ hasText: 'Olive Owner' })).toContainText('Can manage')
  await expect(members.getByRole('listitem').filter({ hasText: 'Milo Member' })).toContainText('Can edit')
  await expect(members.getByRole('listitem').filter({ hasText: 'Olive Owner' })).toHaveCount(1)
  const through = page.getByRole('list', { name: 'Access through' })
  await expect(through.getByRole('listitem').filter({ hasText: "Team's owners and admins" })).toContainText('Can manage')
  await shot(page, info, 'spaces-05c-members')

  // Contents, and search within the space.
  await (await nav(page, 'Space')).getByRole('link', { name: 'Contents' }).click()
  const table = page.getByRole('table', { name: 'Contents' })
  await expect(table.getByRole('link', { name: 'Documents' })).toBeVisible()
  await expect(table.getByRole('link', { name: 'Home' })).toBeVisible()
  await shot(page, info, 'spaces-06-contents')
  // A computer searches from the header's field; a phone from its search
  // button, which opens the search screen with its own field.
  if (page.viewportSize()!.width < 720) {
    await expect(page.getByLabel(`Search ${team.name}`)).toBeHidden()
    await page.getByRole('link', { name: 'Search this space' }).click()
    await expect(page.getByRole('heading', { name: 'Search', level: 2 })).toBeVisible()
    await page.getByLabel('Search for').fill('welcome')
    await page.getByLabel('Search for').press('Enter')
  } else {
    await page.getByLabel(`Search ${team.name}`).fill('welcome')
    await page.getByLabel(`Search ${team.name}`).press('Enter')
  }
  await expect(page.getByRole('heading', { name: /Results for/ })).toBeVisible()
  await expect(page.getByLabel('Search for')).toHaveValue('welcome')
  await expect(page.locator('.space-hits').getByRole('link', { name: 'Home' })).toBeVisible()
  await shot(page, info, 'spaces-07-search')

  // The team's page links to its space.
  await page.goto(`/teams/${team.id}`)
  await page.locator('.page-action').getByRole('link', { name: 'Space', exact: true }).click()
  await expect(page.getByRole('heading', { name: team.name, level: 1 })).toBeVisible()

  // Approvals: the member asks the owner to sign off an item.
  const ma = await api(baseURL!, member, password)
  const list = await oa.call('POST', `/spaces/${space.id}/lists`, { title: 'Contracts' })
  const item = await ma.call('POST', `/spaces/${space.id}/lists/${list.id}/items`, { data: { title: 'Berth lease' } })
  await ma.call('POST', `/spaces/${space.id}/signoffs`, { target: 'item', targetId: item.id, containerId: list.id, approvers: [o.id], mode: 'any', message: 'Please sign' })
  await page.goto('/spaces/approvals')
  const ap = page.getByRole('article', { name: 'Sign off Berth lease' })
  await expect(ap).toBeVisible()
  await expect(ap.getByText('Please sign')).toBeVisible()
  await shot(page, info, 'spaces-08-approvals')
  await ap.getByLabel('Comment on Berth lease').fill('Looks right')
  await ap.getByRole('button', { name: 'Approve' }).click()
  await expect(ap.getByText('Approved', { exact: true })).toBeVisible()
  await shot(page, info, 'spaces-09-approved')

  // The reader: Spaces is in the menu (given the space), read only.
  const rctx = await browser.newContext()
  const rp = await rctx.newPage()
  await signIn(rp, reader, password)
  await signedIn(rp)
  expect(await inLauncher(rp, 'Spaces')).toBe(true)
  await rp.goto(`/spaces/${space.slug}`)
  await expect(rp.getByRole('heading', { name: team.name, level: 1 })).toBeVisible()
  const rn = await nav(rp, 'Space')
  await expect(rn.getByRole('link', { name: 'Contents' })).toBeVisible()
  await expect(rn.getByRole('link', { name: 'Settings' })).toHaveCount(0)
  await expect(rn.getByRole('link', { name: 'New table' })).toHaveCount(0)
  await shot(rp, info, 'spaces-10-reader')

  // The reader's Files: the space under Spaces (viewers too since step
  // S5), opening its library, read only; a file's Sharing section says
  // who reaches it through the space.
  await uploadFile(baseURL!, owner, `/${team.name}/Berths.txt`, Buffer.from('Berth list'))
  await rp.goto('/files/spaces')
  const spaces = rp.getByRole('list', { name: 'Spaces' })
  await expect(spaces.getByRole('listitem').filter({ hasText: team.name })).toContainText('Can view')
  await shot(rp, info, 'spaces-11-files-spaces')
  await spaces.getByRole('link', { name: team.name, exact: true }).click()
  await expect(rp.getByRole('button', { name: 'Actions for Berths.txt' })).toBeVisible()
  const details = await openDetails(rp, 'Berths.txt')
  const who = (await section(details, 'Sharing')).getByRole('list', { name: 'People with access' })
  await expect(who.getByRole('listitem').filter({ hasText: 'Rita Reader' })).toContainText(`Through the space ${team.name}`)
  await expect(who.getByRole('listitem').filter({ hasText: 'Rita Reader' })).toContainText('Can view')
  await expect(who.getByRole('listitem').filter({ hasText: team.name }).filter({ hasText: 'Team owners and admins' })).toContainText('Can manage')
  await shot(rp, info, 'spaces-12-library-access')
  await rctx.close()
  await oa.dispose()
  await ma.dispose()
})

// Someone in no space yet: Files' Spaces says so and offers New space, and
// the space made there opens at once (the app menu is read again: Spaces
// is in it only for people in a space). Back in Spaces, it is listed and
// New space is in the header.
test('spaces: none yet, New space from Files', async ({ page, baseURL }, info) => {
  const fresh = unique(info, 'se')
  await makeUser(baseURL!, fresh, { displayName: 'Esme Empty' })
  await signIn(page, fresh, password)
  await signedIn(page)
  expect(await inLauncher(page, 'Spaces')).toBe(false)
  // Spaces open to everyone that other tests made are listed for anyone,
  // so the list is held empty here, as on a server with none.
  const list = '**/api/v1/spaces/in-files'
  await page.route(list, (r) => r.fulfill({ json: { spaces: [] } }))
  await page.goto('/files/spaces')
  const empty = page.locator('.empty', { hasText: 'No spaces yet' })
  await expect(empty).toBeVisible()
  await shot(page, info, 'spaces-00-none')
  await empty.getByRole('button', { name: 'New space' }).click()
  const d = page.getByRole('dialog', { name: 'New space' })
  await d.getByLabel('Name').fill(`First ${fresh}`)
  await d.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { name: `First ${fresh}`, level: 1 })).toBeVisible()
  await page.unroute(list)
  expect(await inLauncher(page, 'Spaces')).toBe(true)
  await page.goto('/spaces')
  await expect(page.locator('.space-card', { hasText: `First ${fresh}` })).toBeVisible()
  await expect(page.locator('.page-action').getByRole('button', { name: 'New space' })).toBeVisible()
})
