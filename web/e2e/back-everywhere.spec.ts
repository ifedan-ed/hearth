// The way back, one rule everywhere (lib/router.tsx, goBack): the app's own
// Back and the browser's lead to where the person came from inside Hearth,
// and the list there is as it was left: its scroll, filter, tab and search
// words. The legs below walk the main paths of every app; each is walked
// once with the app's Back (or Close) and once with the browser's, which on
// a phone is the back gesture. A page opened with nothing of Hearth before
// it goes to its natural parent.
//
// All legs of a test are walked before it fails, and what each did is
// printed as a table (BACK_SURVEY=1 only prints it).
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from '@playwright/test'
import { arrow, button, here, person, walk } from './back'
import { api, isPhone, makeUser, openApp, password, placeShare, unique, uploadFile, watchPolicy } from './helpers'
import { makeEpub } from './epubgen'
import { bookPages, makePdf } from './pdfgen'
import { tool } from './pdfpage'

test.use({ actionTimeout: 10_000 })

const pdf = makePdf(bookPages(3, 6))
const epub = readFileSync(join(import.meta.dirname, 'fixtures', 'book.epub'))
const png = readFileSync(join(import.meta.dirname, 'fixtures', 'photo.png'))

const two = (n: number) => String(n).padStart(2, '0')

let violations: string[] = []
test.beforeEach(({ page }) => { violations = watchPolicy(page) })
test.afterEach(() => expect(violations, 'policy violations').toEqual([]))

test('files, search, the PDF app, the library', async ({ page, baseURL }, info) => {
  test.setTimeout(600_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bkf')
  await a.call('POST', '/files/folder', { path: '/Deep' })
  for (let i = 0; i < 40; i++) await a.raw('PUT', `/files/content?path=${encodeURIComponent(`/Deep/note ${two(i)}.txt`)}`, Buffer.from(`gravel ${i}`), 'text/plain')
  const lease = await uploadFile(baseURL!, who, '/Deep/note 30 lease.pdf', pdf)
  await uploadFile(baseURL!, who, '/Deep/note 31 book.epub', epub)
  await a.raw('PUT', `/files/content?path=${encodeURIComponent('/Deep/note 32 photo.png')}`, png, 'image/png')
  await a.call('PUT', '/files/favourite', { path: '/Deep/note 30 lease.pdf', on: true })
  const tag = await a.call('PUT', '/files/tags', { path: '/Deep/note 30 lease.pdf', tag: 'home', on: true })
  // A book found by its words, once the index has read it.
  await uploadFile(baseURL!, who, '/Sea tales.epub', makeEpub('Sea tales', [
    { file: 'a.xhtml', title: 'The Calm', body: '<h1>The Calm</h1><p>Flat water.</p>' },
    { file: 'b.xhtml', title: 'The Storm', body: '<h1>The Storm</h1><p>At midnight the kestrels tore the lantern from the mast.</p>' },
  ]))
  await expect.poll(async () => (await a.call('GET', '/index/search?match=words&q=midnight%20kestrels')).hits.map((h: { title: string }) => h.title), { timeout: 90_000 }).toContain('Sea tales.epub')
  await enter()
  const found = () => page.locator('.search-list').getByRole('link')
  // Read once, so it is in the Library.
  await page.goto(`/reader/${lease}`)
  await expect(page.locator('.reader-name')).toBeVisible({ timeout: 30_000 })
  const link = (name: string) => () => page.getByRole('link', { name, exact: true }).first()
  const workspace = new RegExp(`/pdf/${lease}`)
  const close = () => page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).first().click()
  await walk(page, info, [
    { place: 'Files, a folder', at: '/files/all/Deep', opens: 'a PDF', open: link('note 30 lease.pdf'), shown: () => workspace, back: arrow(page), scroll: 'window', escape: 'stays' },
    { place: 'Files, a folder', at: '/files/all/Deep', opens: 'a book', open: link('note 31 book.epub'), shown: () => /\/reader\/\d+/, back: arrow(page), scroll: 'window', escape: 'stays' },
    { place: 'Files, a folder', at: '/files/all/Deep', opens: 'a text file', open: link('note 33.txt'), shown: () => page.getByRole('dialog', { name: 'note 33.txt' }), back: close, scroll: 'window', escape: 'back' },
    { place: 'Files, a folder', at: '/files/all/Deep', opens: 'a picture', open: link('note 32 photo.png'), shown: () => page.getByRole('dialog', { name: 'note 32 photo.png' }), back: close, scroll: 'window', escape: 'back' },
    { place: 'Files, Recent', at: '/files/recent', opens: 'a PDF', open: link('note 30 lease.pdf'), shown: () => workspace, back: arrow(page) },
    { place: 'Files, Favourites', at: '/files/favourites', opens: 'a PDF', open: link('note 30 lease.pdf'), shown: () => workspace, back: arrow(page) },
    { place: 'Files, a tag', at: `/files/tags/${tag.id}`, opens: 'a PDF', open: link('note 30 lease.pdf'), shown: () => workspace, back: arrow(page) },
    { place: 'Files, Recent', at: '/files/recent', opens: 'a text file', open: link('note 02.txt'), shown: () => page.getByRole('dialog', { name: 'note 02.txt' }), back: close, scroll: 'window', escape: 'back' },
    { place: 'Search page', at: '/search?q=gravel', opens: 'a text file', open: () => page.locator('main, .app-content').getByRole('link', { name: /note \d\d/ }).nth(4), shown: () => page.getByRole('dialog', { name: /note \d\d/ }), back: close, escape: 'back' },
    { place: 'Search page', at: '/search?q=lease', opens: 'a PDF', open: () => page.locator('main, .app-content').getByRole('link', { name: /lease/ }).first(), shown: () => workspace, back: arrow(page) },
    { place: 'Search page, one kind, the second page', at: '/search?q=gravel&group=files', opens: 'a text file', scroll: 'window', before: async () => { await found().nth(19).waitFor(); await button(page, 'Next').click(); await expect(page).toHaveURL(/page=2/); await found().nth(10).waitFor() },
      open: () => found().nth(10), shown: () => page.getByRole('dialog', { name: /note \d\d/ }), back: close, escape: 'back', kept: () => expect(page).toHaveURL(/page=2/) },
    { place: 'Search page', at: '/search?q=midnight%20kestrels', opens: 'a book at the words', open: () => page.locator('.search-list li', { hasText: 'Sea tales.epub' }).getByRole('link').first(), shown: () => /\/reader\/\d+\?/, back: arrow(page), escape: 'stays' },
    { place: 'PDF app', at: '/pdf', opens: 'a PDF', open: () => page.getByRole('link', { name: /lease/ }).first(), shown: () => workspace, back: arrow(page) },
    { place: 'PDF, from a folder', at: `/pdf/${lease}`, opens: 'Read', open: () => isPhone(info) ? page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'Read', exact: true }) : page.getByRole('link', { name: 'Read', exact: true }),
      before: async () => { if (isPhone(info)) await tool(page, 'More') }, shown: () => /\/reader\/\d+/, back: arrow(page) },
    { place: 'PDF', at: `/pdf/${lease}`, opens: 'Sign', open: () => page.getByRole(isPhone(info) ? 'button' : 'link', { name: 'Sign', exact: true }), shown: () => /\/pdf\/signing\/sign/, back: arrow(page), escape: 'stays' },
    { place: 'Library, PDFs', at: '/files/library', opens: 'a PDF to read', before: () => page.getByRole('tab', { name: 'PDFs' }).click(),
      open: () => button(page, /^Read .*lease/i).first(), shown: () => /\/reader\/\d+/, back: arrow(page),
      kept: () => expect(page.getByRole('tab', { name: 'PDFs' })).toHaveAttribute('aria-selected', 'true', { timeout: 5_000 }) },
  ])
})

test('contacts, tasks, calendar, Deck, notes, references', async ({ page, baseURL }, info) => {
  test.setTimeout(600_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bko')
  const phone = isPhone(info)
  const book = (await a.call('GET', '/pim/collections?kind=addressbook')).collections[0].id as number
  for (let i = 0; i < 40; i++) await a.call('POST', '/contacts', { book, contact: { fn: `Person ${two(i)}`, emails: [], phones: [], urls: [], addresses: [], groups: [] } })
  const lists = (await a.call('GET', '/pim/collections?kind=calendar')).collections as { id: number; components: string[] }[]
  const list = lists.find((c) => c.components.includes('VTODO'))!.id
  for (let i = 0; i < 40; i++) await a.call('POST', '/tasks', { list, task: { summary: `Chore ${two(i)}` } })
  const board = await a.call('POST', '/deck/boards', { title: 'Garden', color: '#31CC7C' })
  const stack = await a.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'To do' })
  const card = await a.call('POST', `/deck/stacks/${stack.id}/cards`, { title: 'Order seeds' })
  const lease = await uploadFile(baseURL!, who, '/Lease.pdf', pdf)
  await a.call('POST', `/deck/cards/${card.id}/attachments`, { path: '/Lease.pdf', expectedFileId: lease })
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Plans' })
  const sec = nb.sections[0].id as string
  for (const title of ['Lagos', 'Minutes']) await a.call('POST', `/notes/sections/${sec}/pages`, { title })
  const lib = ((await a.call('GET', '/references/libraries')).libraries as { id: number; team?: number }[]).find((l) => !l.team)!.id
  for (let i = 0; i < 30; i++) await a.call('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', title: `Reef study ${two(i)}` } })
  await enter()
  const words = page.getByRole('searchbox', { name: 'Search contacts' })
  const records = page.getByRole('grid', { name: 'References' })
  const finder = page.getByLabel('Search references')
  await walk(page, info, [
    { place: 'Contacts', at: '/contacts', opens: 'a contact', open: () => page.getByRole('list', { name: 'Contacts' }).getByText('Person 06'), shown: () => page.getByRole('article', { name: 'Person 06' }), back: phone ? arrow(page) : undefined, escape: 'stays' },
    { place: 'Contacts, searched', at: '/contacts', opens: 'Edit', before: async () => { await words.fill('Person 3'); await page.getByRole('list', { name: 'Contacts' }).getByText('Person 31').click(); await expect(page.getByRole('article', { name: 'Person 31' })).toBeVisible() },
      open: () => button(page, 'Edit').first(), shown: () => /\/edit$/, back: () => button(page, /^(Close|Cancel)$/).first().click() },
    { place: 'Tasks', at: '/tasks', opens: 'a task', open: () => page.getByText('Chore 25', { exact: true }), shown: () => page.getByRole('article', { name: 'Task Chore 25' }), back: () => page.getByRole('article', { name: 'Task Chore 25' }).getByRole('button', { name: 'Close' }).click(), scroll: 'window', escape: 'back' },
    { place: 'Deck, a board', at: `/deck/board/${board.id}`, opens: 'a card', open: () => page.getByRole('article', { name: 'Order seeds' }), shown: () => page.getByRole('complementary', { name: 'Card details' }), back: () => page.getByRole('complementary', { name: 'Card details' }).getByRole('button', { name: /^Close/ }).click(), escape: 'back' },
    { place: 'Deck, a card', at: `/deck/board/${board.id}/card/${card.id}`, opens: 'its attachment, a PDF', before: () => page.getByRole('tab', { name: 'Attachments' }).click(),
      open: () => page.getByRole('link', { name: 'Lease.pdf' }), shown: () => new RegExp(`/pdf/${lease}`), back: arrow(page),
      kept: () => expect(page.getByRole('tab', { name: 'Attachments' })).toHaveAttribute('aria-selected', 'true', { timeout: 5_000 }) },
    { place: 'Notes, a section', at: `/notes/s/${sec}`, opens: 'a page', open: () => page.getByRole('link', { name: /Lagos/ }).first(), shown: () => /\/notes\/p\//, back: phone ? () => button(page, 'Back to the pages').or(button(page, /^Back/)).first().click() : undefined },
    { place: 'References, searched', at: `/references/${lib}`, opens: 'a reference', before: async () => { await finder.fill('Reef'); await expect(records.getByRole('row').filter({ hasText: 'Reef study' }).first()).toBeVisible() },
      open: () => records.getByRole('row').filter({ hasText: 'Reef study' }).first(), shown: () => /\/r\/\d+$/, kept: () => expect(finder).toHaveValue('Reef') },
  ])
  // Away to another app and back: what the list was narrowed to is kept.
  const lost: string[] = []
  for (const [place, at, set, kept] of [
    ['Contacts, searched', '/contacts', () => words.fill('Person 3'), () => expect(words).toHaveValue('Person 3', { timeout: 5_000 })],
    ['References, searched', `/references/${lib}`, () => finder.fill('study 1'), () => expect(finder).toHaveValue('study 1', { timeout: 5_000 })],
  ] as const) {
    await page.goto(at)
    await set()
    await page.waitForTimeout(500)
    const from = await here(page)
    await openApp(page, 'Calendar')
    await expect(page).toHaveURL(/\/calendar/)
    await page.goBack()
    await expect.poll(() => here(page)).toBe(from)
    const ok = await kept().then(() => true, () => false)
    console.log(`| ${info.project.name} | ${place} | another app | browser | ${from} | ${ok ? 'yes' : 'no'} |`)
    if (!ok) lost.push(place)
  }
  if (!process.env.BACK_SURVEY) expect(lost).toEqual([])
})

test('spaces, Talk, Home and the bell', async ({ page, baseURL }, info) => {
  test.setTimeout(600_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bks')
  const friend = unique(info, 'bkx')
  await makeUser(baseURL!, friend, { displayName: 'Fay Friend' })
  const lease = await uploadFile(baseURL!, who, '/Lease.pdf', pdf)
  const team = await a.call('POST', '/teams', { name: unique(info, 'Garden ') })
  const space = await a.call('GET', `/space-of-team/${team.team.id}`)
  const lib = await a.call('POST', `/spaces/${space.id}/libraries`, { title: 'Papers', showInFiles: false })
  const put = (name: string, data: Buffer, type: string) => a.raw('PUT', `/spaces/${space.id}/libraries/${lib.id}/content?path=${encodeURIComponent('/' + name)}`, data, type)
  for (let i = 0; i < 30; i++) await put(`paper ${two(i)}.txt`, Buffer.from('clay'), 'text/plain')
  await put('paper 25 plan.pdf', pdf, 'application/pdf')
  // The bell: a friend shares a folder.
  const f = await api(baseURL!, friend, password)
  await f.call('POST', '/files/folder', { path: '/Club' })
  const me = await a.call('GET', '/auth/me')
  const share = await f.call('POST', '/shares', { path: '/Club', type: 'user', withId: me.user.id, permissions: 1 })
  await placeShare(baseURL!, who, share.id)
  const room = (await a.call('POST', '/talk/rooms', { kind: 'group', name: 'Harbour', members: [], standard: true })) as { id: number }
  await enter()
  // A file's card in the chat.
  await page.goto(`/talk/r/${room.id}`)
  await button(page, 'Add').click()
  await page.getByRole('menuitem', { name: 'Share from Files' }).click()
  const pick = page.getByRole('dialog', { name: 'Share from Files' })
  await pick.getByRole('option', { name: 'Lease.pdf' }).click()
  await pick.getByRole('button', { name: 'Share' }).click()
  await expect(page.locator('.talk-card').filter({ hasText: 'Lease.pdf' })).toBeVisible()

  const file = (name: string) => () => page.getByRole('grid', { name: 'Files' }).getByRole('button', { name, exact: true })
  const papers = `/spaces/${space.slug}/libraries/${lib.id}`
  await walk(page, info, [
    { place: "A space's library", at: papers, opens: 'a PDF', open: file('paper 25 plan.pdf'), shown: () => /\/pdf\/\d+/, back: arrow(page), scroll: 'window' },
    { place: "A space's library", at: papers, opens: 'a text file', open: file('paper 26.txt'), shown: () => page.getByRole('dialog', { name: 'paper 26.txt' }), back: () => page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).first().click(), scroll: 'window', escape: 'back' },
    { place: 'Talk, a chat', at: `/talk/r/${room.id}`, opens: "a card's PDF", open: () => page.locator('.talk-card').filter({ hasText: 'Lease.pdf' }), shown: () => new RegExp(`/pdf/${lease}`), back: arrow(page) },
    { place: 'Calendar, a month', at: '/calendar/month/2026-12-01', opens: 'what the bell tells', before: () => button(page, /^Notifications/).first().click(),
      open: () => page.locator('.notes .note-text').first(), shown: () => /\/files\// },
    { place: 'Home', at: '/', opens: 'a file', open: () => page.locator('.app-content, main').getByRole('link', { name: /Lease\.pdf/ }).first(), shown: () => /\/pdf\/|\/files\//, back: arrow(page) },
  ])
})

// A PDF is signed from wherever it is, its first signature drawn there and
// kept for the next time, and the way back is still to where it was.
test("signed from a folder's menu, and over the PDF", async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bkg')
  await a.call('POST', '/files/folder', { path: '/Deep' })
  const lease = await uploadFile(baseURL!, who, '/Deep/lease.pdf', pdf)
  await enter()
  const phone = page.viewportSize()!.width < 1024
  const bar = page.locator('.sign-self-bar')
  const steps = page.getByRole('complementary', { name: 'Signing' })
  const place = async () => {
    const layer = page.getByTestId('page-1')
    await expect(layer).toBeVisible({ timeout: 30_000 })
    await layer.scrollIntoViewIfNeeded()
    const b = (await layer.boundingBox())!
    await page.mouse.click(b.x + b.width * 0.6, b.y + Math.min(b.height * 0.5, 250))
    await expect(page.getByRole('img', { name: 'Your signature here' })).toBeVisible()
    await (phone ? bar : steps).getByRole('button', { name: 'Sign', exact: true }).click()
    await expect(page).toHaveURL(new RegExp(`/pdf/(?!${lease}$)\\d+$`), { timeout: 60_000 })
    await expect(page.locator('.pdf-name').or(page.locator('.pdf-tools')).first()).toBeVisible()
  }

  await page.goto('/files/all/Deep')
  await button(page, 'Actions for lease.pdf').click()
  await page.getByRole('menuitem', { name: 'Sign', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/sign\\?file=${lease}$`))
  if (phone) await bar.getByRole('button', { expanded: false }).click()
  await button(page, 'New signature').click()
  const pad = page.getByTestId('sign-pad')
  await expect(pad).toBeVisible()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
  const adding = page.getByRole('dialog', { name: 'Add a signature' })
  await adding.getByRole('button', { name: 'Use this' }).click()
  await expect(adding).toBeHidden()
  if (phone) await steps.getByRole('button', { name: 'Close' }).click()
  await place()
  await arrow(page)()
  await expect(page).toHaveURL(/\/files\/all\/Deep$/)

  // Again, over the PDF: the signature is there, and Back from the signed
  // copy is the PDF it was made from, once.
  expect((await a.call('GET', '/signing/marks')).marks).toHaveLength(1)
  await page.getByRole('link', { name: 'lease.pdf', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/pdf/${lease}$`))
  if (isPhone(info)) await tool(page, 'Sign')
  else await page.getByRole('link', { name: 'Sign', exact: true }).click()
  await place()
  await page.goBack()
  await expect(page).toHaveURL(new RegExp(`/pdf/${lease}$`))
  await page.goBack()
  await expect(page).toHaveURL(/\/files\/all\/Deep$/)
})

test('a page opened from outside goes to its natural parent', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const { who, a, enter } = await person(page, baseURL!, info, 'bkn')
  await a.call('POST', '/files/folder', { path: '/Deep' })
  const lease = await uploadFile(baseURL!, who, '/Deep/lease.pdf', pdf)
  await enter()
  for (const [address, parent] of [[`/pdf/${lease}`, /\/files\/all\/Deep$/], [`/reader/${lease}`, /\/files\/all\/Deep$/], [`/pdf/signing/sign?file=${lease}`, /\/files\/all\/Deep$/]] as const) {
    await page.goto('about:blank')
    await page.goto(address)
    // The file is read, and with it its folder.
    await expect(page).toHaveTitle(/^lease.* - Hearth Suite$/, { timeout: 30_000 })
    await button(page, /^Back/).first().click()
    await expect(page, address).toHaveURL(parent)
  }
})
