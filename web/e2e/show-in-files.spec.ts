// Show in Files and a folder that keeps up (Maintainer, 2026-11-28).
//
// - A Copilot source's Show opens Files at the file's folder with the file
//   scrolled to, selected and marked (and its details beside it on a
//   computer), for a file in one's own files, in a space's library and inside
//   a folder reached only through a share; the source's title still
//   opens the file itself. Needs the stand-in model (E2E_COPILOT_STANDIN).
// - The address it lands on (/files/all/<folder>?select=<id>) is one a
//   person can copy and open again.
// - A file made from Files' New menu is listed when its editor closes,
//   even with the live event stream refused (it never waits for it), and
//   the stream, refused while Hearth restarts, is opened again: a file
//   another device adds meanwhile shows without a reload.
//
// Runs at desktop and phone, and on the iPhone in WebKit (E2E_WEBKIT=1,
// --project=iphone-webkit). Screenshots show-*.
import { expect, request, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, openCopilot, openSources, password, placeShare, sendChat, shot, signIn, signedIn, unique } from './helpers'

const standIn = !!process.env.E2E_COPILOT_STANDIN

// FILLERS sort before the files looked for, so on a phone those are far
// below the first screen and Show has to scroll to them.
const FILLERS = 40

// teamFolder is the library's folder in Files (its path, no slash).
type Made = { own: number; team: number; shared: number; teamFolder: string }

// person makes an account with a budget in three places: its own
// /Taxes (after many other files), its team's space library, and /Club/Inner of a
// folder another person shares with it (placed among its files).
async function person(baseURL: string, name: string): Promise<Made> {
  const me = await makeUser(baseURL, name, { displayName: 'Sam Show' })
  await makeUser(baseURL, name + 'o', { displayName: 'Olu Other' })
  const put = async (login: string, path: string, body: string) => {
    const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
    const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login, password } })).json()).csrf as string
    const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data: body, headers: { 'X-CSRF-Token': csrf } })
    expect(r.status(), await r.text()).toBeLessThan(300)
    const id = (await r.json()).id as number
    await ctx.dispose()
    return id
  }
  const a = await api(baseURL, name, password)
  await a.call('POST', '/files/folder', { path: '/Taxes' })
  for (let i = 1; i <= FILLERS; i++) await put(name, `/Taxes/A note ${String(i).padStart(2, '0')}.txt`, 'note')
  const own = await put(name, '/Taxes/Tax budget.txt', 'The tax budget.')
  // A team's space has a document library, in Files for its members
  // (Sharing S5: team folders became spaces' libraries).
  const team = (await a.call('POST', '/teams', { name: `Crew ${name}` })).team as { id: number }
  const space = (await a.call('GET', `/space-of-team/${team.id}`)) as { id: number }
  const inFiles = (await a.call('GET', '/spaces/in-files')).spaces as { space: { id: number }; libraries: { path: string }[] }[]
  const library = inFiles.find((s) => s.space.id === space.id)!.libraries[0].path
  await a.dispose()
  const teamFile = await put(name, `${library}/Team budget.txt`, 'The team budget.')
  const o = await api(baseURL, name + 'o', password)
  await o.call('POST', '/files/folder', { path: '/Club' })
  await o.call('POST', '/files/folder', { path: '/Club/Inner' })
  const shared = await put(name + 'o', '/Club/Inner/Club budget.txt', 'The club budget.')
  const sh = await o.call('POST', '/shares', { path: '/Club', type: 'user', withId: me.id, permissions: 1 })
  await o.dispose()
  await placeShare(baseURL, name, sh.id)
  return { own, team: teamFile, shared, teamFolder: library.slice(1) }
}

// row is a file's row in the folder on screen (the list or the grid).
const row = (page: Page, name: string) => page.locator('[data-sel-index]', { hasText: name })

// expectShown checks Files shows the file as Show promises: its folder's
// address with ?select=, the row on screen, selected, focused and
// marked, and on a computer its details beside the list.
async function expectShown(page: Page, folderRoute: RegExp, id: number, name: string) {
  await expect(page).toHaveURL(new RegExp(folderRoute.source + `\\?select=${id}$`))
  const r = row(page, name)
  await expect(r).toBeInViewport({ ratio: 1 })
  await expect(r).toHaveAttribute('aria-selected', 'true')
  await expect(r).toBeFocused()
  // Not under the selection bar (at the foot on a phone).
  const bar = page.getByRole('toolbar', { name: 'Selection' })
  await expect.poll(async () => {
    const [a, b] = [await r.boundingBox(), await bar.boundingBox()]
    return !!a && !!b && (a.y + a.height <= b.y + 1 || a.y >= b.y + b.height - 1)
  }).toBe(true)
  await expect(r).toHaveClass(/\bfound\b/)
  if (!isPhone(test.info())) await expect(page.getByRole('complementary', { name: 'Details' })).toContainText(name)
  // The mark lets go after a moment; the selection stays.
  await expect(r).not.toHaveClass(/\bfound\b/, { timeout: 5_000 })
  await expect(r).toHaveAttribute('aria-selected', 'true')
}

test('copilot: Show opens each cited file in its folder, selected; the title opens the file', async ({ page, baseURL }, info) => {
  test.skip(!standIn, 'needs the stand-in model (E2E_COPILOT_STANDIN)')
  test.setTimeout(180_000)
  const name = unique(info, 'show')
  const made = await person(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill("Find my 'budget'")
  await sendChat(page, page.locator('.cp-composer'))
  const log = page.getByRole('log')
  // Opened once, the list stays open for this answer (the browser keeps it).
  await openSources(log)
  await expect(log.getByRole('list', { name: 'Sources' }).last().locator('.cp-src')).toHaveCount(3, { timeout: 30_000 })
  const chat = page.url()
  const cases: [string, number, RegExp][] = [
    ['Tax budget.txt', made.own, /\/files\/all\/Taxes/],
    ['Team budget.txt', made.team, new RegExp(`/files/all/${encodeURIComponent(made.teamFolder)}`)],
    ['Club budget.txt', made.shared, /\/files\/all\/Club\/Inner/],
  ]
  for (const [file, id, folder] of cases) {
    await page.goto(chat)
    const answer = log.locator('.cp-answer').last()
    // Under the answer, its numbered sources; each file's row ends in Show.
    const show = answer.getByRole('link', { name: `Show ${file} in Files` })
    await expect(show).toBeVisible()
    await expect(show).toHaveAttribute('href', `/files/id/${id}`)
    if (file === 'Tax budget.txt') await shot(page, info, 'show-0-sources')
    await show.click()
    await expectShown(page, folder, id, file)
    await shot(page, info, `show-1-${file.split(' ')[0].toLowerCase()}`)
  }
  // The address copied and opened again shows the same.
  const there = page.url()
  await page.goto('/')
  await page.goto(there)
  await expectShown(page, cases[2][2], made.shared, 'Club budget.txt')
  // The title still opens the file itself (here, the text viewer).
  await page.goto(chat)
  const answer = log.locator('.cp-answer').last()
  await answer.getByRole('list', { name: 'Sources' }).locator('.cp-src', { hasText: 'Tax budget.txt' }).click()
  await expect(page).toHaveURL(/\/files\/all\/Taxes\/Tax%20budget\.txt$/)
  await expect(page.getByRole('dialog', { name: 'Tax budget.txt' })).toBeVisible()
})

test('files: a link with ?select= scrolls to the file, selects and marks it', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = unique(info, 'sel')
  const made = await person(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/files/id/${made.own}`)
  await expectShown(page, /\/files\/all\/Taxes/, made.own, 'Tax budget.txt')
  await shot(page, info, 'show-2-select-link')
  // A space library's file by the same internal link.
  await page.goto(`/files/id/${made.team}`)
  await expectShown(page, new RegExp(`/files/all/${encodeURIComponent(made.teamFolder)}`), made.team, 'Team budget.txt')
})

// refuseStream makes the live event stream answer 502, as the proxy does
// while Hearth restarts for a deploy; the returned function lets it
// through again.
async function refuseStream(page: Page) {
  const refuse = (route: import('@playwright/test').Route) => route.fulfill({ status: 502, body: 'restarting' })
  await page.route('**/api/v1/events', refuse)
  return () => page.unroute('**/api/v1/events', refuse)
}

test('files: a new file is listed when its editor closes, without the event stream', async ({ page, baseURL }, info) => {
  const name = unique(info, 'nf')
  await makeUser(baseURL!, name, { displayName: 'Nia New' })
  await refuseStream(page)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all')
  await expect(page.getByText('Empty folder')).toBeVisible()
  for (const [entry, file] of [['New Markdown file', 'Plans.md'], ['New text file', 'List.txt']] as const) {
    await page.getByRole('button', { name: 'New', exact: true }).click()
    await page.getByRole('menuitem', { name: entry }).click()
    await page.getByRole('textbox', { name: 'Name' }).fill(file.replace(/\.\w+$/, ''))
    await page.getByRole('button', { name: 'Create' }).click()
    const viewer = page.getByRole('dialog', { name: file })
    await expect(viewer).toBeVisible()
    await viewer.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(viewer).toBeHidden()
    // Listed at once and brought into view; no reload, no event.
    await expect(row(page, file)).toBeInViewport()
  }
  await shot(page, info, 'show-3-new-files-listed')
})

test('files: the event stream comes back after a refusal, and the folder catches up', async ({ page, baseURL }, info) => {
  const name = unique(info, 'ev')
  await makeUser(baseURL!, name, { displayName: 'Eve Events' })
  const put = async (file: string) => {
    const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
    const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
    const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent('/' + file)}`, { data: 'x', headers: { 'X-CSRF-Token': csrf } })
    expect(r.status()).toBeLessThan(300)
    await ctx.dispose()
  }
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files/all')
  await expect(page.getByText('Empty folder')).toBeVisible()
  // Another device adds a file: it shows while the stream is up.
  await put('From phone.txt')
  await expect(row(page, 'From phone.txt')).toBeVisible()
  // Hearth restarting: the stream is refused (a 502 closes an
  // EventSource for good; the browser never tries again by itself).
  const allow = await refuseStream(page)
  await page.reload()
  await expect(row(page, 'From phone.txt')).toBeVisible()
  await put('While away.txt')
  await page.waitForTimeout(1_500)
  await expect(row(page, 'While away.txt')).toHaveCount(0)
  // Back up: the stream is opened again and the folder read again.
  await allow()
  await expect(row(page, 'While away.txt')).toBeVisible({ timeout: 40_000 })
  await shot(page, info, 'show-4-caught-up')
  // And it hears of the next file at once.
  await put('After.txt')
  await expect(row(page, 'After.txt')).toBeVisible({ timeout: 5_000 })
})
