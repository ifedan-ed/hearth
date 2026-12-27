// The bell follows what is done to a person's notifications elsewhere (a
// phone, another tab): read or cleared there, an open tab's list and
// count change at once, and a tab whose live stream died while it slept
// catches up when it wakes. The other device is the API's session here.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, makeUser, password, signIn, signedIn, unique } from './helpers'

type Note = { id: number, subject: string, readAt?: string }

// notify gives the person n notifications (added to n groups).
async function notify(baseURL: string, info: TestInfo, user: number, n: number) {
  const admin = await api(baseURL, 'admin', adminPassword())
  const groupIds: number[] = []
  for (let i = 0; i < n; i++) groupIds.push((await admin.call('POST', '/admin/groups', { name: unique(info, `Bell ${i} `) })).id)
  await admin.call('PATCH', `/admin/users/${user}`, { groupIds })
  await admin.dispose()
}

const list = (page: Page) => page.getByRole('dialog', { name: 'Notifications' }).getByRole('listitem')
const bell = (page: Page, unread: number) => page.getByRole('button', { name: unread ? `Notifications, ${unread} unread` : 'Notifications', exact: true })

// quietStream lets a test cut the page's live stream the way sleep does:
// after window.__quiet() the streams open now stay "open" and say nothing
// more, with no error the page could hear.
async function quietStream(page: Page) {
  await page.addInitScript(() => {
    const quiet = new WeakSet<EventSource>()
    const open = new Set<EventSource>()
    window.EventSource = class extends EventSource {
      constructor(url: string | URL, init?: EventSourceInit) {
        super(url, init)
        open.add(this)
      }
      override addEventListener(type: string, f: EventListenerOrEventListenerObject) {
        super.addEventListener(type, (e: Event) => { if (!quiet.has(this)) (f as EventListener)(e) })
      }
    }
    const w = window as unknown as { __quiet: () => void, __drop: () => void }
    w.__quiet = () => open.forEach((s) => quiet.add(s))
    // A closed stream is what the page hears when an answer is not a
    // stream (a 502 while Hearth restarts).
    w.__drop = () => open.forEach((s) => { s.close(); s.onerror?.(new Event('error')) })
  })
}

test('read and cleared elsewhere: the open bell and the count follow at once', async ({ page, context, baseURL }, info) => {
  const who = unique(info, 'bs')
  const u = await makeUser(baseURL!, who)
  await notify(baseURL!, info, u.id, 3)
  await signIn(page, who, password)
  await signedIn(page)
  // Another tab of the same browser, its bell closed.
  const closed = await context.newPage()
  await closed.goto('/')
  await expect(bell(closed, 3)).toBeVisible()
  await bell(page, 3).click()
  await expect(list(page)).toHaveCount(3)

  const phone = await api(baseURL!, who, password)
  const notes = (await phone.call('GET', '/notifications')).items as Note[]
  await phone.call('POST', '/notifications/read', { id: notes[0].id })
  await expect(list(page).and(page.locator('.unread'))).toHaveCount(2)
  await expect(bell(closed, 2)).toBeVisible()
  await phone.call('DELETE', `/notifications?through=${notes[0].id}`)
  await expect(page.getByText('No notifications')).toBeVisible()
  await expect(bell(page, 0)).toBeVisible()
  await expect(bell(closed, 0)).toBeVisible()
  await phone.dispose()
})

test('a tab that slept through it catches up as it wakes, its bell open', async ({ page, baseURL }, info) => {
  const who = unique(info, 'bz')
  const u = await makeUser(baseURL!, who)
  await notify(baseURL!, info, u.id, 2)
  await quietStream(page)
  await page.clock.install()
  await signIn(page, who, password)
  await signedIn(page)
  await bell(page, 2).click()
  await expect(list(page)).toHaveCount(2)

  await page.evaluate(() => (window as unknown as { __quiet: () => void }).__quiet())
  const phone = await api(baseURL!, who, password)
  await phone.call('DELETE', '/notifications')
  await phone.dispose()
  // Asleep for ten minutes, then looked at again.
  await page.clock.fastForward('10:00')
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await expect(page.getByText('No notifications')).toBeVisible()
  await expect(bell(page, 0)).toBeVisible()
})

test('a stream that dropped and came back: the open bell reads its list again', async ({ page, baseURL }, info) => {
  const who = unique(info, 'bd')
  const u = await makeUser(baseURL!, who)
  await notify(baseURL!, info, u.id, 2)
  await quietStream(page)
  await signIn(page, who, password)
  await signedIn(page)
  await bell(page, 2).click()
  await expect(list(page)).toHaveCount(2)
  await page.evaluate(() => (window as unknown as { __quiet: () => void }).__quiet())
  const phone = await api(baseURL!, who, password)
  await phone.call('DELETE', '/notifications')
  // The server ends the stream (a deploy): the browser opens another.
  await page.evaluate(() => (window as unknown as { __drop: () => void }).__drop())
  await expect(bell(page, 0)).toBeVisible()
  await expect(page.getByText('No notifications')).toBeVisible()
  await phone.dispose()
})

// The row of pages is not in the header's menus, which every page fetches:
// it comes when the bell is opened.
test('more notifications than a page: the pages come with the open bell', async ({ page, baseURL }, info) => {
  const who = unique(info, 'bp')
  const u = await makeUser(baseURL!, who)
  await notify(baseURL!, info, u.id, 52)
  await signIn(page, who, password)
  await signedIn(page)
  const pagers: string[] = []
  page.on('request', (r) => { if (/\/assets\/pager-/.test(r.url())) pagers.push(r.url()) })
  const menus = page.waitForResponse((r) => /\/assets\/menus-.*\.js$/.test(r.url()))
  await page.goto('/')
  await menus
  expect(pagers).toEqual([])
  await bell(page, 52).click()
  await expect(list(page)).toHaveCount(50)
  const pages = page.getByRole('navigation', { name: 'Pages' })
  await pages.getByRole('button', { name: 'Next' }).click()
  await expect(list(page)).toHaveCount(2)
  await expect(pages.getByText('Page 2')).toBeVisible()
  await pages.getByRole('button', { name: 'Previous' }).click()
  await expect(list(page)).toHaveCount(50)
})
