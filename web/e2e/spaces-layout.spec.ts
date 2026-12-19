// The same viewport can have room for thirds until the Block settings
// panel opens. The chosen widths must survive the panel and a draft save.
import { expect, test, type Locator } from '@playwright/test'
import { api, isPhone, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

async function checkColumns(grid: Locator, stacked: boolean) {
  const blocks = grid.locator('.pg-blk')
  await expect(blocks).toHaveCount(2)
  const [people, links] = await blocks.evaluateAll((els) => els.map((el) => {
    const { top, bottom, left, right, width } = el.getBoundingClientRect()
    return { top, bottom, left, right, width, overflow: el.scrollWidth - el.clientWidth }
  }))
  expect(Math.max(people.overflow, links.overflow)).toBeLessThanOrEqual(1)
  if (stacked) {
    expect(people.bottom).toBeLessThan(links.top)
    expect(people.left).toBe(links.left)
    expect(people.width).toBe(links.width)
  } else {
    expect(people.top).toBe(links.top)
    expect(people.right).toBeLessThan(links.left)
    expect(links.width).toBeGreaterThan(people.width * 1.9)
  }
}

test('Spaces Pages fits thirds to the available pane when editing and reading', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'layout')
  const name = 'Lena Müller'
  const who = await makeUser(baseURL!, owner, { displayName: name })
  const o = await api(baseURL!, owner, password)
  const team = await o.call('POST', '/teams', { name: unique(info, 'Planning ') })
  const space = await o.call('GET', `/space-of-team/${team.team.id}`)
  const heading = 'Veranstaltungsorganisationsteam'
  const doc = await o.call('POST', `/spaces/${space.id}/pages`, {
    kind: 'page', title: 'Planning contacts', content: { blocks: [
      { id: 'team', kind: 'people', title: heading, span: 1, userIds: [who.id], names: [name] },
      { id: 'links', kind: 'links', title: 'Resources', span: 2, links: [{ title: 'Shared files', url: '/files' }] },
    ] },
  })
  await o.dispose()

  const policy = watchPolicy(page)
  await signIn(page, owner, password)
  await signedIn(page)
  if (!isPhone(info)) await page.setViewportSize({ width: 1100, height: 900 })
  await page.goto(`/spaces/${space.slug}/pages/${doc.id}?edit=1`)
  const grid = page.locator('.pg-grid')
  await expect(grid.getByText(name)).toBeVisible()
  await checkColumns(grid, isPhone(info))
  await grid.getByRole('button', { name: 'Edit block 1' }).click()
  const settings = page.getByRole('complementary', { name: 'Block settings' })
  await settings.getByLabel('Heading').fill(heading + 'leitung')
  await checkColumns(grid, true)
  if (!isPhone(info)) await shotThemes(page, info, 'spaces-layout-settings')
  await settings.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(settings).toBeHidden()
  await checkColumns(grid, isPhone(info))
  await expect(grid.getByLabel('Width of block 1')).toHaveValue('1')
  await expect(grid.getByLabel('Width of block 2')).toHaveValue('2')
  await shotThemes(page, info, 'spaces-layout-editor')

  const discard = page.getByRole('dialog', { name: 'Discard' })
  const cancel = page.getByRole('button', { name: 'Discard changes' })
  await expect.poll(() => page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true)
  if (isPhone(info)) await page.goBack()
  else await cancel.click()
  await discard.getByRole('button', { name: 'Cancel' }).click()
  await expect(discard).toBeHidden()
  await expect(grid.getByRole('heading', { name: heading + 'leitung' })).toBeVisible()

  // On desktop the editor and its separate settings pane are both usable.
  // Holding a save must cover both, including keyboard input.
  if (!isPhone(info)) await grid.getByRole('button', { name: 'Edit block 1' }).click()
  const path = `/api/v1/spaces/${space.id}/pages/${doc.id}`
  let release!: () => void
  const gate = new Promise<void>((ready) => { release = ready })
  await page.route((url) => url.pathname === path, async (route) => {
    await gate
    await route.fulfill({ status: 422, json: { message: 'Draft interrupted' } })
  }, { times: 1 })
  const pending = page.waitForRequest((req) => req.method() === 'PUT' && new URL(req.url()).pathname === path)
  const save = page.getByRole('button', { name: 'Save as draft' })
  const title = page.getByLabel('Title', { exact: true })
  try {
    await save.press('Enter')
    await pending
    await expect(title).toBeDisabled()
    await expect(grid.locator('select:enabled, button:enabled')).toHaveCount(0)
    if (!isPhone(info)) await expect(settings.getByLabel('Heading')).toBeDisabled()
    await expect(cancel).toBeDisabled()
    await page.keyboard.press('Tab')
    await expect(title).not.toBeFocused()
  } finally {
    release()
  }
  await expect(page.getByRole('alert')).toHaveText('Draft interrupted')
  await expect(title).toBeEditable()
  await expect(grid.getByLabel('Width of block 1')).toBeEnabled()
  if (!isPhone(info)) await expect(settings.getByLabel('Heading')).toBeEditable()
  await save.click()
  await expect(page.getByText('Draft, not published')).toBeVisible()
  await expect(page).toHaveURL(`/spaces/${space.slug}/pages/${doc.id}`)
  await page.reload()
  await expect(page.getByText('Draft, not published')).toBeVisible()
  await expect(grid.getByRole('heading', { name: heading + 'leitung' })).toBeVisible()
  await expect(grid.getByRole('link', { name: 'Shared files' })).toHaveAttribute('href', '/files')
  await checkColumns(grid, isPhone(info))
  if (isPhone(info)) {
    await page.setViewportSize({ width: 320, height: 568 })
    await checkColumns(grid, true)
  }
  await page.getByRole('button', { name: 'Edit', exact: true }).click()
  await title.fill('Not for publication')
  await cancel.click()
  await discard.getByRole('button', { name: 'Discard' }).click()
  await expect(page.getByRole('heading', { name: 'Planning contacts', exact: true })).toBeVisible()
  await expect(page.getByText('Draft, not published')).toBeVisible()
  await expect(page).toHaveURL(`/spaces/${space.slug}/pages/${doc.id}`)
  expect(policy).toEqual([])
})
