// Administration, Apps (internal/appswitch): the page as it is drawn, the
// question before an app is turned off and an app the server settings turn
// off (the page's answers held, so the drawing is the same whatever this
// run has set up); then real switches: what is left of an app that is off
// for a person, and everything back once it is on. The specs run one at a
// time against one server, and every switch is put back after each test.
// Desktop, phone and iPhone (WebKit). Screenshots apps-*.
import { expect, test, type Page } from '@playwright/test'
import { audit } from './a11y'
import { adminPassword, api, makeUser, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'

type App = { id: string; name: string; on: boolean; why?: string; settings?: string[]; needs?: string[]; with?: string[]; stops?: string[] }

// hold answers the page from the server's own list with `change` made to
// it, and keeps every switch to itself.
async function hold(page: Page, change: (apps: App[]) => void) {
  const sent: string[] = []
  await page.route('**/api/v1/admin/apps', async (r) => {
    const res = await r.fetch()
    const body = await res.json() as { apps: App[] }
    change(body.apps)
    await r.fulfill({ response: res, json: body })
  })
  await page.route('**/api/v1/admin/apps/*', async (r) => {
    sent.push(`${new URL(r.request().url()).pathname.split('/').pop()} ${r.request().postData()}`)
    const res = await page.request.get('/api/v1/admin/apps')
    const body = await res.json() as { apps: App[] }
    change(body.apps)
    for (const a of body.apps) if (['calendar', 'tasks', 'appointments'].includes(a.id)) a.on = false
    for (const a of body.apps) if (['tasks', 'appointments'].includes(a.id)) Object.assign(a, { why: 'needs', needs: ['Calendar'] })
    await r.fulfill({ json: body })
  })
  return sent
}

const byID = (apps: App[], id: string) => apps.find((a) => a.id === id)!

test('admin: the apps, what goes off with one, and one the server settings turn off', async ({ page }, info) => {
  const policy = watchPolicy(page)
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  const sent = await hold(page, (apps) => {
    // As a server with everything but Passwords set up, whatever this run has.
    for (const id of ['talk', 'pdf', 'office', 'copilot']) Object.assign(byID(apps, id), { on: true, why: undefined, settings: undefined })
    Object.assign(byID(apps, 'passwords'), { on: false, why: 'setup', settings: ['VAULTWARDEN_URL'], stops: undefined })
    Object.assign(byID(apps, 'deck'), { on: false, why: 'server', settings: ['APPS_OFF'], stops: undefined })
  })
  await page.goto('/admin/apps')
  await expect(page.getByRole('heading', { name: 'Apps', level: 1 })).toBeVisible()
  await expect(page.getByRole('main').getByText('Always on')).toHaveCount(1)
  await expect(page.getByRole('switch', { name: 'Notes' })).toBeChecked()
  await expect(page.getByText('Tasks and Appointments need it')).toBeVisible()

  // The server settings win: read-only, with the setting's name.
  await expect(page.getByRole('switch', { name: 'Deck' })).toBeDisabled()
  await expect(page.getByText('Turned off in the server settings: APPS_OFF')).toBeVisible()
  // Not set up: no switch, the setting that would.
  await expect(page.getByText('VAULTWARDEN_URL')).toBeVisible()
  await expect(page.getByRole('switch', { name: 'Passwords' })).toHaveCount(0)
  const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(over).toBeLessThanOrEqual(0)
  await shotThemes(page, info, 'apps-1')

  // Turning one off asks first, with what goes with it.
  await page.getByRole('switch', { name: 'Calendar' }).click()
  const dialog = page.getByRole('dialog', { name: 'Turn off Calendar' })
  await expect(dialog.getByRole('listitem').filter({ hasText: /^(Tasks|Appointments)$/ })).toHaveCount(2)
  await expect(dialog.getByText('Calendars stop syncing with phones and other programs')).toBeVisible()
  await expect(dialog.getByText('Booking pages and polls say they are not available')).toBeVisible()
  await expect(dialog.getByText('Reminders and mail due while it is off are not sent later')).toBeVisible()
  await shotThemes(page, info, 'apps-2-dependants')
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByRole('switch', { name: 'Calendar' })).toBeChecked()
  expect(sent).toEqual([])

  await page.getByRole('switch', { name: 'Calendar' }).click()
  await dialog.getByRole('button', { name: 'Turn off' }).click()
  await expect(dialog).toBeHidden()
  expect(sent).toEqual(['calendar {"on":false}'])
  await expect(page.getByRole('switch', { name: 'Calendar' })).not.toBeChecked()
  await expect(page.getByRole('switch', { name: 'Tasks' })).toBeDisabled()
  await expect(page.getByText('Needs Calendar')).toHaveCount(2)
  await shotThemes(page, info, 'apps-3-off')
  expect(policy).toEqual([])
  // The checks come after the pictures, on this page's own parts (the
  // header has its own specs).
  expect((await audit(page, info, 'apps', [], '.app-content')).fresh).toEqual([])
  await page.getByRole('switch', { name: 'Notes' }).click()
  await expect(page.getByRole('dialog', { name: 'Turn off Notes' })).toBeVisible()
  expect((await audit(page, info, 'apps-dialog', [], 'dialog[open]')).fresh).toEqual([])
})

// Real switches, put back whatever happened.
test.describe('an app that is off', () => {
  const used = ['deck', 'calendar', 'reader']
  test.afterEach(async ({ baseURL }) => {
    const admin = await api(baseURL!, 'admin', adminPassword())
    for (const id of used) await admin.call('PUT', `/admin/apps/${id}`, { on: true })
    await admin.dispose()
  })

  test('is gone for people, says so at its address, and comes back whole', async ({ page, baseURL }, info) => {
    const policy = watchPolicy(page)
    const login = unique(info, 'offered')
    await makeUser(baseURL!, login)
    const me = await api(baseURL!, login, password)
    const board = await me.call('POST', '/deck/boards', { title: 'Garden plan', color: '#31CC7C' }) as { id: number }
    const admin = await api(baseURL!, 'admin', adminPassword())
    for (const id of used) await admin.call('PUT', `/admin/apps/${id}`, { on: false })

    await signIn(page, login, password)
    await signedIn(page)
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    const launcher = page.getByRole('dialog', { name: 'Apps' })
    await expect(launcher.getByRole('link', { name: 'Notes', exact: true })).toBeVisible()
    const all = launcher.getByRole('button', { name: 'All apps' })
    if (await all.isVisible()) await all.click()
    for (const name of ['Deck', 'Calendar', 'Tasks', 'Appointments']) await expect(launcher.getByRole('link', { name, exact: true })).toHaveCount(0)
    await page.keyboard.press('Escape')

    await page.goto(`/deck/board/${board.id}`)
    await expect(page.getByRole('heading', { name: 'Deck is turned off on this server' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Switch account' })).toHaveCount(0)
    expect((await audit(page, info, 'app-off', [], '[data-no-access]')).fresh).toEqual([])
    await shotThemes(page, info, 'apps-4-address')
    const refused = await page.request.get('/api/v1/deck/boards')
    expect([refused.status(), (await refused.json()).code]).toEqual([403, 'app_off'])
    await page.goto('/files/library')
    await expect(page.getByRole('link', { name: 'Library' })).toHaveCount(0)
    // Settings: no section of an app that is off.
    await page.goto('/settings/tasks')
    await expect(page.getByText("This setting isn't available to this account")).toBeVisible()
    // Somebody outside, behind a booking page's link.
    await page.goto('/p/book/any')
    await expect(page.getByRole('heading', { name: 'This page is not available' })).toBeVisible()
    await shotThemes(page, info, 'apps-5-outside')

    for (const id of used) await admin.call('PUT', `/admin/apps/${id}`, { on: true })
    await page.goto(`/deck/board/${board.id}`)
    await expect(page.getByRole('heading', { name: 'Garden plan' })).toBeVisible()
    await me.dispose()
    await admin.dispose()
    expect(policy).toEqual([])
  })
})
