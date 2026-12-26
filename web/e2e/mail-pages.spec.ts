// Mail's list by pages (web/src/screens/mail/MessageList.tsx, ui/pager): a
// folder of 120 conversations is three pages with Previous, Next and the
// range; a conversation opened and closed leaves the list at its page and
// place; j goes on to the next page; a page deleted whole brings up the one
// before; a search finds past its first page. In a folder of the test's own
// on the throwaway mail server, taken away after.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, nav, password, shotThemes, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, jmap, jmapSession, openMail, releaseMail, row, type Box } from './mail'

const COUNT = 120
let made: { box: Box, folder: string, mark: string } | null = null

test.afterEach(async ({ baseURL }, info) => {
  if (made) {
    const accountId = await jmapSession(made.box)
    await jmap(made.box, [['Mailbox/set', { accountId, destroy: [made.folder], onDestroyRemoveEmails: true }, 'd'],
      ['Email/query', { accountId, filter: { subject: made.mark } }, 'q'],
      ['Email/set', { accountId, '#destroy': { resultOf: 'q', name: 'Email/query', path: '/ids' } }, 's']])
  }
  made = null
  await releaseMail(baseURL!, info.testId)
})

/** A folder with COUNT conversations, one a minute, number 1 the newest. */
async function fill(box: Box, name: string, mark: string) {
  const accountId = await jmapSession(box)
  const f = await jmap(box, [['Mailbox/set', { accountId, create: { f: { name, parentId: null } } }, 'f']])
  const folder = f.f.created.f.id as string
  made = { box, folder, mark }
  for (let from = 1; from <= COUNT; from += 40) {
    const create = Object.fromEntries(Array.from({ length: 40 }, (_, k) => {
      const n = from + k
      const at = new Date(Date.now() - n * 60_000).toISOString()
      return [`m${n}`, {
        mailboxIds: { [folder]: true }, keywords: { $seen: true }, from: [{ name: `Sender ${n}`, email: `s${n}@example.org` }], to: [{ email: box.login }],
        subject: `Letter ${String(n).padStart(3, '0')} ${mark}`, sentAt: at, receivedAt: at, messageId: [`${mark}.${n}@example.org`],
        bodyValues: { t: { value: `Letter ${n}.` } }, textBody: [{ partId: 't', type: 'text/plain' }],
      }]
    }))
    const r = await jmap(box, [['Email/set', { accountId, create }, 'e']])
    expect(Object.keys(r.e.created ?? {}).length, JSON.stringify(r.e.notCreated)).toBe(40)
  }
}

test('a long folder and a search are read by pages', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const policy = watchPolicy(page)
  const [box] = boxes()
  const who = unique(info, 'pg')
  const mark = unique(info, 'p')
  await fill(box, `Pages ${mark}`, mark)
  await makeUser(baseURL!, who, { displayName: 'Page Turner' })
  await connect(baseURL!, who, password, [box])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  if (isPhone(info)) await nav(page, 'Folders')
  await page.getByRole('navigation', { name: 'Folders', exact: true }).getByRole('button', { name: `Pages ${mark}` }).click()

  const rows = page.getByRole('listbox', { name: 'Conversations' }).getByRole('option')
  const pager = page.getByRole('navigation', { name: 'Pages', exact: true })
  const letter = (n: number) => row(page, `Letter ${String(n).padStart(3, '0')} ${mark}`)
  await expect(pager).toContainText('1-50 of 120')
  await expect(rows).toHaveCount(50)
  await expect(letter(1)).toBeVisible()
  await expect(pager.getByRole('button', { name: 'Previous' })).toBeDisabled()
  await shotThemes(page, info, 'mail-pages')

  await pager.getByRole('button', { name: 'Next' }).click()
  await expect(letter(51)).toBeInViewport()
  await expect(pager).toContainText('51-100 of 120')
  await expect(rows).toHaveCount(50)

  // Opened from the middle of the page and closed: the same page and place.
  const scroller = page.locator('.mail-list-scroll')
  await letter(80).scrollIntoViewIfNeeded()
  const place = await scroller.evaluate((el) => el.scrollTop)
  expect(place).toBeGreaterThan(500)
  await letter(80).click()
  const reader = page.getByRole('region', { name: 'Conversation' })
  await expect(reader.getByRole('heading', { name: `Letter 080 ${mark}` })).toBeVisible()
  if (isPhone(info)) await page.goBack()
  else await page.keyboard.press('Escape')
  await expect(reader.getByRole('heading', { name: `Letter 080 ${mark}` })).toHaveCount(0)
  await expect(letter(80)).toBeInViewport()
  await expect(pager).toContainText('51-100 of 120')
  expect(Math.abs(await scroller.evaluate((el) => el.scrollTop) - place)).toBeLessThan(100)

  if (isPhone(info)) {
    // The smallest phone: nothing sticks out, New message is clear of Next.
    await page.setViewportSize({ width: 320, height: 640 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320)
    const next = (await pager.getByRole('button', { name: 'Next' }).boundingBox())!
    const fab = (await page.getByRole('button', { name: 'New message' }).boundingBox())!
    expect(next.x + next.width).toBeLessThanOrEqual(320)
    expect(fab.y + fab.height).toBeLessThanOrEqual(next.y)
    await shotThemes(page, info, 'mail-pages-320')
    await pager.getByRole('button', { name: 'Next' }).click()
  } else {
    // j past the page's last conversation opens the next page's first.
    await letter(100).click()
    await expect(reader.getByRole('heading', { name: `Letter 100 ${mark}` })).toBeVisible()
    await page.keyboard.press('j')
    await expect(reader.getByRole('heading', { name: `Letter 101 ${mark}` })).toBeVisible()
    await page.keyboard.press('Escape')
  }
  await expect(pager).toContainText('101-120 of 120')
  await expect(rows).toHaveCount(20)
  await expect(pager.getByRole('button', { name: 'Next' })).toBeDisabled()

  // The words of every letter: found by pages too, the end known when reached.
  const find = page.getByLabel('Search mail')
  await find.fill(mark)
  await find.press('Enter')
  await expect(page.getByRole('heading', { name: 'Search' })).toBeVisible()
  await expect(pager).toContainText('1-50')
  await pager.getByRole('button', { name: 'Next' }).click()
  await expect(pager).toContainText('51-100')
  await pager.getByRole('button', { name: 'Next' }).click()
  await expect(pager).toContainText('101-120 of 120')
  await expect(rows).toHaveCount(20)
  // Cleared, the folder is back at the page it was left at.
  await find.fill('')
  await expect(pager).toContainText('101-120 of 120')
  await expect(letter(120)).toBeAttached()

  // The last page deleted whole: the one before it.
  await page.getByRole('button', { name: 'Select', exact: true }).click()
  await page.getByRole('button', { name: 'Select all' }).click()
  await expect(page.getByRole('toolbar', { name: 'Selection' })).toContainText('20 selected')
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Delete' }).click()
  await expect(pager).toContainText('51-100 of 100')
  await expect(letter(51)).toBeAttached()
  expect(policy).toEqual([])
})
