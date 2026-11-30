// Regression checks for faults the click-through walkthrough found
// (docs/qa/walkthrough.md), each at desktop and phone width: fields stay
// inside their dialogs, labels are not cut, menus are styled wherever
// they open, text has enough contrast, and long names never push past
// the window.
import { expect, test, type Locator, type Page } from '@playwright/test'
import { api, expectInside, isPhone, makeUser, nav, password, shot, signIn, signedIn, unique } from './helpers'
import { putFile } from './mail'

/** WCAG contrast of an element's text with the first solid background behind it. */
async function contrastOf(el: Locator): Promise<number> {
  return el.evaluate((node) => {
    const parse = (c: string) => (c.match(/[\d.]+/g) ?? []).map(Number)
    const lum = (c: number[]) => {
      const f = (v: number) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 }
      return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2])
    }
    let bg: number[] = [255, 255, 255]
    for (let e: Element | null = node; e; e = e.parentElement) {
      const c = parse(getComputedStyle(e).backgroundColor)
      if (c.length >= 3 && (c[3] ?? 1) > 0.9) { bg = c; break }
    }
    const [a, b] = [lum(parse(getComputedStyle(node).color)), lum(bg)].sort((x, y) => y - x)
    return (a + 0.05) / (b + 0.05)
  })
}

/** An input as wide as its own content needs (a time field once cut off "AM"). */
async function notSquashed(el: Locator) {
  const [has, needs] = await el.evaluate((node) => {
    const clone = node.cloneNode() as HTMLElement
    clone.style.width = 'auto'
    clone.style.flex = 'none'
    clone.style.position = 'absolute'
    node.parentElement!.appendChild(clone)
    const w = clone.getBoundingClientRect().width
    clone.remove()
    return [node.getBoundingClientRect().width, w]
  })
  expect(has).toBeGreaterThanOrEqual(needs - 1)
}

/** Whether text in it is cut (wider than its box). */
const cut = (el: Locator) => el.evaluate((n) => n.scrollWidth > n.clientWidth + 1)

async function person(page: Page, baseURL: string, base: string, info: Parameters<typeof unique>[0]) {
  const who = unique(info, base)
  await makeUser(baseURL, who, { displayName: 'Walk Through' })
  return who
}

test('home: every recent file row is whole and inside its section, the page never wider than the window', async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, 'wd', info)
  for (let i = 1; i <= 9; i++) await putFile(baseURL!, who, password, `/f${i} with a rather long name to see it end before the row does.txt`, 'x')
  await signIn(page, who, password)
  await signedIn(page)
  const recent = page.getByRole('region', { name: 'Recent', exact: true })
  await expect(recent.getByRole('listitem').first()).toBeVisible()
  const box = (await recent.boundingBox())!
  for (const item of await recent.getByRole('listitem').all()) {
    const r = (await item.boundingBox())!
    expect(r.x).toBeGreaterThanOrEqual(box.x - 9)
    expect(r.x + r.width).toBeLessThanOrEqual(box.x + box.width + 9)
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  await shot(page, info, 'walk-home')
})

test('files: sidebar tabs whole, long names inside their row, short breadcrumbs on a phone', async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, 'wf', info)
  const long = 'Quarterly report for the board of trustees, final version (approved) 2027.txt'
  const a = await api(baseURL!, who, password)
  for (const f of ['/Projects', '/Projects/Hearth roadmap 2027 planning and budget']) await a.call('POST', '/files/folder', { path: f })
  await a.dispose()
  await putFile(baseURL!, who, password, `/Projects/Hearth roadmap 2027 planning and budget/${long}`, 'x')
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/files/all/Projects/Hearth%20roadmap%202027%20planning%20and%20budget')
  const name = page.getByRole('button', { name: long, exact: true })
  await expect(name).toBeVisible()
  // The name ends before the row's menu button, inside the window.
  const n = (await name.boundingBox())!
  const menu = (await page.getByRole('button', { name: `Actions for ${long}` }).boundingBox())!
  expect(n.x + n.width).toBeLessThanOrEqual(menu.x)
  if (isPhone(info)) {
    // A button up to the parent, and the open folder readable.
    const crumbs = page.getByRole('navigation', { name: 'Folder' })
    await expect(crumbs.getByRole('link', { name: 'Projects' })).toBeVisible()
    expect((await crumbs.getByRole('link', { name: 'Projects' }).boundingBox())!.width).toBeGreaterThanOrEqual(30)
    await expect(crumbs.getByRole('link', { name: 'Files' })).toBeHidden()
    expect((await crumbs.locator('[aria-current=page]').boundingBox())!.width).toBeGreaterThan(80)
  }
  await page.getByRole('button', { name: `Actions for ${long}` }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const side = page.getByRole('complementary', { name: 'Details' })
  // The long name and every section's name read whole in the pane.
  for (const head of await side.locator('.dp-label').all()) expect(await cut(head)).toBe(false)
  await shot(page, info, 'walk-files-details-pane')
})

test('calendar: the event editor fits, its times are whole, events read', async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, 'wc', info)
  const a = await api(baseURL!, who, password)
  const cals = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  await a.call('POST', '/pim/collections', { name: 'Work calendar with a rather long name', kind: 'calendar', color: '#c0392b', components: ['VEVENT'] })
  const day = new Date().toISOString().slice(0, 10)
  await a.call('POST', `/pim/calendars/${cals.find((c) => c.kind === 'calendar')!.id}/events`, { title: 'Readable', start: `${day}T10:00:00`, end: `${day}T11:00:00`, timeZone: 'UTC' })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto('/calendar/day/' + day)
  const ev = page.getByRole('button', { name: /^Readable/ }).first()
  await expect(ev).toBeVisible()
  expect(await contrastOf(ev.locator('.ev-title'))).toBeGreaterThanOrEqual(4.5)
  await page.getByRole('button', { name: 'New event' }).first().click()
  const dlg = page.getByRole('dialog', { name: 'New event' })
  await expect(dlg.getByLabel('Start time')).toBeVisible()
  await expectInside(dlg)
  await notSquashed(dlg.getByLabel('Start time'))
  await notSquashed(dlg.getByLabel('End time'))
  await shot(page, info, 'walk-calendar-editor')
})

test('contacts and tasks: row menus styled before Files is opened; long names stay inside', async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, 'wk', info)
  const a = await api(baseURL!, who, password)
  const cols = (await a.call('GET', '/pim/collections')).collections as { id: number; kind: string }[]
  const book = cols.find((c) => c.kind === 'addressbook')!.id
  await a.call('POST', '/contacts', { book, contact: { fn: 'Maximiliana Alexandra Featherstonehaugh-Wolfeschlegelstein', emails: [{ type: 'work', value: 'maximiliana.featherstonehaugh-wolfeschlegelstein@a-very-long-domain-name.example.org' }] } })
  const list = cols.find((c) => c.kind === 'calendar')!.id
  await a.call('POST', '/tasks', { list, task: { summary: 'Water the plants' } })
  await a.call('POST', '/tasks', { list, task: { summary: 'Done already', status: 'COMPLETED' } })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  // Straight to Contacts in a fresh page: Files' stylesheet never loaded.
  await page.goto('/contacts')
  const people = page.getByRole('list', { name: 'Contacts' })
  await expect(people.getByRole('listitem').first()).toBeVisible()
  const box = (await people.boundingBox())!
  expect(box.x + box.width).toBeLessThanOrEqual(page.viewportSize()!.width)
  const n = await nav(page, 'Address books and groups')
  await n.getByRole('button', { name: /^Actions for Contacts/ }).click()
  const menu = page.getByRole('menu')
  await expect(menu).toBeVisible()
  expect(await menu.evaluate((m) => getComputedStyle(m).position)).toBe('fixed')
  await page.keyboard.press('Escape')

  await page.goto('/tasks')
  await page.getByRole('button', { name: 'Actions for “Water the plants”' }).click()
  await expect(page.getByRole('menu')).toBeVisible()
  expect(await page.getByRole('menu').evaluate((m) => getComputedStyle(m).position)).toBe('fixed')
  await page.keyboard.press('Escape')
  // The task's panel closes on Escape too, as a file's details do.
  await page.getByText('Water the plants').first().click()
  const panel = page.getByRole('article', { name: 'Task Water the plants' })
  await expect(panel).toBeVisible()
  await panel.getByRole('button', { name: 'Close' }).focus()
  await page.keyboard.press('Escape')
  await expect(panel).toBeHidden()
  if (!isPhone(info)) expect(await contrastOf(page.getByRole('button', { name: /Show completed|Hide completed/ }))).toBeGreaterThanOrEqual(4.5)
})

test('the accent reads as text on every surface, light and dark', async ({ page, baseURL }, info) => {
  const who = await person(page, baseURL!, 'wt', info)
  await signIn(page, who, password)
  await signedIn(page)
  const ratio = (fg: string, bg: string) => page.evaluate(([f, b]) => {
    const lum = (h: string) => {
      const n = parseInt(h.slice(1), 16)
      const g = (c: number) => { const s = c / 255; return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4 }
      return 0.2126 * g(n >> 16) + 0.7152 * g((n >> 8) & 255) + 0.0722 * g(n & 255)
    }
    const [x, y] = [lum(f), lum(b)].sort((p, q) => q - p)
    return (x + 0.05) / (y + 0.05)
  }, [fg, bg])
  // Each theme's surfaces that carry text (styles.css, docs/design-system.md
  // "Neutrals"): the page, the surface and the selected grey in light; the
  // page and the surface in dark (the hover greys carry no accent text).
  for (const [scheme, surfaces] of [['light', ['#ffffff', '#f5f5f5', '#ebebeb']], ['dark', ['#141414', '#292929']]] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.goto('/files')
    const accent = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--accent').trim())
    for (const s of surfaces) expect(await ratio(accent, s), `${scheme}: ${accent} on ${s}`).toBeGreaterThanOrEqual(4.5)
  }
})

test('admin: sign-ins in the audit log say what happened', async ({ page }) => {
  await signIn(page, 'admin', process.env.E2E_ADMIN_PASSWORD!)
  await signedIn(page)
  await page.goto('/admin/audit')
  await expect(page.getByText(/^Signed in/).first()).toBeVisible()
  await expect(page.getByText(/^Ok( ·|$)/)).toHaveCount(0)
})

test('header: every app is reachable from the launcher at 1024, 1280 and 1440 px', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'the phone has the launcher as a sheet (launcher.spec.ts)')
  const who = await person(page, baseURL!, 'wh', info)
  // A team gives Spaces.
  const a = await api(baseURL!, who, password)
  await a.call('POST', '/teams', { name: `Crew ${who}` })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  for (const width of [1024, 1280, 1440]) {
    await page.setViewportSize({ width, height: 900 })
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    const grid = page.getByRole('navigation', { name: 'All apps' })
    // Past the first eight apps the rest are under "All apps".
    const more = grid.getByRole('button', { name: 'All apps' })
    if (await more.count()) await more.click()
    const tiles = grid.getByRole('link')
    const names = (await tiles.allInnerTexts()).map((t) => t.replace(/\s*\d+$/, '').trim())
    expect(names).toContain('Spaces')
    // The Copilot, where it is set up, is an app too (Maintainer, 2026-11-26).
    if (await page.evaluate(() => JSON.parse(document.getElementById('boot')!.textContent!).copilot)) expect(names).toContain('Copilot')
    // Every tile whole and inside the window.
    for (const t of await tiles.all()) await expect(t, `${await t.innerText()} at ${width}px`).toBeInViewport({ ratio: 1 })
    if (width === 1024) await shot(page, info, 'walk-header-1024')
    await page.keyboard.press('Escape')
  }
})
