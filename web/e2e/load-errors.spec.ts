// A screen whose first read fails says so and offers Try again, which
// brings it: it does not say Loading for ever (ui/waiting.tsx).
import { expect, test, type Locator, type Page } from '@playwright/test'
import { adminPassword, fillSignIn, makeUser, password, shotThemes, signIn, signedIn, unique } from './helpers'

const failed = 'Hearth could not load this just now'

async function fails(page: Page, at: string, asked: string, there: Locator) {
  await page.route(asked, (r) => r.fulfill({ status: 500, json: { code: 'internal', message: 'No' } }))
  await page.goto(at)
  const says = page.getByText(failed).first()
  await expect(says, at).toBeVisible()
  await expect(there, at).toHaveCount(0)
  await page.unroute(asked)
  await page.getByRole('button', { name: 'Try again' }).first().click()
  await expect(there.first(), at).toBeVisible()
  await expect(page.getByText(failed), at).toHaveCount(0)
}

test('a person\'s screens that could not load say so, and Try again brings them', async ({ page, baseURL }, info) => {
  const name = unique(info, 'lderr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await fails(page, '/settings/devices', '**/api/v1/security/devices', page.getByText('No devices'))
  await fails(page, '/spaces', '**/api/v1/spaces/news?*', page.getByText('No news yet.'))
  // The bell's list, open over any page.
  await page.route('**/api/v1/notifications?*', (r) => r.abort())
  await page.goto('/files')
  await page.getByRole('button', { name: /^Notifications/ }).click()
  const bell = page.getByRole('dialog', { name: 'Notifications' })
  await expect(bell.getByText(failed)).toBeVisible()
  await shotThemes(page, info, 'load-errors-bell')
  await page.unroute('**/api/v1/notifications?*')
  await bell.getByRole('button', { name: 'Try again' }).click()
  await expect(bell.getByText('No notifications')).toBeVisible()
})

test('Administration\'s lists that could not load say so, and Try again brings them', async ({ page }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await fails(page, '/admin/users', '**/api/v1/admin/users?*', page.locator('.list-title'))
  await fails(page, '/admin/security', '**/api/v1/admin/security', page.getByRole('button', { name: 'Regulated preset' }))
  // A refusal has the server's own words.
  await page.route('**/api/v1/admin/groups', (r) => r.fulfill({ status: 403, json: { code: 'forbidden', message: 'Not yours to see' } }))
  await page.goto('/admin/groups')
  await expect(page.getByText('Not yours to see')).toBeVisible()
  await shotThemes(page, info, 'load-errors-groups')
})

// Every other place whose first read may fail: it said why and nothing
// else, or (Teams) went on loading for ever.
async function each(page: Page, places: [at: string, asked: string][]) {
  for (const [at, asked] of places) {
    await page.route(asked, (r) => r.fulfill({ status: 502, contentType: 'text/html', body: '' }))
    await page.goto(at)
    await expect.soft(page.getByText(failed).first(), at).toBeVisible()
    await page.unroute(asked)
    const again = page.getByRole('button', { name: 'Try again' })
    // A page of two parts has two.
    for (let n = await again.count(); n > 0; n--) {
      await again.first().click()
      await expect.soft(again, at).toHaveCount(n - 1)
    }
    await expect.soft(page.getByText(failed), at).toHaveCount(0)
  }
}

test('the apps and Settings offer Try again', async ({ page, baseURL }, info) => {
  const name = unique(info, 'lderr')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await each(page, [
    ['/calendar', '**/api/v1/pim/collections'], ['/contacts', '**/api/v1/contacts?*'], ['/tasks', '**/api/v1/tasks/lists'], ['/deck', '**/api/v1/deck/boards'],
    ['/deck/upcoming', '**/api/v1/deck/upcoming'], ['/notes', '**/api/v1/notes/notebooks'], ['/notes/tags', '**/api/v1/notes/tags'], ['/pdf', '**/api/v1/pdf/recent*'],
    ['/pdf/signing/new', '**/api/v1/files/list*'], ['/files', '**/api/v1/files/list*'], ['/photos', '**/api/v1/photos/**'], ['/settings/tasks', '**/api/v1/tasks/settings'],
    ['/contacts/duplicates', '**/api/v1/contacts/duplicates'],
    ['/teams', '**/api/v1/teams'], ['/tables', '**/api/v1/tables'], ['/forms', '**/api/v1/forms'],
    ['/meetings', '**/api/v1/meetings/coming*'], ['/files/recent', '**/api/v1/files/recent*'], ['/files/favourites', '**/api/v1/files/favourites*'],
    ['/files/tags', '**/api/v1/tags'], ['/files/trash', '**/api/v1/trash*'], ['/files/shared', '**/api/v1/shares/**'],
    ['/files/spaces', '**/api/v1/spaces/in-files'], ['/files/library', '**/api/v1/reader/library*'], ['/files/to-sign', '**/api/v1/pdf/to-sign'],
    ['/pdf/signing', '**/api/v1/signing/inbox'], ['/pdf/signing/sent', '**/api/v1/signing/requests*'], ['/pdf/signing/signatures', '**/api/v1/signing/marks'],
    ['/pdf/signing/certificates', '**/api/v1/signing/certificates'],
    ['/settings/copilot', '**/api/v1/me/copilot'], ['/settings/dictate', '**/api/v1/me/dictate'], ['/settings/references', '**/api/v1/me/references'],
    ['/settings/servers', '**/api/v1/server-contacts*'], ['/settings/files', '**/api/v1/me/share-settings'], ['/settings/search', '**/api/v1/me/index'],
  ])
})

test('Administration offers Try again', async ({ page }) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await each(page, [
    ['/admin/system', '**/api/v1/admin/system'], ['/admin/apps', '**/api/v1/admin/apps'], ['/admin/mail-server', '**/api/v1/admin/mail-server'],
    ['/admin/meetings', '**/api/v1/admin/meetings'], ['/admin/files', '**/api/v1/admin/files/**'], ['/admin/scan', '**/api/v1/admin/scan'],
    ['/admin/archives', '**/api/v1/admin/archives'], ['/admin/profile-signing', '**/api/v1/admin/profile-signing'], ['/admin/index', '**/api/v1/admin/index'],
    ['/admin/talk', '**/api/v1/talk/media'], ['/admin/typst-packages', '**/api/v1/admin/typst/packages'], ['/admin/digest', '**/api/v1/admin/digest'],
    ['/admin/signing', '**/api/v1/admin/signing'], ['/admin/dictate', '**/api/v1/admin/dictate'], ['/admin/reader', '**/api/v1/admin/reader'],
  ])
})

test('a guest is offered nothing the server then refuses', async ({ page, baseURL }, info) => {
  const guest = unique(info, 'lderrg')
  await makeUser(baseURL!, guest, { kind: 'guest' })
  await page.goto('/')
  await fillSignIn(page, guest, password)
  await signedIn(page)
  await page.goto('/search?q=plan')
  await expect(page.getByText('Nothing found for “plan”')).toBeVisible()
  await expect(page.getByText('did not answer')).toHaveCount(0)
  await page.goto('/contacts')
  await expect(page.getByText('No contacts yet')).toBeVisible()
  await expect(page.getByRole('button', { name: 'New address book' })).toHaveCount(0)
  await page.goto('/tasks')
  await expect(page.getByText('No tasks here')).toBeVisible()
  await expect(page.getByRole('button', { name: 'New list' })).toHaveCount(0)
  await page.goto('/settings/tasks')
  await expect(page.getByText("This setting isn't available to this account")).toBeVisible()
})

test('a contact\'s phone number can be removed at phone width', async ({ page, baseURL }, info) => {
  await page.setViewportSize({ width: 390, height: 844 })
  const name = unique(info, 'lderrc')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/contacts/new')
  await page.getByRole('button', { name: 'Add phone' }).click()
  const box = (await page.getByRole('button', { name: 'Remove phone 1' }).boundingBox())!
  expect(box.x + box.width).toBeLessThanOrEqual(390)
})
