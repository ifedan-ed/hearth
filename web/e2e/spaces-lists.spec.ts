// Spaces' lists in the browser, at desktop and phone width: a list made from
// the Tasks template, columns of several kinds, items added (the Tables
// grid's New row) and edited in Spaces' sidebar, a view with a filter and
// grouping, an item's own permissions, a form a reader fills in (seeing
// only their own answer), and content approval decided in Spaces,
// Approvals.
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique } from './helpers'

// asUser opens a second browser signed in as someone else.
async function asUser(browser: import('@playwright/test').Browser, login: string, info: import('@playwright/test').TestInfo) {
  const u = info.project.use
  const ctx = await browser.newContext({ viewport: u.viewport, isMobile: u.isMobile, hasTouch: u.hasTouch, userAgent: u.userAgent, deviceScaleFactor: u.deviceScaleFactor })
  const p = await ctx.newPage()
  await signIn(p, login, password)
  await signedIn(p)
  return { p, close: () => ctx.close() }
}

// toast waits for a short note after an action.
const toast = (page: Page, text: string) => expect(page.getByRole('status').getByText(text)).toBeVisible()

test('lists: columns, items, views, item permissions, forms and approval', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const owner = unique(info, 'lo')
  const editor = unique(info, 'le')
  const reader = unique(info, 'lr')
  const ownerU = await makeUser(baseURL!, owner, { displayName: 'Olga Owner' })
  const editorU = await makeUser(baseURL!, editor, { displayName: 'Ed Editor' })
  const readerU = await makeUser(baseURL!, reader, { displayName: 'Rita Reader' })
  void ownerU

  // A team (so its space), the editor in it, the reader given read.
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: unique(info, 'Works') })).team
  await o.call('PUT', `/teams/${team.id}/members/${editorU.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const perms = await o.call('GET', `/spaces/${space.id}/permissions?kind=space&object=${space.id}`)
  await o.call('PUT', `/spaces/${space.id}/permissions`, { object: { kind: 'space', id: space.id },
    grants: [...perms.grants, { kind: 'user', id: readerU.id, level: 'read' }] })

  // The owner opens the space from the app menu and makes a Tasks list.
  await signIn(page, owner, password)
  await signedIn(page)
  await openApp(page, 'Spaces')
  await page.locator('.space-card', { hasText: space.title }).click()
  await expect(page.getByRole('heading', { level: 1, name: space.title })).toBeVisible()
  await (await nav(page, 'Space')).getByRole('link', { name: 'Contents' }).click()
  await page.getByRole('button', { name: 'New', exact: true }).click()
  await page.getByRole('menuitem', { name: 'List' }).click()
  const nl = page.getByRole('dialog', { name: 'New list' })
  await nl.getByLabel('Name').fill('Jobs')
  await nl.getByLabel('Template').selectOption('tasks')
  await shot(page, info, 'spaces-list-01-new')
  await nl.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 2, name: 'Jobs' })).toBeVisible()
  // The title stays one line beside its actions (Form, the alert bell,
  // settings): on a phone they wrap under it, never squeeze it to a
  // letter a line ("J o b s").
  const titleBox = (await page.getByRole('heading', { level: 2, name: 'Jobs' }).boundingBox())!
  expect(titleBox.height).toBeLessThan(40)
  // The list's items are the Tables grid (a card per item on a phone).
  const grid = page.getByRole('grid', { name: isPhone(info) ? 'Jobs rows' : 'Jobs', exact: true })
  const rows = isPhone(info) ? grid.getByRole('row') : grid.locator('.tg-row[aria-rowindex]')
  await expect(grid).toBeVisible()
  await expect(rows).toHaveCount(0)

  // Columns: a number, a choice and a calculated one (the template gave
  // status, priority, a person and a date).
  const addColumn = async (name: string, type: string, fill?: (d: import('@playwright/test').Locator) => Promise<void>) => {
    await page.getByRole('button', { name: 'Table menu' }).click()
    await page.getByRole('menuitem', { name: 'Add column' }).click()
    const d = page.getByRole('dialog', { name: 'Add column' })
    await d.getByLabel('Name').fill(name)
    await d.getByLabel('Type').selectOption({ label: type })
    await fill?.(d)
    await d.getByRole('button', { name: 'Add' }).click()
    await expect(d).toBeHidden()
  }
  await addColumn('Hours', 'Number')
  await addColumn('Area', 'Choice', (d) => d.getByLabel('Choices, one per line').fill('Inside\nOutside'))
  await addColumn('Cost', 'Calculated', async (d) => {
    await d.getByLabel('Formula').fill('[Hours] * 50')
    await d.getByLabel('The result is').selectOption('number')
    await shot(page, info, 'spaces-list-02-column')
  })

  // Items.
  const newItem = async (title: string, hours: string, area: string, assign?: string) => {
    await page.getByRole('button', { name: 'New row' }).click()
    const d = isPhone(info) ? page.getByRole('dialog', { name: 'New row' }) : page.getByRole('complementary', { name: 'Row' })
    await d.getByLabel(/^Title/).fill(title)
    await d.getByLabel('Hours').fill(hours)
    await d.getByLabel('Area').selectOption(area)
    await d.getByLabel('Status').selectOption('In progress')
    await d.getByLabel('Due date').fill('2026-12-01')
    if (assign) {
      await d.getByLabel('Assigned to').fill(assign)
      await d.getByRole('listbox', { name: 'People for Assigned to' }).getByRole('option').first().click()
    }
    if (title === 'Fix boiler') await shot(page, info, 'spaces-list-03-new-item')
    await d.getByRole('button', { name: 'Add' }).click()
    await expect(d).toBeHidden()
  }
  await newItem('Fix boiler', '3', 'Inside', 'Olga')
  await newItem('Paint fence', '5', 'Outside')
  await newItem('Sweep yard', '2', 'Outside')
  await expect(rows).toHaveCount(3)
  await shot(page, info, 'spaces-list-04-grid')
  // openItem opens an item in Spaces' sidebar: its card on a phone, the
  // row's open button on a computer.
  const openItem = async (title: string) => {
    if (isPhone(info)) return rows.filter({ hasText: title }).click()
    await rows.filter({ hasText: title }).hover()
    await grid.getByRole('button', { name: `Open ${title}` }).click()
  }

  // Edit an item in its sidebar; its earlier version is kept.
  await openItem('Fix boiler')
  const side = page.getByRole('complementary', { name: 'Item' })
  await expect(side.getByLabel('Hours')).toHaveValue('3')
  await side.getByLabel('Hours').fill('4')
  await side.getByRole('button', { name: 'Save' }).click()
  await toast(page, 'Saved')
  await expect(side.getByText('Version 2')).toBeVisible()
  await expect(side.getByText('200')).toBeVisible()
  await shot(page, info, 'spaces-list-05-item')
  await side.getByRole('tab', { name: 'Versions' }).click()
  await expect(side.getByText('Version 1')).toBeVisible()
  await shot(page, info, 'spaces-list-06-versions')

  // The item gets permissions of its own.
  await side.getByRole('button', { name: 'Item permissions' }).click()
  const pd = page.getByRole('dialog', { name: 'Permissions: Fix boiler' })
  await pd.getByRole('button', { name: 'Stop inheriting permissions' }).click()
  await expect(pd.getByText('has its own permissions')).toBeVisible()
  await shot(page, info, 'spaces-list-07-item-permissions')
  await pd.getByRole('button', { name: 'Close' }).click()
  await side.getByRole('button', { name: 'Close sidebar' }).click()
  await expect(grid.getByRole('img', { name: 'Own permissions' })).toHaveCount(1)

  // A view: more than 2.5 hours, grouped by area, kept for everyone.
  await page.getByRole('button', { name: /^Filter/ }).click()
  const fd = page.getByRole('dialog', { name: 'Filter' })
  await fd.getByRole('button', { name: 'Add filter' }).click()
  await fd.getByLabel('Column', { exact: true }).selectOption({ label: 'Hours' })
  await fd.getByLabel('Condition', { exact: true }).selectOption('gt')
  await fd.getByLabel('Value', { exact: true }).fill('2.5')
  await shot(page, info, 'spaces-list-08-view')
  await fd.getByRole('button', { name: 'Apply' }).click()
  await expect(rows).toHaveCount(2)
  if (!isPhone(info)) {
    await page.getByRole('button', { name: 'Group' }).click()
    await page.getByRole('menuitemcheckbox', { name: 'Area' }).click()
  }
  // Any load of the list's first window without a view is held back a
  // moment, so an answer started before the new view's would arrive
  // after it: the grid must still show the new view (a slow, stale
  // answer once won).
  const stale = /\/tables\/\d+\/rows\?limit=200$/
  await page.route(stale, async (r) => { await new Promise((ok) => setTimeout(ok, 1500)); await r.continue() })
  await page.getByRole('button', { name: 'Table menu' }).click()
  await page.getByRole('menuitem', { name: 'Save as a new view' }).click()
  const vd = page.getByRole('dialog', { name: 'New view' })
  await vd.getByLabel('Name').fill('Long jobs')
  await vd.getByLabel('Everyone sees it').check()
  await vd.getByRole('button', { name: 'Save' }).click()
  await expect(vd).toBeHidden()
  await expect(rows).toHaveCount(2)
  if (!isPhone(info)) {
    await expect(grid.locator('.tg-group', { hasText: 'Inside' })).toBeVisible()
    await expect(grid.locator('.tg-group', { hasText: 'Outside' })).toBeVisible()
  }
  await expect(grid.getByText('Sweep yard')).toHaveCount(0)
  await page.waitForTimeout(2000)
  await expect(rows).toHaveCount(2)
  await page.unroute(stale)
  await shot(page, info, 'spaces-list-09-grouped')

  // List settings.
  await page.getByRole('button', { name: 'List settings' }).click()
  await expect(page.getByRole('dialog', { name: 'List settings' }).getByRole('list', { name: 'Columns' })).toBeVisible()
  await shot(page, info, 'spaces-list-10-settings')
  // Items were opened before: a column moved here moves in this list too.
  const order = () => page.getByRole('dialog', { name: 'List settings' }).getByRole('list', { name: 'Columns' }).locator('.list-title').allTextContents()
  const was = await order()
  const at = was.indexOf('Hours')
  expect(at).toBeGreaterThan(0)
  await page.getByRole('button', { name: 'Move Hours up' }).click()
  await expect.poll(async () => (await order()).indexOf('Hours')).toBe(at - 1)
  await page.getByRole('button', { name: 'Move Hours down' }).click()
  await expect.poll(order).toEqual(was)
  await page.getByRole('dialog', { name: 'List settings' }).getByRole('button', { name: 'Close' }).click()

  // A form: the reader answers and sees only their own answer.
  const form = await o.call('POST', `/spaces/${space.id}/lists`, { title: 'Feedback', template: 'form', allowSubmit: true, itemRead: 'own',
    form: { intro: 'How did the works go?', thanks: 'Thanks for telling us' } })
  await o.call('POST', `/spaces/${space.id}/columns`, { listId: form.id, title: 'Verdict', kind: 'choice', required: true, settings: { choices: ['Good', 'Bad'] } })
  await o.call('POST', `/spaces/${space.id}/lists/${form.id}/items`, { data: { title: 'Owner says', verdict: 'Good' } })
  const r = await asUser(browser, reader, info)
  await r.p.goto(`/spaces/${space.slug}/lists/${form.id}/form`)
  await expect(r.p.getByText('How did the works go?')).toBeVisible()
  await r.p.getByLabel(/^Title/).fill('Rita says')
  await r.p.getByLabel(/^Verdict/).selectOption('Bad')
  await shot(r.p, info, 'spaces-list-11-form')
  await r.p.getByRole('button', { name: 'Submit' }).click()
  await expect(r.p.getByText('Thanks for telling us')).toBeVisible()
  await shot(r.p, info, 'spaces-list-12-form-sent')
  await r.p.getByRole('link', { name: 'Answers' }).click()
  const readerRows = (p: Page, title: string) => isPhone(info)
    ? p.getByRole('grid', { name: `${title} rows` }).getByRole('row')
    : p.getByRole('grid', { name: title, exact: true }).locator('.tg-row[aria-rowindex]')
  await expect(readerRows(r.p, 'Feedback')).toHaveCount(1)
  await expect(r.p.getByText('Owner says')).toHaveCount(0)
  await shot(r.p, info, 'spaces-list-13-own-answers')

  // Content approval: the editor's notice waits; the owner approves it in
  // Spaces, Approvals; then the reader sees it.
  const notices = await o.call('POST', `/spaces/${space.id}/lists`, { title: 'Notices', contentApproval: true })
  const e = await api(baseURL!, editor, password)
  await e.call('POST', `/spaces/${space.id}/lists/${notices.id}/items`, { data: { title: 'Water off Monday' } })
  await e.dispose()
  await r.p.goto(`/spaces/${space.slug}/lists/${notices.id}`)
  await expect(r.p.getByRole('heading', { level: 2, name: 'Notices' })).toBeVisible()
  await expect(readerRows(r.p, 'Notices')).toHaveCount(0)
  await page.goto('/spaces/approvals')
  const ap = page.getByRole('article', { name: 'Approve Water off Monday' })
  await expect(ap).toBeVisible()
  await shot(page, info, 'spaces-list-14-approvals')
  await ap.getByRole('button', { name: 'Approve' }).click()
  await toast(page, 'Approved')
  await r.p.reload()
  await expect(readerRows(r.p, 'Notices')).toHaveCount(1)
  await expect(r.p.getByText('Water off Monday').first()).toBeAttached()
  await shot(r.p, info, 'spaces-list-15-approved')
  await r.close()
  await o.dispose()
})

test('an item whose approval was withdrawn is sent again', async ({ page, baseURL }, info) => {
  const owner = unique(info, 'wo')
  const editor = unique(info, 'we')
  await makeUser(baseURL!, owner, { displayName: 'Olga Owner' })
  const editorU = await makeUser(baseURL!, editor, { displayName: 'Ed Editor' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Again ${owner}` })).team
  await o.call('PUT', `/teams/${team.id}/members/${editorU.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const list = await o.call('POST', `/spaces/${space.id}/lists`, { title: 'Notices', contentApproval: true })
  const e = await api(baseURL!, editor, password)
  const item = await e.call('POST', `/spaces/${space.id}/lists/${list.id}/items`, { data: { title: 'Water off Monday' } })
  const asked = (await o.call('GET', '/space-approvals')).approvals as { id: number }[]
  await e.call('POST', `/space-approvals/${asked[0].id}/cancel`)

  await signIn(page, editor, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/lists/${list.id}?item=${item.id}`)
  const side = page.getByRole('complementary', { name: 'Item' })
  await expect(side.getByText('Not submitted')).toBeVisible()
  await shot(page, info, 'spaces-list-16-not-submitted')
  await side.getByRole('button', { name: 'Submit for approval' }).click()
  await expect(side.getByText('Waiting for approval')).toBeVisible()
  await expect(side.getByRole('button', { name: 'Save' })).toBeVisible()
  await e.dispose()
  await o.dispose()
})
