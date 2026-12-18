// The content index in the web app: the header's search finds words
// inside files, notes and mail ("In contents", the matched words
// marked), and a hit opens in its own app; events, tasks and contacts
// are found the same way and open in their apps, a space's published
// page and a row of its list open in their space; another person finds none of it; the admin's
// Search index screen and a person's folders kept out of search; a
// picture of text found by its words once the background recognition
// has read it.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, shotThemes, signIn, signedIn, unique } from './helpers'
import { boxes, connect, deliver, message } from './mail'

// put uploads a text file as one person (the folders above it made).
async function put(client: Awaited<ReturnType<typeof api>>, path: string, text: string) {
  const parts = path.split('/').filter(Boolean)
  for (let i = 1; i < parts.length; i++) await client.call('POST', '/files/folder', { path: '/' + parts.slice(0, i).join('/') }).catch(() => {})
  await client.call('PUT', '/files/content?path=' + encodeURIComponent(path), text)
}

// indexed waits until a search as the person finds what they wrote.
async function indexed(client: Awaited<ReturnType<typeof api>>, q: string, n = 1) {
  await expect.poll(async () => ((await client.call('GET', '/index/search?q=' + encodeURIComponent(q))) as { hits: unknown[] }).hits.length,
    { timeout: 30_000 }).toBe(n)
}

async function searchFor(page: Page, info: Parameters<typeof isPhone>[0], q: string) {
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  await page.getByRole('combobox', { name: 'Search' }).fill(q)
}

test('search inside files and notes', async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada'), ben = unique(info, 'ben')
  await makeUser(baseURL!, ada)
  await makeUser(baseURL!, ben)
  const a = await api(baseURL!, ada, password)
  await put(a, '/Projects/Harper invoice.txt', 'Invoice INV-2026-0412 from Harper Scientific for the calibration of twelve pipettes, due in March.')
  await put(a, '/Projects/Minutes.md', '# Board minutes\n\nThe zebracode for the archive room was changed on Tuesday.')
  await indexed(a, 'zebracode')

  await signIn(page, ada, password)
  await signedIn(page)
  await searchFor(page, info, 'zebracode')
  const results = page.getByRole('listbox', { name: 'Search results' })
  const group = results.getByRole('group', { name: 'In contents' })
  await expect(group).toBeVisible()
  const hit = group.getByRole('option', { name: /Minutes\.md/ })
  await expect(hit.locator('mark', { hasText: 'zebracode' })).toBeVisible()
  await shot(page, info, 'search-01-contents')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'search-02-contents-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await hit.click()
  await expect(page).toHaveURL(/\/files\/all\/Projects\/Minutes\.md/)

  // Words of a code find the invoice by its contents, not its name.
  await page.goto('/')
  await searchFor(page, info, 'INV-2026-0412')
  await expect(group.getByRole('option', { name: /Harper invoice\.txt/ })).toBeVisible()

  // Ben finds none of it.
  const b = await api(baseURL!, ben, password)
  expect(((await b.call('GET', '/index/search?q=zebracode')) as { hits: unknown[] }).hits).toHaveLength(0)

  // Ada keeps the folder out of search: it is gone at once.
  await page.goto('/settings/search')
  await expect(page.getByRole('heading', { name: 'Search', level: 1 })).toBeVisible()
  // What personal ranking recorded about Ada is hers to clear.
  await expect(page.getByText('Personal ranking', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Clear', exact: true }).click()
  await expect(page.getByText('Cleared', { exact: true })).toBeVisible()
  await page.getByRole('textbox', { name: 'Folder to keep out of search' }).fill('/Projects')
  await page.getByRole('button', { name: 'Keep out' }).click()
  await expect(page.getByText('/Projects', { exact: true })).toBeVisible()
  await shot(page, info, 'search-03-settings')
  expect(((await a.call('GET', '/index/search?q=zebracode')) as { hits: unknown[] }).hits).toHaveLength(0)
  await page.getByRole('button', { name: 'Search again' }).click()
  await expect(page.getByText('/Projects', { exact: true })).toBeHidden()
  await indexed(a, 'zebracode')
  await a.dispose()
  await b.dispose()
})

// Shared with you and not added to one's files (docs/plans/
// sharing-and-sites.md, "Found before it is added"): found in contents,
// in Files' name search and in Recent, marked "Shared with you", opened
// where it is without being added; gone once the share is taken back.
test('what is shared with you is found before it is added', async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada'), ben = unique(info, 'ben')
  await makeUser(baseURL!, ada)
  const benU = await makeUser(baseURL!, ben)
  const a = await api(baseURL!, ada, password)
  await put(a, '/Lab/Assay notes.txt', 'The fluorimetry assay protocol for the cohort, step by step.')
  await indexed(a, 'fluorimetry')
  // Ben adds shares by hand (Settings, Files), so Lab waits under Shared:
  // set before the share, which his next request would otherwise place.
  const b = await api(baseURL!, ben, password)
  await b.call('PUT', '/me/share-settings', { addManually: true })
  const sh = (await a.call('POST', '/shares', { path: '/Lab', type: 'user', withId: benU.id, permissions: 1 })) as { id: number }
  await indexed(b, 'fluorimetry')

  await signIn(page, ben, password)
  await signedIn(page)
  await searchFor(page, info, 'fluorimetry')
  const results = page.getByRole('listbox', { name: 'Search results' })
  const hit = results.getByRole('group', { name: 'In contents' }).getByRole('option', { name: /Assay notes\.txt/ })
  await expect(hit).toContainText('Shared with you')
  await shot(page, info, 'search-shared-01-contents')
  // Files' own name search marks it too.
  await page.getByRole('combobox', { name: 'Search' }).fill('Assay')
  await expect(results.getByRole('group', { name: 'Files' }).getByRole('option', { name: /Assay notes\.txt/ })).toContainText('Shared with you')
  await page.getByRole('combobox', { name: 'Search' }).fill('fluorimetry')
  await hit.click()
  // Opened where it is, without adding it.
  await expect(page).toHaveURL(/\/files\/all\/(%3A|:)shared\/\d+\/Lab\/Assay%20notes\.txt/)
  await expect(page.getByText(/fluorimetry assay protocol/)).toBeVisible()
  await shot(page, info, 'search-shared-02-open')
  await page.keyboard.press('Escape')
  // Its folder, with "Shared with you" in the breadcrumb (a phone shows
  // the folder alone).
  await expect(page.locator('.frow', { hasText: 'Assay notes.txt' }).first()).toBeVisible()
  if (!isPhone(info)) await expect(page.locator('.crumbs').getByText('Shared with you')).toBeVisible()
  await shot(page, info, 'search-shared-03-folder')

  // Recent: listed, with where it is.
  await page.goto('/files/recent')
  await expect(page.locator('.frow', { hasText: 'Assay notes.txt' })).toContainText('Shared with you')
  await shot(page, info, 'search-shared-04-recent')
  // Still not in Ben's files.
  await page.goto('/files')
  await expect(page.getByRole('grid', { name: 'Files' }).or(page.getByText('Empty folder'))).toBeVisible()
  await expect(page.locator('.frow', { hasText: 'Lab' })).toHaveCount(0)

  // Taken back: found nowhere.
  await a.call('DELETE', `/shares/${sh.id}`)
  expect(((await b.call('GET', '/index/search?q=fluorimetry')) as { hits: unknown[] }).hits).toHaveLength(0)
  expect(((await b.call('GET', '/files/recent?limit=20')) as { items: unknown[] }).items).toHaveLength(0)
  await a.dispose()
  await b.dispose()
})

test('mail is in the one index, listed once in the header and opened in Mail', async ({ page, baseURL }, info) => {
  test.skip(boxes().length < 2, 'no test mail server for this run')
  const [one, two] = boxes()
  const cy = unique(info, 'cy'), dee = unique(info, 'dee')
  await makeUser(baseURL!, cy)
  await makeUser(baseURL!, dee)
  const code = `MX${Date.now().toString(36)}${Math.floor(Math.random() * 1e6).toString(36)}`.toUpperCase()
  await deliver(one, message({ from: two.login, fromName: 'Test Two', to: one.login, subject: `Lathe booking ${code}`,
    text: `The lathe in workshop four is booked under ${code} for Thursday morning.` }))
  // Connecting the mailbox is all it takes: mail is searched by default.
  await connect(baseURL!, cy, password, [one])
  const c = await api(baseURL!, cy, password)
  await indexed(c, code)
  const hit = ((await c.call('GET', '/index/search?q=' + code)) as { hits: { kind: string, link: string }[] }).hits[0]
  expect(hit.kind).toBe('mail')

  // The header lists the message once, under Mail (its own results,
  // which ask the mail server and the index), never again in contents.
  await signIn(page, cy, password)
  await signedIn(page)
  await searchFor(page, info, code)
  const results = page.getByRole('listbox', { name: 'Search results' })
  const row = results.getByRole('option').filter({ hasText: `Lathe booking ${code}` })
  await expect(row).toHaveCount(1)
  await shot(page, info, 'search-05-mail')
  await row.click()
  await expect(page).toHaveURL(/\/mail/)
  await expect(page.getByRole('region', { name: 'Conversation' }).getByText(`Lathe booking ${code}`).first()).toBeVisible()

  // Dee, with no mailbox, finds none of it.
  const d = await api(baseURL!, dee, password)
  expect(((await d.call('GET', '/index/search?q=' + code)) as { hits: unknown[] }).hits).toHaveLength(0)
  await d.dispose()

  // Cy switches the search of their mail off in Settings, Search: gone at once.
  await page.goto('/settings/search')
  const mail = page.getByRole('switch', { name: 'Mail', exact: true })
  await expect(mail).toHaveAttribute('aria-checked', 'true')
  await shot(page, info, 'search-06-settings-mail')
  await mail.click()
  await expect(mail).toHaveAttribute('aria-checked', 'false')
  expect(((await c.call('GET', '/index/search?q=' + code)) as { hits: unknown[] }).hits).toHaveLength(0)
  await c.dispose()
})

// One index (docs/plans/one-index.md, step b): an event, a task and a
// contact are found by their words, each with its app's icon and where it
// is, and each opens in its own app. Tasks are In contents; events have
// their own Events group (under their day and calendar) and contacts are
// in People after the directory (under their address book), so none is
// listed twice.
test('events, tasks and contacts are found by their words and open in their apps', async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada'), ben = unique(info, 'ben')
  await makeUser(baseURL!, ada)
  await makeUser(baseURL!, ben)
  const a = await api(baseURL!, ada, password)
  type Coll = { id: number; kind: string; name: string }
  const colls = ((await a.call('GET', '/pim/collections')) as { collections: Coll[] }).collections
  const cal = colls.find((c) => c.kind === 'calendar')!, book = colls.find((c) => c.kind === 'addressbook')!
  await a.call('POST', `/pim/calendars/${cal.id}/events`, {
    title: 'Kestrel budget review', location: 'Room Wolframite', description: 'Agree the quartzline figures before the board meets.',
    start: '2026-12-03T14:00:00', end: '2026-12-03T15:00:00', timeZone: 'Europe/London',
  })
  await a.call('POST', '/tasks', { list: cal.id, task: { summary: 'Order feldsparite samples', description: 'Ask Harlow for the micaschist quote.', due: '2026-12-10' } })
  await a.call('POST', '/contacts', { book: book.id, contact: { fn: 'Ottoline Varga', org: 'Gneissworks Ltd', note: 'Met at the tourmaline fair.', emails: [{ type: 'work', value: 'ottoline@gneissworks.example' }], phones: [], urls: [], addresses: [], groups: [] } })
  await indexed(a, 'quartzline')
  await indexed(a, 'micaschist')
  await indexed(a, 'tourmaline')

  await signIn(page, ada, password)
  await signedIn(page)
  const results = page.getByRole('listbox', { name: 'Search results' })
  // found opens the search with a word and gives the hit named so in its
  // group, with the word marked, its place under it and an icon drawn;
  // it is in no other group.
  const found = async (word: string, title: string, groupName: string, where: string) => {
    await page.goto('/')
    await searchFor(page, info, word)
    const hit = results.getByRole('group', { name: groupName }).getByRole('option', { name: new RegExp(title) })
    await expect(hit.locator('mark', { hasText: word })).toBeVisible()
    await expect(hit.getByText(where, { exact: true })).toBeVisible()
    await expect(hit.locator('svg.icon path')).toHaveCount(1)
    await expect(results.getByRole('option', { name: new RegExp(title) })).toHaveCount(1)
    return hit
  }
  const day = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' }).format(new Date('2026-12-03T12:00:00Z'))
  let hit = await found('quartzline', 'Kestrel budget review', 'Events', `${day} · ${cal.name}`)
  await shot(page, info, 'search-10-event')
  await hit.click()
  await expect(page).toHaveURL(/\/calendar\/day\/2026-12-03/)
  await expect(page.getByText('Kestrel budget review').first()).toBeVisible()

  hit = await found('micaschist', 'Order feldsparite samples', 'In contents', '/' + cal.name)
  await shot(page, info, 'search-11-task')
  await hit.click()
  await expect(page).toHaveURL(new RegExp(`/tasks/t/${cal.id}/`))
  await expect(page.getByText('Order feldsparite samples').first()).toBeVisible()

  hit = await found('tourmaline', 'Ottoline Varga', 'People', book.name)
  await shot(page, info, 'search-12-contact')
  await hit.click()
  await expect(page).toHaveURL(new RegExp(`/contacts/c/${book.id}/`))
  await expect(page.getByRole('heading', { name: 'Ottoline Varga' })).toBeVisible()

  // Ben finds none of it.
  const b = await api(baseURL!, ben, password)
  for (const q of ['quartzline', 'micaschist', 'tourmaline']) {
    expect(((await b.call('GET', '/index/search?q=' + q)) as { hits: unknown[] }).hits).toHaveLength(0)
  }
  await a.dispose()
  await b.dispose()
})

test('a space page and a list row are found in contents and open in their space', async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada'), ben = unique(info, 'ben')
  await makeUser(baseURL!, ada)
  await makeUser(baseURL!, ben)
  const a = await api(baseURL!, ada, password)
  const title = unique(info, 'Harbour')
  const space = (await a.call('POST', '/spaces', { title, template: 'blank' })) as { id: number; slug: string }
  const made = (await a.call('POST', `/spaces/${space.id}/pages`, {
    kind: 'page', title: 'Mooring rules',
    content: { blocks: [{ id: 't1', kind: 'text', span: 3, text: 'Every visiting boat shows its heronmark pennant at the quay.' }] },
  })) as { id: number }
  // A draft is not found; the published page is.
  expect(((await a.call('GET', '/index/search?q=heronmark')) as { hits: unknown[] }).hits).toHaveLength(0)
  await a.call('POST', `/spaces/${space.id}/pages/${made.id}/publish`, {})
  await indexed(a, 'heronmark')

  await signIn(page, ada, password)
  await signedIn(page)
  await searchFor(page, info, 'heronmark')
  const group = page.getByRole('listbox', { name: 'Search results' }).getByRole('group', { name: 'In contents' })
  const hit = group.getByRole('option', { name: /Mooring rules/ })
  await expect(hit.locator('mark', { hasText: 'heronmark' })).toBeVisible()
  // Where it is: its space.
  await expect(hit).toContainText(title)
  await shot(page, info, 'search-07-space-page')
  await hit.click()
  await expect(page).toHaveURL(new RegExp(`/spaces/${space.slug}/pages/${made.id}$`))
  await expect(page.getByText('heronmark pennant')).toBeVisible()

  // A row of one of the space's lists is found too, and opens in its list.
  const list = (await a.call('POST', `/spaces/${space.id}/lists`, { title: 'Berths' })) as { id: number }
  const row = (await a.call('POST', `/spaces/${space.id}/lists/${list.id}/items`, { data: { title: 'Pontoon ternmark' } })) as { id: number }
  await indexed(a, 'ternmark')
  await page.goto('/')
  await searchFor(page, info, 'ternmark')
  const rowHit = group.getByRole('option', { name: /Pontoon/ })
  await expect(rowHit.locator('mark', { hasText: 'ternmark' })).toBeVisible()
  await expect(rowHit).toContainText('Berths')
  await shot(page, info, 'search-08-row')
  await rowHit.click()
  await expect(page).toHaveURL(new RegExp(`/spaces/${space.slug}/lists/${list.id}\\?item=${row.id}$`))
  await expect(page.getByText('Pontoon ternmark').first()).toBeVisible()

  // Ben has no grant on the space and finds nothing.
  const b = await api(baseURL!, ben, password)
  expect(((await b.call('GET', '/index/search?q=heronmark')) as { hits: unknown[] }).hits).toHaveLength(0)
  expect(((await b.call('GET', '/index/search?q=ternmark')) as { hits: unknown[] }).hits).toHaveLength(0)
  await a.dispose()
  await b.dispose()
})

test('the admin view of the search index', async ({ page, baseURL }, info) => {
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/index')
  await expect(page.getByRole('heading', { name: 'Search index', level: 1 })).toBeVisible()
  await expect(page.getByRole('switch', { name: 'Search contents by words' })).toBeVisible()
  const counts = page.getByLabel('Counts')
  await expect(counts.getByText('Indexed', { exact: true })).toBeVisible()
  // With text recognition off, what waits for it is not a backlog: the
  // tile says recognition is off, and no "Waiting" or "To recognise"
  // (review 2026-12-15, B4). Switched off here for the check, then put
  // back as it was.
  const admin = await api(baseURL!, 'admin', adminPassword())
  const was = ((await admin.call('GET', '/admin/index')) as { settings: Record<string, unknown> }).settings
  await admin.call('PUT', '/admin/index', { ...was, ocr: false })
  try {
    await page.reload()
    await expect(counts.getByText('Text recognition off', { exact: true })).toBeVisible()
    await expect(counts.getByText('Waiting', { exact: true })).toHaveCount(0)
    await expect(counts.getByText('To recognise', { exact: true })).toHaveCount(0)
    await shotThemes(page, info, 'search-04-admin-ocr-off')
  } finally {
    await admin.call('PUT', '/admin/index', was)
    await admin.dispose()
  }
  await page.reload()
  await expect(counts.getByText('Indexed', { exact: true })).toBeVisible()
  // Personal ranking is the admins' to switch off; on unless they do.
  await expect(page.getByRole('switch', { name: 'Personal ranking' })).toHaveAttribute('aria-checked', 'true')
  // A model brings its meaning cutoff: the stand-in's is not calibrated,
  // so 0 until one is typed; Off hides it. Not saved (that would embed).
  const cutoff = page.getByRole('spinbutton', { name: 'Least similarity for search by meaning' })
  const pages = page.getByRole('spinbutton', { name: 'Pages per PDF for search by meaning' })
  await expect(pages).toHaveValue('200')
  await pages.fill('1304')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.reload()
  await expect(pages).toHaveValue('1304')
  await pages.fill('200')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  const meaning = page.getByRole('combobox', { name: 'Search contents by meaning' })
  if (await meaning.isEnabled()) {
    await meaning.selectOption('standin-embed')
    await expect(cutoff).toHaveValue('0')
    await cutoff.fill('0.4')
    await shot(page, info, 'search-04-admin-cutoff')
    await meaning.selectOption('')
    await expect(cutoff).toBeHidden()
  }
  await shotThemes(page, info, 'search-04-admin')
})

// textPicture draws words in the page's canvas, as a photographed notice
// would show them, and returns the PNG.
async function textPicture(page: Page, lines: string[]) {
  const url = await page.evaluate((ls) => {
    const c = document.createElement('canvas')
    c.width = 1600
    c.height = 200 + ls.length * 140
    const g = c.getContext('2d')!
    g.fillStyle = '#fff'
    g.fillRect(0, 0, c.width, c.height)
    g.fillStyle = '#111'
    g.font = '96px sans-serif'
    ls.forEach((l, i) => g.fillText(l, 80, 180 + i * 140))
    return c.toDataURL('image/png')
  }, lines)
  return Buffer.from(url.split(',')[1], 'base64')
}

test('a picture of text is found once recognised in the background', async ({ page, baseURL }, info) => {
  // Recognition runs at the idle priority: on a busy machine it waits for
  // free processors.
  test.setTimeout(6 * 60_000)
  const admin = await api(baseURL!, 'admin', adminPassword())
  const st = (await admin.call('GET', '/admin/index')) as { ocrPossible: boolean; settings: Record<string, unknown> }
  test.skip(!st.ocrPossible, 'the PDF engine and its models are not built (scripts/build-pdf-engine.sh)')
  // As fast as the test server allows: the rates are what is tested in
  // Go; here, that a picture's words reach search.
  await admin.call('PUT', '/admin/index', { ...st.settings, ocr: true, ocrRateDay: 10000, ocrRateNight: 10000 })
  const cleo = unique(info, 'cleo')
  await makeUser(baseURL!, cleo)
  const c = await api(baseURL!, cleo, password)
  await page.goto('/')
  await c.call('POST', '/files/folder', { path: '/Photos' })
  await c.raw('PUT', '/files/content?path=' + encodeURIComponent('/Photos/notice.png'), await textPicture(page, ['PARKING PERMIT', 'VALID UNTIL MARCH']), 'image/png')
  // The admin's view says why, if it does not come: the lane paused for
  // the machine's load ("Text recognition paused: processors 93 %").
  const why = async () => JSON.stringify(await admin.call('GET', '/admin/index').then((s) => {
    const { toRecognise, recognised, ocrHeld } = s as Record<string, unknown>
    return { toRecognise, recognised, ocrHeld }
  }))
  await expect.poll(async () => ((await c.call('GET', '/index/search?q=permit')) as { hits: unknown[] }).hits.length,
    { timeout: 4 * 60_000, intervals: [1000], message: 'not found by its words; the index: ' + await why() }).toBe(1)

  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  await page.goto('/admin/index')
  await expect(page.getByRole('switch', { name: 'Text recognition' })).toHaveAttribute('aria-checked', 'true')
  await expect(page.getByRole('spinbutton', { name: 'Recognition by day, pages a minute' })).toBeVisible()
  await expect(page.getByLabel('Counts').getByText('Recognised', { exact: true })).toBeVisible()
  await shot(page, info, 'search-05-admin-recognition')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'search-06-admin-recognition-dark')
  await admin.call('PUT', '/admin/index', st.settings)
  await c.dispose()
  await admin.dispose()
})

// A result's lines stack, the name, then the folder, then the matched
// words, in the header's results and on the Search page: Safari's engine
// once shrank the folder line to nothing and drew the words over it (a
// wrapped snippet in a column of lines that hide their overflow; the
// mobile audit's search results). Run it on WebKit with E2E_WEBKIT=1.
test("a result's lines never overlap", async ({ page, baseURL }, info) => {
  const ada = unique(info, 'ada')
  await makeUser(baseURL!, ada)
  const a = await api(baseURL!, ada, password)
  await put(a, '/Projects/Board/Minutes.md', '# Board minutes\n\nThe quillcode for the archive room was changed on Tuesday, after the committee agreed that the old one had been shared too widely among the volunteers who help with the spring inventory and the yearly audit of the shelves.')
  await indexed(a, 'quillcode')
  await signIn(page, ada, password)
  await signedIn(page)

  // Each line starts at or below the end of the one above it, and none is
  // squeezed to nothing.
  async function stacked(lines: Locator[]) {
    let bottom = -Infinity
    for (const l of lines) {
      const b = (await l.boundingBox())!
      expect(b.height).toBeGreaterThan(8)
      expect(b.y).toBeGreaterThanOrEqual(bottom - 1)
      bottom = b.y + b.height
    }
  }

  await searchFor(page, info, 'quillcode')
  const hit = page.getByRole('listbox', { name: 'Search results' }).getByRole('option', { name: /Minutes\.md/ })
  await expect(hit.locator('mark', { hasText: 'quillcode' })).toBeVisible()
  await stacked([hit.locator('.result-title'), hit.locator('.result-text > .muted'), hit.locator('.result-snippet')])

  await page.goto('/search?q=quillcode')
  const row = page.locator('.search-list li', { hasText: 'Minutes.md' })
  await expect(row.locator('mark', { hasText: 'quillcode' })).toBeVisible()
  await stacked([row.locator('.list-title'), row.locator('.list-meta'), row.locator('.search-snippet')])
  await shot(page, info, 'search-lines-stacked')
})
