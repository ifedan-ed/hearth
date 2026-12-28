// The manual's screenshots (docs/manual/images): every screen the user
// and administration guides show, with made-up sample data only, light
// theme, on a computer (1440x900). Only when DESIGN_SHOTS=docs (the
// switch the test runner passes through); the pictures go to screenshots/docs/,
// and scripts/docs-images.mjs copies those the manual shows into
// docs/manual/images.
//
//   DESIGN_SHOTS=docs E2E_COPILOT_STANDIN=1 npx playwright test docs-shots --project=desktop
//
// A shot that cannot be taken here (its service is missing) is logged
// and skipped, so one missing service never costs the rest; the docs
// check (npm run docs:check) then names the picture that is missing.
import { expect, test, type Page } from '@playwright/test'
import { mkdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { audiobooks } from './audiobooks'
import { pickDay } from './booking'
import { madeUpChats, openChat } from './copilot-chats'
import { adminPassword, api, makeUser, password, placeShare, signIn, signedIn, section, openDetails, uploadFile } from './helpers'
import { showSamples } from './meetings-sample'
import { boxes, connect, deliver, message } from './mail'
import { savedPagesFor } from './savedpages'

test.skip(process.env.DESIGN_SHOTS !== 'docs', 'DESIGN_SHOTS is not docs')
// Each action waits 15 s at most, so one missing screen costs little.
test.use({ actionTimeout: 15_000 })
test.skip(({ viewport }) => (viewport?.width ?? 1440) < 1000, 'the manual shows the computer layout')

const dir = 'screenshots/docs'
const fx = (name: string) => readFileSync(join(import.meta.dirname, 'fixtures', name))
const missed: string[] = []

/** snap takes one picture of the page as it is, after it settles. */
async function snap(page: Page, name: string) {
  mkdirSync(dir, { recursive: true })
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await page.waitForTimeout(400)
  await page.mouse.move(0, 0)
  await page.screenshot({ path: `${dir}/${name}.png` })
}

/** shot runs one picture's steps; a failure is logged, not fatal. */
async function shot(page: Page, name: string, steps: () => Promise<void>) {
  try {
    await steps()
    await snap(page, name)
  } catch (e) {
    missed.push(`${name}: ${(e as Error).message.split('\n')[0]}`)
    await page.keyboard.press('Escape').catch(() => {})
  }
}

const day = (offset: number, hour: number, min = 0) => {
  const d = new Date()
  // Monday of this week, so a week view shows the events whatever today is.
  d.setDate(d.getDate() - ((d.getDay() + 6) % 7) + offset)
  return `${d.toISOString().slice(0, 10)}T${String(hour).padStart(2, '0')}:${String(min).padStart(2, '0')}:00`
}

type Seed = { ids: Record<string, number>; space: string; library: number; table: number; board: number; notePage: number }
let seeded: Promise<Seed> | null = null

/** The demo people and their sample data, once per run. */
async function seed(baseURL: string): Promise<Seed> {
  const me = await makeUser(baseURL, 'alex', { displayName: 'Alex Morgan', email: 'alex@hearth.test' })
  const sam = await makeUser(baseURL, 'sam', { displayName: 'Sam Okafor', email: 'sam@hearth.test' })
  await makeUser(baseURL, 'priya', { displayName: 'Priya Nair', email: 'priya@hearth.test' })
  const a = await api(baseURL, 'alex', password)
  const put = async (path: string, body: Buffer | string) => (await a.call('PUT', `/files/content?path=${encodeURIComponent(path)}`, body)).id as number
  for (const f of ['/Documents', '/Projects', '/Projects/Drafts', '/Holiday photos']) await a.call('POST', '/files/folder', { path: f })
  const ids: Record<string, number> = {
    plan: await put('/Projects/Project plan.pdf', fx('brochure.pdf')),
    report: await put('/Projects/Report.pdf', fx('doc.pdf')),
    form: await put('/Documents/Application form.pdf', fx('flat-form.pdf')),
    lease: await put('/Documents/Lease.pdf', fx('tenancy-request.pdf')),
    book: await put('/Documents/A short book.epub', fx('book.epub')),
    pdfbook: await put('/Documents/Field guide.pdf', fx('indented-book.pdf')),
    sunset: await put('/Holiday photos/Sunset.png', fx('sunset.png')),
    photo: await put('/Holiday photos/Harbour.png', fx('photo.png')),
  }
  await put('/Projects/Budget 2026.csv', 'item,cost\nVenue,1200\nCatering,400\nPrinting,150\n')
  await put('/Projects/Meeting notes.md', `# Meeting notes

The summer workshop will take place on **14 June** in the library.

## Decisions

- Keep the morning free for demonstrations.
- Open the garden for lunch.
- Print a copy of the programme for each guest.

## Preparations

- [x] Agree the budget
- [x] Book the library
- [ ] Confirm the speakers

## Invitations

Sam will send the first invitations on Monday.`)
  await put('/Projects/Timeline.txt', `Summer workshop

March
Agree a date with the library and confirm the room.
Ask each speaker for a short introduction.

April
Send invitations to the local schools.
Check the seating plan with the library team.

May
Collect replies and arrange lunch.
Print the programme and name badges.

14 June
The doors open at 9 am. Sam will meet the speakers at reception.`)
  await put('/Projects/Drafts/Outline.md', '# Outline\n')
  await a.call('POST', '/shares', { path: '/Projects', type: 'user', withId: sam.id, permissions: 3 }).catch(() => {})
  await a.call('POST', '/shares', { path: '/Projects/Report.pdf', type: 'link', permissions: 1, label: 'For the board' })

  // Someone else's folder, shared with Alex and added to their files.
  const s = await api(baseURL, 'sam', password)
  await s.call('POST', '/files/folder', { path: '/Club plans' })
  const sh = await s.call('POST', '/shares', { path: '/Club plans', type: 'user', withId: me.id, permissions: 1 })
  await s.dispose()
  await placeShare(baseURL, 'alex', sh.id)

  const cols = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  const cal = cols.find((c) => c.kind === 'calendar')!.id
  const events: [string, number, number, number, number, string?][] = [
    ['Team stand-up', 0, 9, 0, 30], ['Team stand-up', 1, 9, 0, 30], ['Team stand-up', 2, 9, 0, 30], ['Team stand-up', 3, 9, 0, 30],
    ['Budget review', 1, 11, 0, 60, 'Room 2'], ['Lunch with Priya', 2, 12, 30, 60], ['Planning workshop', 3, 14, 0, 120, 'The Old Mill'],
    ['Dentist', 4, 16, 0, 45],
  ]
  for (const [title, d, h, m, len, location] of events) {
    const end = new Date(`${day(d, h, m)}Z`)
    end.setMinutes(end.getMinutes() + len)
    await a.call('POST', `/pim/calendars/${cal}/events`, { title, start: day(d, h, m), end: end.toISOString().slice(0, 19), timeZone: 'UTC', ...(location ? { location } : {}) })
  }
  const book = cols.find((c) => c.kind === 'addressbook')!.id
  for (const [fn, email, phone, org] of [
    ['Sam Okafor', 'sam@example.org', '+44 20 7946 0101', 'Contoso'], ['Priya Nair', 'priya@example.org', '+44 20 7946 0102', 'Contoso'],
    ['Jordan Lee', 'jordan@example.org', '+1 555 0103', 'Fabrikam'], ['Maria Garcia', 'maria@example.org', '+34 600 000 104', ''],
    ['Tomás Silva', 'tomas@example.org', '', 'Northwind'], ['Aiko Tanaka', 'aiko@example.org', '+81 3 0000 0106', ''],
    ['Chen Wei', 'chen@example.org', '', 'Fabrikam'], ['Fatima Bello', 'fatima@example.org', '+234 800 000 0108', 'Contoso'],
  ]) await a.call('POST', '/contacts', { book, contact: { fn, emails: [{ type: 'work', value: email }], ...(phone ? { phones: [{ type: 'cell', value: phone }] } : {}), ...(org ? { org } : {}) } })
  for (const [summary, due, priority] of [['Send the invoice', 1, 1], ['Book the venue', 2, 0], ['Review the budget', 0, 0], ['Order name badges', 4, 0], ['Call the printer', 0, 0]] as const) {
    await a.call('POST', '/tasks', { list: cal, task: { summary, ...(due ? { due: day(due + 7, 0).slice(0, 10) } : {}), ...(priority ? { priority } : {}) } })
  }

  const team = (await a.call('POST', '/teams', { name: 'Marketing', description: 'Campaigns, events and the brand' })).team
  const space = await a.call('GET', `/space-of-team/${team.id}`)
  const lib = (await a.call('GET', `/spaces/${space.id}/contents`)).libraries[0].id as number
  for (const f of ['Brand guide.pdf', 'Campaign brief.md', 'Logo.png']) {
    await a.call('PUT', `/spaces/${space.id}/libraries/${lib}/content?path=${encodeURIComponent('/' + f)}`, f.endsWith('.png') ? fx('photo.png') : f.endsWith('.pdf') ? fx('brochure.pdf') : '# Campaign brief\n')
  }

  const nb = await a.call('POST', '/notes/notebooks', { name: 'Project' })
  const notePage = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Kick-off meeting' })
  for (const t of ['Ideas for the launch', 'Supplier list', 'Questions for the venue']) await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: t })

  const table = await a.call('POST', '/tables', { title: 'Event tasks', template: 'tasks' })
  await a.call('POST', `/tables/${table.id}/rows`, { rows: [
    { title: 'Book the venue', status: 'In progress' }, { title: 'Send invitations', status: 'In progress' }, { title: 'Order catering', status: 'Not started' },
    { title: 'Print programmes', status: 'Not started' }, { title: 'Arrange parking', status: 'In progress' }, { title: 'Hire a photographer', status: 'Not started' },
  ] }).catch(() => {})

  const board = await a.call('POST', '/deck/boards', { title: 'Website relaunch', color: '#0f6cbd' })
  const stacks: number[] = []
  for (const t of ['To do', 'Doing', 'Done']) stacks.push((await a.call('POST', `/deck/boards/${board.id}/stacks`, { title: t })).id)
  const cards: [number, string, string?][] = [[0, 'Write the About page'], [0, 'Choose photos', 'Pick six from the shoot'], [0, 'Check links'], [1, 'New navigation', '- [x] Draft\n- [ ] Review\n- [ ] Ship'], [1, 'Contact form'], [2, 'Pick a typeface'], [2, 'Colour palette']]
  for (const [st, title, description] of cards) await a.call('POST', `/deck/stacks/${stacks[st]}/cards`, { title, ...(description ? { description } : {}) })

  await a.dispose()
  return { ids, space: space.slug as string, library: lib, table: table.id as number, board: board.id as number, notePage: notePage.id as number }
}

async function asAlex(page: Page, baseURL: string) {
  seeded ??= seed(baseURL)
  const s = await seeded
  await page.emulateMedia({ colorScheme: 'light' })
  await signIn(page, 'alex', password)
  await signedIn(page)
  return s
}

test('signed out', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await shot(page, 'signin', async () => {
    await page.goto('/')
    await expect(page.getByLabel('Username or email')).toBeVisible()
  })
})

test('resizing a landscape picture to a square', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  await shot(page, 'photos-resize-fit', async () => {
    // The sample is the same CC0 picture as on sign-in (Sergei Akulich).
    const photo = readFileSync(join(import.meta.dirname, '../src/screens/signin/photos/azure-lake-1600.jpg'))
    await uploadFile(baseURL!, 'alex', '/Documents/Azure lake.jpg', photo)
    await page.goto('/files/all/Documents')
    await page.getByRole('link', { name: 'Azure lake.jpg', exact: true }).click()
    const viewer = page.getByRole('dialog', { name: 'Azure lake.jpg' })
    await expect(viewer.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
    await viewer.getByRole('button', { name: 'Edit', exact: true }).click()
    const editor = page.getByRole('dialog', { name: 'Edit Azure lake.jpg' })
    await editor.getByRole('checkbox', { name: 'Keep proportions' }).uncheck()
    await editor.getByLabel('Width (px)').fill('800')
    await editor.getByLabel('Height (px)').fill('800')
    await editor.getByLabel('Height (px)').blur()
    await expect(editor.getByRole('radio', { name: 'Fit', exact: true })).toBeChecked()
    await expect(editor.getByLabel('Result size')).toHaveText('800 × 800 px')
    await expect(editor.locator('canvas.ed-canvas')).toHaveAttribute('data-drawn', /\d+/)
  })
})

test('making things of pictures', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  // CC0 photos, as on sign-in (src/screens/signin/photos/LICENCES.md).
  const names = { 'Azure lake.jpg': 'azure-lake', 'Alpine valley.jpg': 'alpine-valley', 'Mountain reflection.jpg': 'mountain-reflection' }
  const a = await api(baseURL!, 'alex', password)
  await a.call('POST', '/files/folder', { path: '/Mountains' })
  for (const [name, file] of Object.entries(names)) {
    await uploadFile(baseURL!, 'alex', `/Mountains/${name}`, readFileSync(join(import.meta.dirname, `../src/screens/signin/photos/${file}-1600.jpg`)))
  }
  const choose = async (chosen: string[], action: string) => {
    await page.goto('/files/all/Mountains')
    for (const n of chosen) await page.getByRole('row').filter({ has: page.getByRole('link', { name: n, exact: true }) }).getByRole('checkbox').dispatchEvent('click')
    await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: action, exact: true }).click()
  }
  await shot(page, 'pdf-from-pictures', async () => {
    await choose(Object.keys(names), 'Make PDF')
    const dlg = page.getByRole('dialog', { name: 'Make PDF' })
    await dlg.getByLabel('Margins').selectOption('Narrow')
    await dlg.getByLabel('Name').fill('Mountains')
    await expect(dlg.locator('.pages img').last()).toBeVisible()
  })
  await shot(page, 'photos-meme', async () => {
    await choose(['Azure lake.jpg'], 'Make a meme')
    const ed = page.getByRole('dialog', { name: 'Edit Azure lake.jpg' })
    await ed.getByRole('textbox', { name: 'Text', exact: true }).fill('Out of office')
    await ed.getByRole('radio', { name: 'Bottom' }).click()
    await ed.getByRole('textbox', { name: 'Text', exact: true }).fill('Back when the lake is empty')
    await page.waitForFunction(() => document.fonts.check('100px Anton'))
  })
  await shot(page, 'photos-collage', async () => {
    await choose(Object.keys(names), 'Make a collage')
    const ed = page.getByRole('dialog', { name: 'Make a collage' })
    await ed.getByRole('slider', { name: 'Round corners' }).fill('2')
    await expect(ed.locator('.co-cell img[style*="width"]')).toHaveCount(3)
    await ed.getByRole('button', { name: 'Alpine valley.jpg' }).click()
  })
  await shot(page, 'photos-svg', async () => {
    await choose(['Mountain reflection.jpg'], 'Turn into SVG')
    const ed = page.getByRole('dialog', { name: 'Turn into SVG' })
    await ed.getByRole('radio', { name: 'Photo' }).click()
    await expect(ed.locator('.tr-result')).toContainText('SVG,', { timeout: 14_000 })
    await expect(ed.locator('.ed-stage')).toHaveAttribute('aria-busy', 'false', { timeout: 14_000 })
  })
})

test('text and Markdown editors', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  for (const [file, field, picture] of [
    ['Timeline.txt', 'Text', 'text-editor'],
    ['Meeting notes.md', 'Markdown', 'markdown-editor'],
  ]) {
    await shot(page, picture, async () => {
      await page.goto('/files/all/Projects')
      await page.getByRole('link', { name: file, exact: true }).click()
      const v = page.getByRole('dialog', { name: file })
      await v.getByRole('button', { name: 'Edit', exact: true }).click()
      const source = v.getByRole('textbox', { name: field, exact: true })
      await expect(source).toBeVisible()
      if (field === 'Markdown') await expect(v.getByRole('article', { name: 'Preview' })).toContainText('Invitations')
      await source.blur()
    })
    const dialog = page.getByRole('dialog', { name: file })
    if (await dialog.isVisible()) await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  }
})

test('home, files and sharing', async ({ page, baseURL }) => {
  test.setTimeout(240_000)
  await asAlex(page, baseURL!)
  await shot(page, 'home', async () => {})
  await shot(page, 'home-files-first', async () => {})
  await shot(page, 'files-folder', async () => {
    await page.goto('/files/all/Projects')
    await openDetails(page, 'Report.pdf')
  })
  await shot(page, 'sharing-panel', async () => {
    await page.goto('/files/all')
    const details = await openDetails(page, 'Projects')
    await section(details, 'Sharing')
  })
  await shot(page, 'search-results', async () => {
    await page.goto('/files/all')
    await page.getByPlaceholder('Search', { exact: true }).first().fill('budget')
    await expect(page.getByRole('option', { name: /^Files \d+\+?, show all$/ })).toBeVisible({ timeout: 15_000 })
  })
  await shot(page, 'search-page', async () => {
    await page.goto('/search?q=budget')
    await expect(page.getByText(/^\d+\+? results$/)).toBeVisible({ timeout: 15_000 })
  })
})

test('settings', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  await shot(page, 'settings', async () => {
    await page.goto('/settings/profile')
    await expect(page.getByLabel('Display name')).toBeVisible()
  })
  await shot(page, 'settings-two-factor', async () => {
    await page.goto('/settings/security')
    await expect(page.getByText('Backup codes').first()).toBeVisible()
  })
  await shot(page, 'settings-appearance', async () => {
    await page.goto('/settings/appearance')
    await expect(page.getByText('Home layout')).toBeVisible()
  })
})

test('spaces, notes, tables, deck', async ({ page, baseURL }) => {
  test.setTimeout(180_000)
  const s = await asAlex(page, baseURL!)
  await shot(page, 'spaces-home', async () => {
    await page.goto(`/spaces/${s.space}`)
    await expect(page.getByRole('heading', { name: 'Marketing' }).first()).toBeVisible()
  })
  await shot(page, 'spaces-document', async () => {
    await page.goto(`/spaces/${s.space}/libraries/${s.library}`)
    await page.getByRole('grid', { name: 'Files' }).getByRole('button', { name: 'Brand guide.pdf' }).click()
    await expect(page).toHaveURL(/\/pdf\/\d+/)
    await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  })
  // The space published to the web, as a reader with no account sees it
  // (the server's own pages: the same browser shows them signed in too).
  await shot(page, 'spaces-published', async () => {
    const a = await api(baseURL!, 'alex', password)
    const at = await a.call('GET', `/space-at/${s.space}`)
    const link = await a.call('POST', `/spaces/${at.space.id}/public-links`, { kind: 'space' })
    await a.dispose()
    await page.goto(link.path)
    await expect(page.getByRole('navigation', { name: 'Space' })).toBeVisible()
  })
  await shot(page, 'notes', async () => {
    await page.goto(`/notes/p/${s.notePage}`)
    await page.waitForTimeout(1000)
  })
  await shot(page, 'notes-diary', async () => {
    const a = await api(baseURL!, 'alex', password)
    const nb = await a.call('POST', '/notes/notebooks', { name: 'Diary', kind: 'diary' })
    const text = ['Walked to the market before the rain.', 'Called Sam about the venue.', 'Finished the supplier list.', 'A quiet day.']
    for (const [i, n] of [0, 1, 2, 5].entries()) {
      const day = new Date(Date.now() - n * 86_400_000).toISOString().slice(0, 10)
      const { id } = await a.call('PUT', `/notes/sections/${nb.sections[0].id}/days/${day}`)
      await a.call('PUT', `/notes/pages/${id}`, { doc: { type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text: text[i] }] }] } })
    }
    await a.dispose()
    await page.goto(`/notes/s/${nb.sections[0].id}`)
    await page.getByRole('button', { name: 'Today' }).click()
    await expect(page.getByRole('textbox', { name: 'Page text' })).toContainText('market')
  })
  await shot(page, 'notes-tags', async () => {
    const a = await api(baseURL!, 'alex', password)
    const pages = (await a.call('GET', '/notes/recent')).pages.filter((p: { notebook: string }) => p.notebook === 'Project')
    for (const [i, tags] of [['launch', 'venue'], ['launch'], ['launch/budget'], ['venue']].entries()) {
      for (const addTag of pages[i] ? tags : []) await a.call('PATCH', `/notes/pages/${pages[i].id}`, { addTag })
    }
    await a.dispose()
    await page.goto(`/notes/p/${pages[0].id}?t=launch`)
    await expect(page.getByRole('list', { name: 'Pages tagged launch' }).getByRole('link')).toHaveCount(3)
    await expect(page.getByRole('group', { name: 'Tags' }).getByRole('link', { name: '#venue' })).toBeVisible()
  })
  await shot(page, 'tables-grid', async () => {
    await page.goto(`/tables/${s.table}`)
    await expect(page.getByText('Send invitations')).toBeVisible()
  })
  await shot(page, 'deck-board', async () => {
    await page.goto(`/deck/board/${s.board}`)
    await expect(page.getByText('New navigation')).toBeVisible()
  })
  await shot(page, 'deck-card', async () => {
    await page.getByText('New navigation').click()
    await page.waitForTimeout(800)
  })
})

// Meetings of every service cannot be made here: the page shows samples.
test('meetings', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  await showSamples(page)
  await shot(page, 'meetings-coming', async () => {
    await page.goto('/meetings')
    await expect(page.locator('.mtg-row').first()).toBeVisible()
  })
  await shot(page, 'meetings-past', async () => {
    await page.goto('/meetings/past')
    await page.getByRole('link', { name: 'Extension: first look at the drawings', exact: true }).click()
    await expect(page.getByText('Only you')).toBeVisible()
  })
})

test('calendar, contacts, tasks, appointments', async ({ page, baseURL }) => {
  await asAlex(page, baseURL!)
  await shot(page, 'calendar-week', async () => {
    await page.goto('/calendar')
    await expect(page.getByText('Budget review').first()).toBeVisible()
  })
  await shot(page, 'calendar-event-editor', async () => {
    await page.getByRole('button', { name: /^New event/ }).first().click()
    await page.getByLabel('Title').fill('Team meeting')
    await page.getByLabel('Location').fill('Room 2').catch(() => {})
  })
  await page.keyboard.press('Escape')
  await shot(page, 'calendar-appointment-type', async () => {
    await page.goto('/appointments')
    await page.getByRole('button', { name: 'New page' }).click()
    await page.getByLabel('Name', { exact: true }).fill('Phone consultation')
    await page.getByRole('checkbox', { name: 'In person' }).check()
    await page.getByLabel('Location').fill('Room 2, Main building')
    await page.getByRole('checkbox', { name: 'Phone, I call them' }).check()
    await page.getByLabel('Name', { exact: true }).blur()
  })
  await shot(page, 'calendar-appointments', async () => {
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('link', { name: 'Phone consultation' })).toBeVisible()
    await expect(page.getByText('Saved', { exact: true })).toBeHidden()
  })
  await shot(page, 'calendar-booking-page', async () => {
    const alex = await api(baseURL!, 'alex', password)
    await page.goto((await alex.call('GET', '/appointments/pages')).pages[0].url)
    await pickDay(page, 3)
    await page.locator('.slots .slot').nth(1).click()
  })
  await shot(page, 'calendar-booking-details', async () => {
    await page.locator('.slots .next').click()
    await page.getByLabel('Name').fill('Priya Nair')
    await page.getByLabel('Email').fill('priya@hearth.test')
    await page.getByRole('radio', { name: /^Phone call/ }).check()
    await page.getByLabel('Email').blur()
  })
  await shot(page, 'contacts', async () => {
    await page.goto('/contacts')
    await page.getByText('Priya Nair').first().click()
  })
  await shot(page, 'contacts-editor', async () => {
    await page.getByRole('button', { name: /^Edit/ }).first().click()
  })
  await page.keyboard.press('Escape')
  await shot(page, 'tasks', async () => {
    await page.goto('/tasks')
    await page.getByRole('button', { name: 'All tasks' }).or(page.getByText('All tasks')).first().click()
    await page.getByText('Send the invoice').first().click()
  })
})

test('forms', async ({ page, baseURL, request }) => {
  await asAlex(page, baseURL!)
  const a = await api(baseURL!, 'alex', password)
  const f = await a.call('POST', '/forms', { title: 'Launch party' })
  await a.call('PUT', `/forms/${f.id}`, { version: f.version, title: 'Launch party', description: 'Tell us if you can come, so we can plan the food.', body: { sections: [{ id: 's1', questions: [
    { id: 'come', kind: 'single', title: 'Can you come?', required: true, choices: ['Yes', 'No', 'Not sure yet'] },
    { id: 'guests', kind: 'number', title: 'How many guests will you bring?', min: 0, max: 3, showIf: { match: 'all', conditions: [{ question: 'come', op: 'is', value: 'Yes' }] } },
    { id: 'food', kind: 'multiple', title: 'What would you like to eat?', choices: ['Vegetarian', 'Fish', 'Meat'], other: true },
    { id: 'most', kind: 'ranking', title: 'What matters most at a party?', choices: ['Music', 'Food', 'Company'] },
    { id: 'rate', kind: 'scale', title: 'How was the last party?', min: 1, max: 5, lowLabel: 'Not great', highLabel: 'Great' },
    { id: 'notes', kind: 'long', title: 'Anything else?' },
  ] }] } })
  await a.call('PUT', `/forms/${f.id}/settings`, { state: 'open', audience: 'anyone', thanks: 'Thank you, see you there.' })
  const answers: Record<string, string | string[]>[] = [
    { come: 'Yes', guests: '1', food: ['Fish'], rate: '5', notes: 'Can we have music?', 'most.0': '2', 'most.1': '3', 'most.2': '1' },
    { come: 'Yes', guests: '2', food: ['Vegetarian', 'Other'], 'food.other': 'Rice', rate: '4', 'most.0': '1', 'most.1': '3', 'most.2': '2' },
    { come: 'Not sure yet', food: ['Meat'], rate: '4', notes: 'I will know next week.', 'most.0': '3', 'most.1': '2', 'most.2': '1' },
    { come: 'No', rate: '3' },
  ]
  for (const ans of answers) {
    const form = new URLSearchParams()
    for (const [k, v] of Object.entries(ans)) for (const x of [v].flat()) form.append(`q.${k}`, x)
    await request.post(f.address, { headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, data: form.toString(), maxRedirects: 0 })
  }
  await a.dispose()
  await shot(page, 'forms-editor', async () => {
    await page.goto(`/forms/${f.id}`)
    await page.getByRole('button', { name: /^Edit question: How many guests/ }).click()
    await page.waitForTimeout(500)
  })
  await shot(page, 'forms-answers', async () => {
    await page.goto(`/forms/${f.id}/answers`)
    await expect(page.getByText('4 answers', { exact: true })).toBeVisible()
  })
  await shot(page, 'forms-settings', async () => {
    await page.goto(`/forms/${f.id}/settings`)
    await page.waitForTimeout(500)
  })
  await shot(page, 'forms-fill', async () => {
    await page.goto(f.address)
    await page.getByText('Yes', { exact: true }).click()
  })
})

test('PDF, signing and the reader', async ({ page, baseURL }) => {
  test.setTimeout(240_000)
  const s = await asAlex(page, baseURL!)
  await shot(page, 'pdf-start', async () => {
    await page.goto('/pdf')
    await expect(page.locator('.pdf-recent img').first()).toBeVisible({ timeout: 30_000 })
    await page.waitForTimeout(3000)
  })
  await shot(page, 'pdf-merge', async () => {
    await page.goto('/pdf?tool=merge')
    const pick = page.getByRole('dialog', { name: 'PDFs to merge' })
    await pick.getByRole('option', { name: 'Project plan.pdf' }).click()
    await pick.getByRole('option', { name: 'Lease.pdf' }).click()
    await page.waitForTimeout(3000)
  })
  await shot(page, 'pdf-workspace', async () => {
    await page.goto(`/pdf/${s.ids.plan}`)
    await expect(page.locator('.pdf-pageno')).toBeVisible({ timeout: 30_000 })
  })
  await shot(page, 'pdf-print', async () => {
    await page.goto(`/pdf/${s.ids.plan}`)
    await expect(page.locator('.pdf-pageno')).toBeVisible({ timeout: 30_000 })
    await page.getByRole('button', { name: 'Print', exact: true }).click()
    const d = page.getByRole('dialog', { name: 'Print', exact: true })
    await d.getByRole('radio', { name: 'Pages', exact: true }).check()
    await d.getByLabel('Page numbers').fill('1')
  })
  await shot(page, 'pdf-prepare-form', async () => {
    await page.goto(`/pdf/${s.ids.lease}`)
    await expect(page.locator('.pdf-pageno')).toBeVisible({ timeout: 30_000 })
    await page.getByRole('button', { name: 'Prepare form' }).first().click()
  })
  await shot(page, 'pdf-save-copy', async () => {
    await page.goto(`/pdf/${s.ids.lease}`)
    await expect(page.locator('.pdf-pageno')).toBeVisible({ timeout: 30_000 })
    await page.getByRole('button', { name: 'Save options' }).click()
  })
  await shot(page, 'pdf-sign-yourself', async () => {
    await page.goto(`/pdf/signing/sign?file=${s.ids.lease}`)
    await page.waitForTimeout(4000)
  })
  await shot(page, 'pdf-request', async () => {
    await page.goto(`/pdf/signing/new?file=${s.ids.lease}`)
    await page.waitForTimeout(4000)
  })
  await shot(page, 'reader-book', async () => {
    await page.goto(`/reader/${s.ids.book}`)
    await page.waitForTimeout(2500)
  })
  await shot(page, 'reader-library', async () => {
    await page.goto('/files/library')
    await page.waitForTimeout(1500)
  })
  // An audiobook, made in the run (audiobooks.ts: tones, no one's book).
  await shot(page, 'reader-audiobook', async () => {
    const id = await uploadFile(baseURL!, 'alex', '/Documents/The Lighthouse.m4b', audiobooks().m4b)
    await page.goto(`/reader/${id}`)
    await expect(page.getByRole('heading', { name: 'The Lighthouse' })).toBeVisible()
    await page.waitForTimeout(1000)
  })
})

test('photos', async ({ page, baseURL }) => {
  test.setTimeout(180_000)
  await asAlex(page, baseURL!)
  const alex = await api(baseURL!, 'alex', password)
  // CC0 photos, as on sign-in (src/screens/signin/photos/LICENCES.md).
  const landscapes = { '/Photos': ['alpine-valley', 'azure-lake', 'blue-folds', 'lapland-aurora'], '/Holiday photos': ['aoraki-sunrise', 'big-sur-fog', 'mountain-reflection'] }
  for (const [folder, names] of Object.entries(landscapes)) {
    await alex.call('POST', '/files/folder', { path: folder }).catch(() => {})
    for (const name of names) await uploadFile(baseURL!, 'alex', `${folder}/${name}.jpg`, readFileSync(join(import.meta.dirname, `../src/screens/signin/photos/${name}-1600.jpg`)))
  }
  const drawn = async (folder: string) => {
    const n = async () => (await alex.call('GET', `/photos/timeline?folder=${encodeURIComponent(folder)}`)).count as number
    await expect.poll(n, { timeout: 60_000 }).toBeGreaterThanOrEqual(folder === '/' ? 7 : 3)
    await expect(page.locator('.ph-tile img.in')).toHaveCount(await n(), { timeout: 60_000 })
  }
  await shot(page, 'photos-timeline', async () => {
    await page.goto('/photos')
    await drawn('/')
  })
  await shot(page, 'photos-upload', async () => {
    await page.getByRole('button', { name: 'Upload', exact: true }).click()
    await expect(page.getByRole('menuitem', { name: 'Choose folder…' })).toBeVisible()
  })
  await page.keyboard.press('Escape')
  await shot(page, 'photos-viewer', async () => {
    await page.locator('.ph-tile .ph-open').first().click()
    await page.waitForTimeout(1500)
  })
  await shot(page, 'photos-folder', async () => {
    await page.goto('/files/all/Holiday%20photos?view=timeline')
    await drawn('/Holiday photos')
  })
  // A connected Immich: the stand-in's large library.
  const { defaultUrl } = await alex.call('GET', '/immich')
  await alex.call('PUT', '/immich', { url: defaultUrl, key: 'standin-immich-large' })
  await shot(page, 'photos-immich', async () => {
    await page.goto('/photos')
    await page.getByRole('tab', { name: 'Immich' }).click()
    await expect(page.locator('.ph-tile img.in').first()).toBeVisible()
    await page.waitForTimeout(1500)
  })
  await alex.call('DELETE', '/immich')
  await alex.dispose()
})

test('copilot', async ({ page, baseURL }) => {
  test.skip(!process.env.E2E_COPILOT_STANDIN, 'the Copilot needs the stand-in model')
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/auth/confirm', { password: adminPassword() })
  await admin.call('PUT', '/admin/copilot', { enabled: true, office: false, model: process.env.E2E_COPILOT_MODEL || 'standin' })
  await admin.dispose()
  await asAlex(page, baseURL!)
  await shot(page, 'copilot-panel', async () => {
    await page.goto('/files/all/Projects')
    await page.getByRole('button', { name: 'Copilot', exact: true }).click()
    const panel = page.getByRole('complementary', { name: 'Copilot' })
    await panel.getByRole('textbox').fill('Find the budget file in my projects')
    await panel.getByRole('textbox').press('Enter')
    await page.waitForTimeout(4000)
  })
  await madeUpChats(page)
  await shot(page, 'copilot-chats', async () => {
    await page.goto(`/copilot/c/${openChat}`)
    await page.getByRole('navigation', { name: 'Chats' }).getByRole('button', { name: 'Cardiology', exact: true }).click()
    await expect(page.getByRole('link', { name: 'ECG leads' })).toBeVisible()
  })
})

test('mail', async ({ page, baseURL }) => {
  test.setTimeout(180_000)
  await asAlex(page, baseURL!)
  await shot(page, 'mail-add-mailbox', async () => {
    await page.goto('/mail/settings/add')
    await page.waitForTimeout(800)
  })
  const list = boxes()
  if (!list.length) {
    missed.push('mail-inbox, mail-composer, mail-invitation: no test mail server')
    return
  }
  const [box] = list
  const mails: [string, string, string][] = [
    ['Sam Okafor', 'Venue for June', 'The Old Mill has the main hall free on the 14th.'],
    ['Priya Nair', 'Budget figures', 'Here are the numbers we talked about.'],
    ['Jordan Lee', 'Printing quote', 'Quote attached for 500 programmes.'],
    ['Maria Garcia', 'Photos from the shoot', 'A first selection is in the shared folder.'],
    ['Contoso Events', 'Your booking is confirmed', 'Booking reference 4821.'],
    ['Aiko Tanaka', 'Speaker list', 'Two more speakers said yes.'],
  ]
  for (const [fromName, subject, text] of mails) await deliver(box, message({ from: `${fromName.split(' ')[0].toLowerCase()}@example.org`, fromName, to: box.login, subject, text }))
  await connect(baseURL!, 'alex', password, [box])
  await shot(page, 'mail-inbox', async () => {
    await page.goto('/mail')
    await page.getByRole('option').filter({ hasText: 'Venue for June' }).first().click({ timeout: 30_000 })
  })
  await shot(page, 'mail-person-card', async () => {
    await page.getByRole('option').filter({ hasText: 'Printing quote' }).first().click()
    await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'Jordan Lee', exact: true }).click()
    await page.getByRole('dialog', { name: 'Jordan Lee' }).getByRole('button', { name: 'Add to contacts' }).waitFor()
  })
  await page.keyboard.press('Escape')
  await shot(page, 'mail-composer', async () => {
    await page.getByRole('button', { name: /^New message|^Compose/ }).first().click()
    await page.getByLabel('Subject').fill('Project plan')
    await page.waitForTimeout(500)
  })
})

test('references', async ({ page, baseURL }) => {
  test.setTimeout(120_000)
  await asAlex(page, baseURL!)
  // Alex's library: a project's collections, a few made-up papers, and
  // one paper twice (as PubMed and a publisher give it).
  const a = await api(baseURL!, 'alex', password)
  const lib = ((await a.call('GET', '/references/libraries')) as { libraries: { id: number; team?: number }[] }).libraries.find((l) => !l.team)!.id
  const made = async (name: string, parent?: number) => ((await a.call('POST', `/references/libraries/${lib}/collections`, { name, parent })) as { id: number }).id
  const review = await made('Literature review')
  const methods = await made('Methods', review)
  await made('Grant proposal')
  const add = (csl: Record<string, unknown>, collection?: number) => a.call('POST', `/references/libraries/${lib}/items`, { csl: { type: 'article-journal', ...csl }, collection })
  await add({ title: 'Remote patient monitoring in heart failure: a randomised trial', author: [{ family: 'Okafor', given: 'Sam' }], 'container-title': 'Contoso Medical Journal', issued: { 'date-parts': [[2024, 3]] }, DOI: '10.5555/cmj.2024.031' }, review)
  await add({ title: 'Sampling strategies for community health surveys', author: [{ family: 'Nair', given: 'Priya' }], 'container-title': 'Contoso Methods', issued: { 'date-parts': [[2023]] } }, methods)
  await add({ title: 'Telehealth adoption among rural clinics', author: [{ family: 'Morgan', given: 'A' }, { family: 'Nair', given: 'P' }], 'container-title': 'Contoso Health Rev', issued: { 'date-parts': [[2022, 9]] }, PMID: '99000001', DOI: '10.5555/chr.2022.9' }, review)
  await add({ title: 'Telehealth Adoption Among Rural Clinics', author: [{ family: 'Morgan', given: 'Alex' }, { family: 'Nair', given: 'Priya' }, { family: 'Okafor', given: 'Sam' }], 'container-title': 'Contoso Health Review', issued: { 'date-parts': [[2022, 9, 14]] }, DOI: '10.5555/CHR.2022.9', abstract: 'Rural clinics adopted telehealth unevenly.' }, review)
  await a.dispose()
  await shot(page, 'references-library', async () => {
    await page.goto(`/references/${lib}/c/${review}`)
    await expect(page.getByRole('heading', { level: 1, name: 'Literature review' })).toBeVisible()
  })
  await shot(page, 'references-add', async () => {
    await page.getByRole('button', { name: 'Add reference', exact: true }).click()
    const d = page.getByRole('dialog', { name: 'Add references' })
    await expect(d.getByText('Literature review', { exact: true })).toBeVisible()
    await d.getByLabel('DOI, PMID, PMCID, arXiv or ISBN').fill('10.5555/cmj.2025.034\n99000002\n10.5555/chr.2025.8')
  })
  await shot(page, 'references-duplicates', async () => {
    await page.goto(`/references/${lib}/duplicates`)
    await expect(page.getByText('Same DOI')).toBeVisible()
  })
  await shot(page, 'references-merge', async () => {
    await page.getByRole('button', { name: 'Merge' }).click()
    await expect(page.getByRole('group', { name: 'Authors' })).toBeVisible()
  })
  await page.keyboard.press('Escape')
})

test('saved pages', async ({ page, baseURL }) => {
  test.setTimeout(180_000)
  seeded ??= seed(baseURL!)
  await seeded
  // The stand-in archive's made-up pages.
  await savedPagesFor(baseURL!, 'alex')
  await asAlex(page, baseURL!)
  await shot(page, 'saved-pages', async () => {
    await page.goto('/files/saved')
    await expect(page.getByRole('list', { name: 'Saved pages' })).toBeVisible()
  })
  await shot(page, 'saved-pages-settings', async () => {
    await page.goto('/settings/saved-pages')
    await page.getByRole('button', { name: 'Test connection' }).click()
    await expect(page.getByText(/^ArchiveBox 0/)).toBeVisible()
  })
})

test('administration', async ({ page, baseURL }) => {
  test.setTimeout(240_000)
  seeded ??= seed(baseURL!)
  await seeded
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/auth/confirm', { password: adminPassword() })
  for (const g of ['Finance', 'Nursing']) await admin.call('POST', '/admin/groups', { name: g }).catch(() => {})
  await admin.dispose()
  await savedPagesFor(baseURL!)
  await page.emulateMedia({ colorScheme: 'light' })
  await signIn(page, 'admin', adminPassword())
  await signedIn(page)
  const open = async (id: string) => {
    await page.goto(`/admin/${id}`)
    await page.waitForTimeout(800)
  }
  await shot(page, 'admin-user', async () => {
    await open('users')
    await page.getByText('Alex Morgan').first().click()
  })
  await page.keyboard.press('Escape')
  await shot(page, 'admin-invite', async () => {
    await open('invites')
    await page.getByRole('button', { name: /^Invite/ }).first().click()
  })
  await page.keyboard.press('Escape')
  await backupsFor(page)
  for (const id of ['security', 'signin', 'mailboxes', 'audit', 'holds', 'backups', 'encryption', 'office', 'scan', 'index', 'copilot', 'apps']) {
    const name = { scan: 'admin-virus-scan', index: 'admin-search-index', apps: 'admin-offered' }[id] ?? `admin-${id}`
    await shot(page, name, () => open(id))
  }
  await shot(page, 'admin-backups-mail', async () => {
    await open('backups')
    await page.getByRole('form', { name: 'Hearth Mail' }).scrollIntoViewIfNeeded()
  })
  await shot(page, 'admin-backups-place', async () => {
    await open('backups')
    await page.getByRole('button', { name: 'Add a place' }).click()
    const add = page.getByRole('dialog', { name: 'Add a place' })
    await add.getByLabel('Name').fill('Offsite')
    await add.getByLabel('Kind').selectOption('b2')
  })
  await page.keyboard.press('Escape')
  await mailFlowFor(page)
  await shot(page, 'admin-mail-flow', () => open('mailboxes?tab=flow'))
  await shot(page, 'admin-mail-check', async () => {
    await page.getByRole('tab', { name: 'Domain check' }).click()
    await page.getByRole('button', { name: 'Check now' }).click()
  })
  // The ordinary case: one address (the stand-in needs the second).
  await shot(page, 'admin-saved-pages', async () => {
    await open('saved-pages')
    await page.getByLabel(/^Address for Hearth's server/).fill('')
    await page.getByLabel(/^Address for Hearth's server/).blur()
  })
  await shot(page, 'admin-external-storage', async () => {
    await open('storage')
    await page.getByRole('button', { name: /^Add/ }).first().click()
  })
})

// backupsFor answers Administration, Backups with the real page's data, two
// places and a mail server, all backed up last night.
async function backupsFor(page: Page) {
  const night = new Date()
  night.setUTCHours(2, 40, 0, 0)
  if (night.getTime() > Date.now()) night.setUTCDate(night.getUTCDate() - 1)
  const next = new Date(night.getTime() + 86_400_000 - 600_000)
  await page.route('**/api/v1/admin/backups', async (r) => {
    const data = await (await r.fetch()).json()
    data.settings = { ...data.settings, schedule: true, hour: 2, minute: 30 }
    const last = { started: night.toISOString(), bytes: 48_300_000_000, added: 312_000_000 }
    data.enabled = true
    data.places = [
      { id: 1, name: 'Office', kind: 'sftp', params: { host: 'nas.example.org' }, secrets: ['password'], last },
      { id: 2, name: 'Offsite', kind: 'b2', params: { region: 'eu-central-003', bucket: 'hearth-backup' }, secrets: ['secret_key'], last }]
    data.nextRun = next.toISOString()
    data.history = [{ id: 1, kind: 'backup', state: 'done', run: 'sample', started: night.toISOString(), report: { places: data.places.map((p: { name: string }) => ({ name: p.name, parts: [last] })) } }]
    data.mail = { ready: true, plan: { on: true, apart: false, hour: 2, minute: 0 }, next: next.toISOString(),
      last: { id: 1, kind: 'mail', state: 'done', run: 'sample', started: night.toISOString(), report: { places: [{ name: 'Office', parts: [{ bytes: 3_840_000_000, added: 21_500_000 }] }, { name: 'Offsite', parts: [{ bytes: 3_840_000_000, added: 21_500_000 }] }] } } }
    await r.fulfill({ json: data })
  })
}

// mailFlowFor answers Administration, Mail flow with a sample server: a
// message that waits, and a domain with one record missing.
async function mailFlowFor(page: Page) {
  const at = (minutes: number) => new Date(Date.now() + minutes * 60_000).toISOString()
  const domain = { id: 'a', name: 'example.org', enabled: true, dkim: 'automatic', dkimKeys: 1, dns: 'manual', publish: 'manual', hearth: true }
  await page.route('**/api/v1/admin/mail/domains', (r) => r.fulfill({ json: { connected: true, console: false, domains: [domain], dnsProviders: [], dnsKinds: [], dnsRemovals: [] } }))
  await page.route('**/api/v1/admin/mail/alarm', (r) => r.fulfill({ json: { enabled: true, mails: true, troubles: [] } }))
  await page.route('**/api/v1/admin/mail/waiting', (r) => r.fulfill({ json: { total: 1, messages: [{ id: 'm', from: 'alex.morgan@example.org', since: at(-38), nextTry: at(12), size: 4200, recipients: [
    { address: 'info@example.net', state: 'waiting', tries: 4, server: 'mx.example.net', reason: '451 4.7.1 Please try again later', nextTry: at(12), givesUp: at(4000) }] }] } }))
  const good = (point: string, text: string) => ({ point, verdict: 'ok', text, set: [], lists: [] })
  await page.route('**/api/v1/admin/mail/domains/a/check', (r) => r.fulfill({ json: { domain: 'example.org', at: at(0), serverAt: at(-3), points: [
    good('mx', 'mail.example.org'), good('spf', 'v=spf1 mx -all'), good('dkim', '1 key published'),
    { point: 'dmarc', verdict: 'bad', text: 'No DMARC record', lists: [], set: [{ name: '_dmarc.example.org', type: 'TXT', value: 'v=DMARC1; p=reject; rua=mailto:postmaster@example.org' }] },
    good('reverse', '192.0.2.10 is mail.example.org'), good('certificate', 'mail.example.org until 14 March 2027'), good('mtasts', 'Policy: enforce'),
    good('autoconfig', 'autoconfig.example.org, autodiscover.example.org'), good('blocklists', 'On none')] } }))
}

test.afterAll(() => {
  if (missed.length) console.log('docs shots not taken:\n  ' + missed.join('\n  '))
})
