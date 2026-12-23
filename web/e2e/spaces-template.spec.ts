// Start from a template in a space's settings (internal/spaces uses.go):
// what it will add is listed before anything is pressed, a second time
// adds nothing twice, an edited home page is replaced only when ticked, and
// a space that has it all says so. The navigation links' fields are the
// shared fields. Screenshots spaces-template-*.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

test('a template adds what is missing, once, and leaves an edited home page', async ({ page, baseURL }, info) => {
  const who = unique(info, 'tpl')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const team = (await a.call('POST', '/teams', { name: `Chess ${who}` })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  const lists = async () => ((await a.call('GET', `/spaces/${space.id}/contents`)).lists as { id: number; title: string }[]).map((l) => l.title).sort()
  await signIn(page, who, password)
  await signedIn(page)
  const open = async () => {
    await page.goto(`/spaces/${space.slug}/settings`)
    const s = page.getByRole('region', { name: 'Start from a template' })
    await expect(s.getByLabel('Template')).toBeVisible()
    return s
  }

  // A plain space: everything it adds, and the home page it was made with
  // ticked to be replaced.
  let s = await open()
  await expect(s.getByRole('list', { name: 'Will be added' }).getByRole('listitem')).toHaveText([/Events/, /To do/, /Members/, /How we run the club/, /New members/])
  await expect(s.getByLabel('Replace the home page')).toBeChecked()
  await s.scrollIntoViewIfNeeded()
  await shot(page, info, 'spaces-template-before')
  await s.getByRole('button', { name: 'Add to this space' }).click()
  await expect(page.getByText('Coming up').first()).toBeVisible()
  expect(await lists()).toEqual(['Events', 'Members', 'To do'])

  // Set up: said, with nothing to press.
  s = await open()
  await expect(s.getByRole('status')).toHaveText('This space is set up as: Club')
  await expect(s.getByRole('list', { name: 'Already here, left as it is' }).getByRole('listitem')).toHaveCount(5)
  await expect(s.getByRole('button')).toHaveCount(0)
  await s.scrollIntoViewIfNeeded()
  await shot(page, info, 'spaces-template-done')

  // A list deleted and the home page edited: only that list is offered,
  // and the home page is not ticked.
  const events = ((await a.call('GET', `/spaces/${space.id}/contents`)).lists as { id: number; title: string }[]).find((l) => l.title === 'Events')!
  await a.call('DELETE', `/spaces/${space.id}/lists/${events.id}`)
  const home = (await a.call('GET', `/spaces/${space.id}`)).homePageId as number
  await a.call('PUT', `/spaces/${space.id}/pages/${home}`, { title: 'Home', content: { blocks: [{ id: 'a', kind: 'text', span: 3, text: 'Our own words' }] } })
  await a.call('POST', `/spaces/${space.id}/pages/${home}/publish`, {})
  s = await open()
  await expect(s.getByRole('list', { name: 'Will be added' }).getByRole('listitem')).toHaveText([/Events/])
  await expect(s.getByLabel('Replace the home page')).not.toBeChecked()
  await s.getByRole('button', { name: 'Add what is missing' }).click()
  await expect(s.getByRole('status')).toHaveText('This space is set up as: Club')
  expect(await lists()).toEqual(['Events', 'Members', 'To do'])
  await page.goto(`/spaces/${space.slug}`)
  await expect(page.getByText('Our own words')).toBeVisible()

  // Another template over an edited home page: ticking says what becomes
  // of the page that is there.
  s = await open()
  await s.getByLabel('Template').selectOption('project')
  await expect(s.getByLabel('Replace the home page')).not.toBeChecked()
  await s.getByLabel('Replace the home page').check()
  await expect(s.getByText('stays in its version history')).toBeVisible()
  await a.dispose()
})

test("a space's navigation links are edited in the shared fields", async ({ page, baseURL }, info) => {
  const who = unique(info, 'nvl')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  const space = await a.call('POST', '/spaces', { title: `Links ${who}`, template: 'blank' })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/settings`)
  await page.getByRole('button', { name: 'Add link' }).click()
  const look = (label: string) => page.getByLabel(label, { exact: true }).evaluate((el) => {
    const c = getComputedStyle(el)
    return { height: el.getBoundingClientRect().height, padding: c.paddingLeft, border: c.borderTopWidth, radius: c.borderTopLeftRadius, size: c.fontSize }
  })
  const field = await look('Name')
  expect(await look('Link 1 title')).toEqual(field)
  expect(await look('Link 1 address')).toEqual(field)
  await page.getByLabel('Link 1 address').scrollIntoViewIfNeeded()
  await shot(page, info, 'spaces-nav-links')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
})
