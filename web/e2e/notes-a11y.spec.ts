// Notes' accessibility (docs/notes-v2.md B7), at both widths, on
// generated notebooks: every Notes screen and dialog audited with
// axe-core (no serious or critical finding beyond the known list below,
// each with its reason), and walked with the Tab key (every visible
// control reached, no trap). The known list is today's debt; a fix
// removes its line, and a line whose finding is gone fails the test so
// the list never goes stale.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { audit, tabWalk, type Known } from './a11y'
import { isPhone, makeUser, nav, password, shot, signIn, signedIn, unique } from './helpers'
import { loadNotebooks } from './notesgen'

// Known findings, each with why it is left. On a phone only (on a
// computer the page's table fits and does not scroll):
// - a table wider than the page scrolls sideways in its own box, inside
//   the page's editable text. The keyboard reaches it there: the caret
//   moves through the cells and the box follows it. A Tab stop on the box
//   would take the focus from the editor, so the box is one only on a
//   page that is read, not edited (extensions.ts, ScrollTable).
const PHONE_KNOWN: Known[] = [{ rule: 'scrollable-region-focusable', target: /\.tableWrapper/, reason: 'a wide table\'s scroll box inside editable text: reached by the caret' }]
let KNOWN: Known[] = []

// check audits the screen and fails on new findings; stale known lines
// are gathered and checked once at the end of the test.
async function check(page: Page, info: TestInfo, screen: string, stale: Set<Known>, seen: Set<Known>, scope?: string) {
  const r = await audit(page, info, screen, KNOWN, scope)
  for (const k of KNOWN) if (!r.stale.includes(k)) seen.add(k)
  for (const k of r.stale) stale.add(k)
  expect(r.fresh, `${screen}: serious accessibility findings`).toEqual([])
}

// walk walks the screen with Tab and fails on a trap or a control Tab
// never reaches.
async function walk(page: Page, info: TestInfo, screen: string, scope?: string) {
  const w = await tabWalk(page, scope)
  console.log(`[${info.project.name}] keyboard ${screen}: ${w.stops.length} stops; missed ${w.missed.length}${w.missed.length ? ` (${w.missed.map((m) => `${m.role} "${m.name}"`).join(', ')})` : ''}; ${w.trapped ? `TRAPPED at ${w.trapped.role} "${w.trapped.name}"` : 'no trap'}`)
  expect(w.trapped, `${screen}: Tab stuck`).toBeNull()
  expect(w.missed, `${screen}: controls Tab never reaches`).toEqual([])
}

test('notes accessibility: every screen audited and walked by keyboard', async ({ page, baseURL }, info) => {
  test.setTimeout(600_000)
  const name = unique(info, 'na11y')
  await makeUser(baseURL!, name, { displayName: 'Ada Access' })
  await signIn(page, name, password)
  await signedIn(page)
  KNOWN = isPhone(info) ? PHONE_KNOWN : []
  const stale = new Set<Known>(), seen = new Set<Known>()

  // No notebooks yet.
  await page.goto('/notes')
  await expect(page.getByText('No notebooks yet')).toBeVisible()
  await check(page, info, 'empty', stale, seen)
  await walk(page, info, 'empty')

  // The generated notebooks: a section's list, then a page with every
  // block kind.
  // Loaded with Notes closed, so the screens below start from the whole
  // notebook. (A page written while its section was listed could once be
  // left out of the index: fixed in step N1, internal/notes TestIndexRace.)
  await page.goto('/settings')
  const loaded = loadNotebooks(baseURL!, name, 'standard')
  const med = loaded.notebooks.Medicine
  await page.goto(`/notes/s/${med.sections.General}`)
  await expect(page.locator('.notes-pages a').first()).toBeVisible()
  await check(page, info, 'section list', stale, seen)
  await walk(page, info, 'section list')
  await shot(page, info, 'na0-section')

  await page.locator('.notes-pages a').filter({ has: page.locator('.np-title', { hasText: /^Ward round$/ }) }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Ward round')
  await expect(page.locator('.note-ink svg, .note-ink [role="img"]').first()).toBeVisible()
  await check(page, info, 'page with every block kind', stale, seen)
  await walk(page, info, 'page with every block kind')
  await shot(page, info, 'na1-page')
  // A to-do is ticked from the keyboard: Ctrl+Enter in its line (a
  // computer's keyboard; on a phone the box is tapped).
  if (!isPhone(info)) {
    const todo = page.locator('li[data-checked]', { hasText: 'Repeat FBC' })
    await expect(todo).toHaveAttribute('data-checked', 'false')
    await todo.locator('p').click()
    await page.keyboard.press('ControlOrMeta+Enter')
    await expect(todo).toHaveAttribute('data-checked', 'true')
    await page.keyboard.press('ControlOrMeta+Enter')
    await expect(todo).toHaveAttribute('data-checked', 'false')
  }

  // Dialogs and menus, each opened from the keyboard where it can be.
  const dialogs: [string, () => Promise<void>, string][] = [
    ['New notebook', async () => { await (await nav(page, 'Notebooks')).getByRole('button', { name: 'New notebook' }).click() }, 'New notebook'],
    ['Import notes', async () => { await (await nav(page, 'Notebooks')).getByRole('button', { name: 'Import notes' }).click() }, 'Import notes'],
    ['Link to a page', async () => {
      await page.getByRole('textbox', { name: 'Page text' }).click()
      await page.getByRole('button', { name: 'Link to a page' }).click()
    }, 'Link to a page'],
  ]
  for (const [screen, open, dialogName] of dialogs) {
    await open()
    const d = page.getByRole('dialog', { name: dialogName })
    await expect(d).toBeVisible()
    await check(page, info, `dialog ${screen}`, stale, seen, 'dialog[open], [role="dialog"]')
    await walk(page, info, `dialog ${screen}`, 'dialog[open], [role="dialog"]')
    await page.keyboard.press('Escape')
    await expect(d).toBeHidden()
  }

  // The page's actions menu and "Also file in…".
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the pages' }).click()
  await page.getByRole('region', { name: 'Pages' }).getByRole('button', { name: 'Actions for Ward round' }).click()
  const menu = page.getByRole('menu')
  await expect(menu).toBeVisible()
  await check(page, info, 'page actions menu', stale, seen, '[role="menu"]')
  await page.getByRole('menuitem', { name: 'Also file in…' }).click()
  const pick = page.getByRole('dialog', { name: /File “Ward round”/ })
  await expect(pick).toBeVisible()
  await check(page, info, 'dialog Also file in', stale, seen, 'dialog[open], [role="dialog"]')
  await walk(page, info, 'dialog Also file in', 'dialog[open], [role="dialog"]')
  await page.keyboard.press('Escape')

  // Outside tools' pages and awkward names.
  const uni = loaded.notebooks['Café & Crème — 日本語 ✓']
  await page.goto(`/notes/s/${uni.sections['Outside tools']}`)
  await page.locator('.notes-pages a').filter({ has: page.locator('.np-title', { hasText: /^Raw HTML$/ }) }).click()
  await expect(page.getByLabel('Page title')).toHaveValue('Raw HTML')
  await check(page, info, 'page from another tool', stale, seen)

  // Notes' settings and the clipper's screen.
  await page.goto('/settings/notes')
  await expect(page.getByRole('link', { name: 'Clip to Hearth' })).toBeVisible()
  await check(page, info, 'settings', stale, seen)
  await walk(page, info, 'settings')

  const gone = [...stale].filter((k) => !seen.has(k))
  expect(gone.map((k) => `${k.rule}: ${k.reason}`), 'known findings that no longer occur (remove them from KNOWN)').toEqual([])
})
