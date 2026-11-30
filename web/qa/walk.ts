// The click-through walkthrough, area by area, at the project's width:
// each dialog, menu and state is opened, checked (audit.ts) and
// screenshotted, then closed with Escape or a press outside, checking it
// closed. QA_AREAS picks areas (comma-separated); all by default.
import { appendFileSync } from 'node:fs'
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { step } from './audit'

const user = process.env.QA_USER ?? 'quinn'
const pw = process.env.QA_PASSWORD ?? 'a long test password'
const shots = process.env.QA_SHOTS ?? 'qa-shots'
const areas = (process.env.QA_AREAS ?? '').split(',').filter(Boolean)
const phone = (info: TestInfo) => info.project.name === 'phone'

/** Notes a part of the walk that could not be done (a locator not found). */
function miss(info: TestInfo, what: string, e: unknown) {
  appendFileSync(`${shots}/missed-${info.project.name}.txt`, `${what}: ${String(e).split('\n')[0]}\n`)
}

/** Runs one part; a failure is noted and the walk goes on. */
async function part(page: Page, info: TestInfo, what: string, fn: () => Promise<void>) {
  try {
    await fn()
  } catch (e) {
    miss(info, what, e)
    await page.keyboard.press('Escape').catch(() => {})
    await page.keyboard.press('Escape').catch(() => {})
  }
}

/** Escape closes it; noted when it does not. */
async function escapes(page: Page, info: TestInfo, what: string, el: Locator) {
  await page.keyboard.press('Escape')
  try {
    await expect(el).toBeHidden({ timeout: 2_000 })
  } catch {
    appendFileSync(`${shots}/findings-${info.project.name}.jsonl`, JSON.stringify({ step: what, kind: 'escape-does-not-close', detail: what }) + '\n')
    await page.mouse.click(5, 300)
  }
}

/** A press outside closes it; noted when it does not. */
async function outside(page: Page, info: TestInfo, what: string, el: Locator) {
  const vp = page.viewportSize()!
  await page.mouse.click(vp.width - 4, vp.height - 4)
  try {
    await expect(el).toBeHidden({ timeout: 2_000 })
  } catch {
    appendFileSync(`${shots}/findings-${info.project.name}.jsonl`, JSON.stringify({ step: what, kind: 'outside-does-not-close', detail: what }) + '\n')
    await page.keyboard.press('Escape')
  }
}

async function signIn(page: Page) {
  await page.goto('/')
  await page.getByLabel('Username or email').fill(user)
  await page.getByLabel('Password', { exact: true }).fill(pw)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: /^Good (morning|afternoon|evening)/ })).toBeVisible()
}

/** Opens the left navigation on a phone (an overlay there). */
async function openNav(page: Page) {
  const toggle = page.getByRole('button', { name: 'Open navigation' })
  if (await toggle.isVisible().catch(() => false)) await toggle.click()
}

const want = (a: string) => areas.length === 0 || areas.includes(a)

test.describe.configure({ mode: 'serial' })

test('mail', async ({ page }, info) => {
  test.skip(!want('mail'))
  await signIn(page)
  await page.goto('/mail')
  await expect(page.getByRole('navigation', { name: 'Folders', exact: true, includeHidden: true })).toBeAttached()
  await step(page, info, 'mail-inbox')
  await part(page, info, 'mail dinner hint', async () => {
    await page.getByRole('option').filter({ hasText: 'Dinner next month' }).first().click()
    await expect(page.getByRole('button', { name: 'Add to calendar' })).toBeVisible()
    await step(page, info, 'mail-hint')
    await page.getByRole('button', { name: 'Add to calendar' }).click()
    const dlg = page.getByRole('dialog', { name: 'Add to calendar' })
    await expect(dlg).toBeVisible()
    await step(page, info, 'mail-add-to-calendar')
    await dlg.getByLabel('All day').check()
    await step(page, info, 'mail-add-to-calendar-allday')
    await escapes(page, info, 'mail add to calendar', dlg)
  })
})

test('shell and dashboard', async ({ page }, info) => {
  test.skip(!want('shell'))
  await signIn(page)
  await step(page, info, 'dashboard')
  await part(page, info, 'app menu', async () => {
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    const m = page.getByRole('navigation', { name: 'All apps' })
    await expect(m).toBeVisible()
    await step(page, info, 'app-menu')
    await escapes(page, info, 'app menu', m)
    await page.getByRole('button', { name: 'Apps', exact: true }).click()
    await outside(page, info, 'app menu', m)
  })
  await part(page, info, 'account menu', async () => {
    await page.getByRole('button', { name: 'Account menu' }).click()
    const m = page.getByRole('dialog', { name: 'Account' })
    await expect(m).toBeVisible()
    await step(page, info, 'account-menu')
    await escapes(page, info, 'account menu', m)
    await page.getByRole('button', { name: 'Account menu' }).click()
    await outside(page, info, 'account menu', m)
  })
  await part(page, info, 'notifications', async () => {
    await page.getByRole('button', { name: 'Notifications' }).click()
    await step(page, info, 'notifications')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'search', async () => {
    const box = page.getByRole('combobox', { name: 'Search' })
    if (!(await box.isVisible())) await page.getByRole('button', { name: 'Search' }).click()
    await page.getByRole('combobox', { name: 'Search' }).fill('report')
    await page.waitForTimeout(1200)
    await step(page, info, 'search-results')
    await page.getByRole('combobox', { name: 'Search' }).fill('zzzznothing')
    await page.waitForTimeout(1200)
    await step(page, info, 'search-empty')
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'customize', async () => {
    await page.getByRole('button', { name: 'Customize' }).click()
    const d = page.getByRole('dialog', { name: 'Customize' })
    await expect(d).toBeVisible()
    await step(page, info, 'dashboard-customize')
    await escapes(page, info, 'customize', d)
  })
  await part(page, info, 'header hover', async () => {
    if (phone(info)) return
    await page.getByRole('navigation', { name: 'Apps', exact: true }).getByRole('link').first().hover()
    await page.waitForTimeout(800)
    await step(page, info, 'header-hover-dashboard')
  })
  await part(page, info, 'keyboard focus order', async () => {
    await page.goto('/')
    for (let i = 0; i < 6; i++) await page.keyboard.press('Tab')
    await step(page, info, 'dashboard-focus-tab6')
  })
})

test('files', async ({ page }, info) => {
  test.skip(!want('files'))
  await signIn(page)
  await page.goto('/files')
  await expect(page.getByRole('button', { name: 'Documents', exact: true }).first()).toBeVisible()
  await step(page, info, 'files-root')
  await part(page, info, 'files nav', async () => {
    await openNav(page)
    await step(page, info, 'files-nav')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'new menu', async () => {
    await page.getByRole('button', { name: 'New', exact: true }).click()
    const m = page.getByRole('menu')
    await step(page, info, 'files-new-menu')
    await escapes(page, info, 'files new menu', m)
  })
  await part(page, info, 'new folder dialog', async () => {
    await page.getByRole('button', { name: 'New', exact: true }).click()
    await page.getByRole('menuitem', { name: 'New folder' }).click()
    const d = page.getByRole('dialog').first()
    await expect(d).toBeVisible()
    await step(page, info, 'files-new-folder')
    await d.getByRole('textbox').first().fill('a/b')
    await d.getByRole('button', { name: /Create|Save/ }).first().click().catch(() => {})
    await step(page, info, 'files-new-folder-error')
    await escapes(page, info, 'new folder dialog', d)
  })
  await part(page, info, 'row menu', async () => {
    await page.getByRole('button', { name: 'Actions for Documents' }).click()
    const m = page.getByRole('menu')
    await expect(m).toBeVisible()
    await step(page, info, 'files-row-menu')
    await escapes(page, info, 'files row menu', m)
    await page.getByRole('button', { name: 'Actions for Documents' }).click()
    await outside(page, info, 'files row menu', m)
  })
  await part(page, info, 'folder encryption', async () => {
    await page.getByRole('button', { name: 'Actions for Projects' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const side = page.getByRole('complementary').first()
    await side.getByRole('tab', { name: 'Encryption' }).click()
    await page.waitForTimeout(600)
    await step(page, info, 'files-folder-encryption')
    await side.getByRole('button', { name: 'Encrypt end to end' }).click()
    await page.waitForTimeout(400)
    await step(page, info, 'files-folder-e2ee-setup', { full: true })
    await side.getByRole('button', { name: /Close/ }).first().click()
  })
  await page.getByRole('button', { name: 'Documents', exact: true }).first().click()
  await expect(page.getByRole('button', { name: 'notes.txt', exact: true })).toBeVisible()
  await step(page, info, 'files-documents')
  const long = 'Quarterly report for the board of trustees, final version (approved) 2027.docx'
  for (const [label, item] of [['rename', 'Rename'], ['move', 'Move'], ['copy', 'Copy'], ['delete', 'Delete'], ['share', 'Share'], ['details', 'Details']] as const) {
    await part(page, info, `row ${label}`, async () => {
      await page.getByRole('button', { name: `Actions for ${long}` }).click()
      await page.getByRole('menuitem', { name: new RegExp(`^${item}`) }).first().click()
      await page.waitForTimeout(500)
      await step(page, info, `files-${label}`)
      const d = page.getByRole('dialog').first()
      if (await d.isVisible()) await escapes(page, info, `files ${label}`, d)
      else {
        const side = page.getByRole('complementary').first()
        if (await side.isVisible()) {
          for (const tab of ['Activity', 'Comments', 'Versions', 'Sharing']) {
            await part(page, info, `sidebar ${tab}`, async () => {
              await side.getByRole('tab', { name: tab }).click()
              await step(page, info, `files-sidebar-${tab.toLowerCase()}`)
            })
          }
          await page.keyboard.press('Escape')
          await side.getByRole('button', { name: 'Close' }).click().catch(() => {})
        }
      }
    })
  }
  await part(page, info, 'share link options', async () => {
    await page.getByRole('button', { name: 'Share Report.pdf' }).click()
    await page.waitForTimeout(500)
    await step(page, info, 'files-share-report')
    const side = page.getByRole('complementary').first()
    await side.getByRole('button', { name: 'Edit' }).first().click()
    await step(page, info, 'files-share-link-edit')
    await side.getByRole('button', { name: 'Close' }).click().catch(() => page.keyboard.press('Escape'))
  })
  for (const f of ['notes.txt', 'Readme.md', 'Report.pdf', 'budget.csv', 'data.json', 'Accounts.xlsx', 'archive.zip']) {
    await part(page, info, `open ${f}`, async () => {
      await page.getByRole('button', { name: f, exact: true }).click()
      await page.waitForTimeout(1200)
      await step(page, info, `files-open-${f.replace('.', '-')}`)
      const d = page.getByRole('dialog').first()
      if (await d.isVisible()) await escapes(page, info, `viewer ${f}`, d)
      else await page.goBack()
    })
  }
  await part(page, info, 'select all', async () => {
    await page.getByRole('checkbox', { name: 'Select all' }).check()
    await step(page, info, 'files-selection')
    await page.getByRole('button', { name: 'Clear selection' }).click()
  })
  await part(page, info, 'photos grid', async () => {
    await page.goto('/files/all/Photos')
    await page.waitForTimeout(800)
    await step(page, info, 'files-photos')
    await page.getByRole('button', { name: 'Grid' }).click().catch(() => {})
    await step(page, info, 'files-photos-grid')
    await page.getByRole('button', { name: 'sunset.png', exact: true }).first().click()
    await page.waitForTimeout(1000)
    await step(page, info, 'files-viewer-image')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'clip.webm', exact: true }).first().click()
    await page.waitForTimeout(1000)
    await step(page, info, 'files-viewer-video')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'List' }).click().catch(() => {})
  })
  for (const v of ['Recent', 'Favourites', 'Shared with you', 'Tags', 'Activity', 'Trash']) {
    await part(page, info, `files view ${v}`, async () => {
      await openNav(page)
      await page.getByRole('link', { name: v, exact: true }).first().click()
      await page.waitForTimeout(800)
      await step(page, info, `files-view-${v.replace(/ /g, '-').toLowerCase()}`)
    })
  }
  await part(page, info, 'files settings', async () => {
    await openNav(page)
    await page.getByRole('button', { name: /Files settings/ }).click()
    await page.waitForTimeout(400)
    await step(page, info, 'files-settings')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'big folder', async () => {
    await page.goto('/files/all/Big%20folder')
    await page.waitForTimeout(800)
    await step(page, info, 'files-big-folder', { full: false })
  })
  await part(page, info, 'empty folder', async () => {
    await page.goto('/files/all/Projects/Hearth%20roadmap%202027%20planning%20and%20budget')
    await page.waitForTimeout(800)
    await step(page, info, 'files-empty-long-path')
  })
  await part(page, info, 'missing folder', async () => {
    await page.goto('/files/all/Nope')
    await page.waitForTimeout(800)
    await step(page, info, 'files-missing-folder')
  })
})

/** Opens a dialog with a click, checks it, closes it with Escape. */
async function dialog(page: Page, info: TestInfo, name: string, open: () => Promise<void>, title?: string | RegExp) {
  await part(page, info, name, async () => {
    await open()
    const d = title ? page.getByRole('dialog', { name: title }) : page.locator('dialog[open]').last()
    await expect(d).toBeVisible()
    await step(page, info, name)
    await escapes(page, info, name, d)
  })
}

test('calendar', async ({ page }, info) => {
  test.skip(!want('calendar'))
  await signIn(page)
  await page.goto('/calendar')
  await page.waitForTimeout(1000)
  await step(page, info, 'calendar')
  for (const v of ['Day', 'Week', 'Month', 'Agenda']) {
    await part(page, info, `calendar view ${v}`, async () => {
      await page.getByRole('tablist', { name: 'View' }).getByRole('tab', { name: v, exact: true }).click()
      await page.waitForTimeout(600)
      await step(page, info, `calendar-${v.toLowerCase()}`)
    })
  }
  await part(page, info, 'calendar nav', async () => {
    await openNav(page)
    await step(page, info, 'calendar-nav')
    await page.keyboard.press('Escape')
  })
  await dialog(page, info, 'calendar-new-event', async () => { await page.getByRole('button', { name: 'New event' }).first().click() })
  await part(page, info, 'calendar new event full', async () => {
    await page.getByRole('button', { name: 'New event' }).first().click()
    const d = page.locator('dialog[open]').last()
    await d.getByLabel('Title').fill('Walkthrough event with a long title to see wrapping in the editor')
    const more = d.getByRole('button', { name: /More|details/i })
    if (await more.count()) await more.first().click()
    await d.getByLabel('Repeat').selectOption({ index: 2 }).catch(() => {})
    await step(page, info, 'calendar-new-event-filled', { full: true })
    await d.getByLabel('Repeat').selectOption({ label: 'Custom…' }).catch(() => {})
    await step(page, info, 'calendar-new-event-custom-repeat')
    await page.keyboard.press('Escape')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'calendar open event', async () => {
    await page.getByRole('tablist', { name: 'View' }).getByRole('tab', { name: 'Agenda', exact: true }).click()
    await page.getByRole('button', { name: /^Quarterly planning workshop/ }).first().click()
    await page.waitForTimeout(500)
    await step(page, info, 'calendar-event-open')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: /^Team stand-up/ }).first().click()
    await page.waitForTimeout(500)
    await step(page, info, 'calendar-repeating-open')
    const del = page.getByRole('button', { name: 'Delete' }).last()
    if (await del.isVisible()) {
      await del.click()
      await step(page, info, 'calendar-repeating-delete-ask')
      await page.keyboard.press('Escape')
    }
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'calendar actions menu', async () => {
    await openNav(page)
    await page.getByRole('button', { name: /^Actions for Personal/ }).click()
    await step(page, info, 'calendar-collection-menu')
    for (const item of ['Share', 'Publish', 'Edit', 'Import']) {
      const mi = page.getByRole('menuitem', { name: new RegExp(`^${item}`) })
      if (!(await mi.count())) continue
      await mi.first().click()
      await page.waitForTimeout(400)
      await step(page, info, `calendar-collection-${item.toLowerCase()}`)
      await page.keyboard.press('Escape')
      await openNav(page)
      await page.getByRole('button', { name: /^Actions for Personal/ }).click()
    }
    await page.keyboard.press('Escape')
  })
  await dialog(page, info, 'calendar-new-calendar', async () => { await openNav(page); await page.getByRole('button', { name: 'New calendar' }).click() })
  await dialog(page, info, 'calendar-subscribe', async () => { await openNav(page); await page.getByRole('button', { name: 'Subscribe to a calendar' }).click() })
  await part(page, info, 'calendar new route', async () => {
    await page.goto('/calendar/new')
    await page.waitForTimeout(800)
    await step(page, info, 'calendar-new-route')
    await page.keyboard.press('Escape')
  })
})

test('contacts', async ({ page }, info) => {
  test.skip(!want('contacts'))
  await signIn(page)
  await page.goto('/contacts')
  await page.waitForTimeout(800)
  await step(page, info, 'contacts')
  await part(page, info, 'contact long', async () => {
    await page.getByRole('listitem').filter({ hasText: 'Maximiliana' }).first().click()
    await page.waitForTimeout(500)
    await step(page, info, 'contacts-long-name')
    await page.getByRole('button', { name: 'More actions' }).click().catch(() => {})
    await step(page, info, 'contacts-more-menu')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Edit' }).click()
    await page.waitForTimeout(400)
    await step(page, info, 'contacts-edit', { full: true })
    await page.getByRole('button', { name: 'More name fields' }).click().catch(() => {})
    await step(page, info, 'contacts-edit-more-names')
    await page.getByRole('button', { name: 'Cancel' }).first().click()
    await page.getByRole('button', { name: 'Back to the list' }).click().catch(() => {})
  })
  await part(page, info, 'contact ada', async () => {
    await page.getByRole('listitem').filter({ hasText: 'Ada Lovelace' }).first().click()
    await page.waitForTimeout(400)
    await step(page, info, 'contacts-ada')
    await page.getByRole('button', { name: 'Back to the list' }).click().catch(() => {})
  })
  await part(page, info, 'new contact', async () => {
    await page.getByRole('button', { name: 'New contact' }).first().click()
    await page.waitForTimeout(400)
    await step(page, info, 'contacts-new', { full: true })
    await page.getByRole('button', { name: 'Cancel' }).first().click()
  })
  await part(page, info, 'contacts search', async () => {
    await page.getByRole('searchbox', { name: 'Search contacts' }).fill('zzz')
    await page.waitForTimeout(400)
    await step(page, info, 'contacts-search-empty')
    await page.getByRole('searchbox', { name: 'Search contacts' }).fill('')
  })
  await part(page, info, 'contacts nav', async () => {
    await openNav(page)
    await step(page, info, 'contacts-nav')
    await page.getByRole('button', { name: /^Actions for Contacts/ }).first().click()
    await step(page, info, 'contacts-book-menu')
    await page.keyboard.press('Escape')
  })
  await dialog(page, info, 'contacts-import', async () => { await openNav(page); await page.getByRole('button', { name: /Import/ }).first().click() })
  await dialog(page, info, 'contacts-new-book', async () => { await openNav(page); await page.getByRole('button', { name: 'New address book' }).click() })
  await part(page, info, 'contacts duplicates', async () => {
    await openNav(page)
    await page.getByRole('link', { name: /duplicates/i }).first().click()
    await page.waitForTimeout(500)
    await step(page, info, 'contacts-duplicates')
  })
})

test('tasks', async ({ page }, info) => {
  test.skip(!want('tasks'))
  await signIn(page)
  await page.goto('/tasks')
  await page.waitForTimeout(800)
  await step(page, info, 'tasks')
  await part(page, info, 'task open', async () => {
    await page.getByText('Book train tickets', { exact: false }).first().click()
    await page.waitForTimeout(500)
    await step(page, info, 'tasks-details', { full: true })
    await page.getByLabel('Repeat').selectOption({ index: 1 }).catch(() => {})
    await step(page, info, 'tasks-details-repeat')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Close' }).first().click().catch(() => {})
  })
  await part(page, info, 'task row menu', async () => {
    await page.getByRole('button', { name: /^Actions for “Send the invoice”/ }).click()
    await step(page, info, 'tasks-row-menu')
    await escapes(page, info, 'tasks row menu', page.getByRole('menu'))
  })
  await part(page, info, 'task add', async () => {
    await page.getByRole('textbox', { name: 'Add a task' }).fill('A new task typed in the walkthrough')
    await step(page, info, 'tasks-add-typing')
    await page.getByRole('textbox', { name: 'Add a task' }).fill('')
  })
  await part(page, info, 'tasks sort', async () => {
    await page.getByRole('combobox', { name: 'Sort by' }).selectOption({ index: 1 })
    await step(page, info, 'tasks-sorted')
  })
  await part(page, info, 'tasks nav', async () => {
    await openNav(page)
    await step(page, info, 'tasks-nav')
    await page.getByRole('button', { name: /^Actions for Personal/ }).first().click()
    await step(page, info, 'tasks-list-menu')
    await page.keyboard.press('Escape')
  })
  await dialog(page, info, 'tasks-new-list', async () => { await openNav(page); await page.getByRole('button', { name: 'New list' }).click() })
  await part(page, info, 'tasks completed', async () => {
    await page.getByRole('button', { name: /Show completed/ }).click()
    await step(page, info, 'tasks-completed')
  })
})

test('teams', async ({ page }, info) => {
  test.skip(!want('teams'))
  await signIn(page)
  await page.goto('/teams')
  await page.waitForTimeout(800)
  await step(page, info, 'teams')
  await part(page, info, 'team open', async () => {
    await page.getByText('Design crew').first().click()
    await page.waitForTimeout(500)
    await step(page, info, 'teams-team')
    await page.getByRole('button', { name: 'Edit team' }).click()
    await step(page, info, 'teams-edit')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    await page.getByLabel('Name or username').fill('sa')
    await page.waitForTimeout(800)
    await step(page, info, 'teams-add-member-suggest')
    await page.keyboard.press('Escape')
  })
  await dialog(page, info, 'teams-new', async () => { await page.goto('/teams'); await page.getByRole('button', { name: 'New team' }).first().click() })
})

test('settings', async ({ page }, info) => {
  test.skip(!want('settings'))
  await signIn(page)
  for (const id of ['profile', 'password', 'security', 'encryption', 'app-passwords', 'sessions', 'appearance', 'time-zone', 'dictate', 'storage']) {
    await part(page, info, `settings ${id}`, async () => {
      await page.goto(`/settings/${id}`)
      await page.waitForTimeout(700)
      await step(page, info, `settings-${id}`, { full: true })
    })
  }
  await part(page, info, 'settings nav', async () => {
    await page.goto('/settings/profile')
    await openNav(page)
    await step(page, info, 'settings-nav')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'app password', async () => {
    await page.goto('/settings/app-passwords')
    await page.getByLabel(/Name|Device name/).first().fill('Walkthrough phone with a long device name')
    await page.getByRole('button', { name: 'Create' }).click()
    await page.waitForTimeout(800)
    await step(page, info, 'settings-app-password-created')
    const d = page.locator('dialog[open]').last()
    if (await d.isVisible()) await escapes(page, info, 'app password shown', d)
  })
  await part(page, info, 'totp setup', async () => {
    await page.goto('/settings/security')
    await page.getByRole('button', { name: 'Set up' }).first().click()
    await page.waitForTimeout(800)
    await step(page, info, 'settings-totp-setup')
    const d = page.locator('dialog[open]').last()
    if (await d.isVisible()) {
      const pwBox = d.getByLabel('Password', { exact: true })
      if (await pwBox.isVisible().catch(() => false)) {
        await step(page, info, 'settings-confirm-password')
        await pwBox.fill(pw)
        await d.getByRole('button', { name: /Confirm|Continue/ }).click()
        await page.waitForTimeout(800)
        await step(page, info, 'settings-totp-setup-after-confirm')
      }
      await page.keyboard.press('Escape')
    }
  })
  await part(page, info, 'password mismatch', async () => {
    await page.goto('/settings/password')
    await page.getByLabel('Current password').fill('wrong')
    await page.getByLabel('New password', { exact: true }).fill('short')
    await page.getByLabel('New password again').fill('different')
    await page.getByRole('button', { name: 'Change password' }).click()
    await page.waitForTimeout(600)
    await step(page, info, 'settings-password-errors')
  })
  await part(page, info, 'external storage add', async () => {
    await page.goto('/settings/storage')
    await page.getByRole('button', { name: 'Add storage' }).click()
    await page.waitForTimeout(500)
    await step(page, info, 'settings-storage-add', { full: true })
    await page.keyboard.press('Escape')
  })
  for (const theme of ['dark', 'high contrast', 'dark high contrast']) {
    await part(page, info, `theme ${theme}`, async () => {
      await page.goto('/settings/appearance')
      await page.getByRole('radio', { name: new RegExp(`^${theme}$`, 'i') }).check()
      await page.waitForTimeout(500)
      const slug = theme.replace(/ /g, '-')
      await step(page, info, `theme-${slug}-appearance`, { full: true })
      for (const p of ['/', '/files/all/Documents', '/mail', '/calendar', '/contacts', '/tasks', '/teams', '/settings/security']) {
        await page.goto(p)
        await page.waitForTimeout(900)
        await step(page, info, `theme-${slug}${p.replace(/\//g, '-')}`)
      }
      await page.goto('/files/all/Documents')
      await page.getByRole('button', { name: 'Actions for notes.txt' }).click()
      await step(page, info, `theme-${slug}-row-menu`)
      await page.keyboard.press('Escape')
      await page.getByRole('button', { name: 'Account menu' }).click()
      await step(page, info, `theme-${slug}-account-menu`)
      await page.keyboard.press('Escape')
    })
  }
  await part(page, info, 'theme back', async () => {
    await page.goto('/settings/appearance')
    await page.getByRole('radio', { name: /^System/i }).check()
    await page.getByRole('checkbox', { name: /dyslexi/i }).check().catch(() => {})
    await page.waitForTimeout(800)
    await step(page, info, 'settings-dyslexia-font')
    await page.getByRole('checkbox', { name: /dyslexi/i }).uncheck().catch(() => {})
  })
})

test('mail full', async ({ page }, info) => {
  test.skip(!want('mailfull'))
  await signIn(page)
  await page.goto('/mail')
  await expect(page.getByRole('navigation', { name: 'Folders', exact: true, includeHidden: true })).toBeAttached()
  await page.waitForTimeout(1500)
  await part(page, info, 'mail nav', async () => {
    await openNav(page)
    await step(page, info, 'mail-nav')
    await page.keyboard.press('Escape')
  })
  const open = async (subject: string) => {
    const back = page.getByRole('button', { name: 'Back' })
    if (await back.isVisible().catch(() => false)) await back.click()
    await page.getByRole('option').filter({ hasText: subject }).first().click()
    await page.waitForTimeout(800)
  }
  await part(page, info, 'invitation', async () => {
    await open('Invitation: Planning meeting')
    await step(page, info, 'mail-invitation', { full: true })
  })
  await part(page, info, 'attachments', async () => {
    await open('Photos and the report')
    await step(page, info, 'mail-attachments', { full: true })
    await page.getByRole('button', { name: /Report\.pdf/ }).first().click().catch(() => {})
    await page.waitForTimeout(800)
    await step(page, info, 'mail-attachment-open')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'long subject html', async () => {
    await open('extraordinarily long subject')
    await step(page, info, 'mail-long-html', { full: true })
  })
  await part(page, info, 'reader more menu', async () => {
    await page.getByRole('button', { name: 'More' }).last().click()
    await step(page, info, 'mail-reader-more')
    await escapes(page, info, 'mail more menu', page.getByRole('menu').last())
  })
  await dialog(page, info, 'mail-snooze', async () => { await open('Dinner next month'); await page.getByRole('button', { name: 'Snooze', exact: true }).first().click() })
  await part(page, info, 'mail-move', async () => {
    await open('Dinner next month')
    await page.getByRole('button', { name: 'Move to' }).first().click()
    await step(page, info, 'mail-move-menu')
    await escapes(page, info, 'mail move menu', page.getByRole('menu').last())
  })
  await part(page, info, 'compose', async () => {
    const back = page.getByRole('button', { name: 'Back' })
    if (await back.isVisible().catch(() => false)) await back.click()
    await openNav(page)
    await page.getByRole('button', { name: /New message/ }).first().click()
    await page.waitForTimeout(600)
    await step(page, info, 'mail-compose')
    await page.getByRole('combobox', { name: 'To' }).fill('sam')
    await page.waitForTimeout(800)
    await step(page, info, 'mail-compose-suggest')
    await page.getByRole('combobox', { name: 'To' }).fill('')
    await page.getByRole('button', { name: /Cc Bcc/ }).click().catch(() => {})
    await page.getByLabel('Subject').fill('A subject for the walkthrough')
    await step(page, info, 'mail-compose-ccbcc')
    await page.getByRole('button', { name: 'Send later' }).click()
    await page.waitForTimeout(400)
    await step(page, info, 'mail-send-later')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Attach from Files' }).click().catch(() => {})
    await page.waitForTimeout(600)
    await step(page, info, 'mail-attach-from-files')
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Discard' }).click().catch(() => {})
    await page.waitForTimeout(400)
  })
  await part(page, info, 'mail search', async () => {
    await page.getByRole('searchbox', { name: 'Search mail' }).fill('zzzz nothing')
    await page.keyboard.press('Enter')
    await page.waitForTimeout(1200)
    await step(page, info, 'mail-search-empty')
    await page.getByRole('searchbox', { name: 'Search mail' }).fill('')
    await page.keyboard.press('Enter')
  })
  await part(page, info, 'mail shortcuts', async () => {
    await page.locator('body').click({ position: { x: 5, y: 400 } }).catch(() => {})
    await page.keyboard.press('?')
    await page.waitForTimeout(400)
    await step(page, info, 'mail-shortcuts')
    await page.keyboard.press('Escape')
  })
  await part(page, info, 'mail settings', async () => {
    await openNav(page)
    await page.getByRole('link', { name: 'Mail settings' }).click()
    await page.waitForTimeout(800)
    await step(page, info, 'mail-settings', { full: true })
    for (const tab of await page.getByRole('tab').all()) {
      const n = (await tab.textContent())?.trim() ?? ''
      await tab.click()
      await page.waitForTimeout(500)
      await step(page, info, `mail-settings-${n.replace(/\W+/g, '-').toLowerCase()}`, { full: true })
    }
    await page.goto('/mail')
  })
  await part(page, info, 'add account', async () => {
    await openNav(page)
    await page.getByRole('link', { name: /Add account/ }).click()
    await page.waitForTimeout(600)
    await step(page, info, 'mail-add-account')
    await page.getByLabel('Email address or server').fill('someone@nowhere.invalid')
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.waitForTimeout(8000)
    await step(page, info, 'mail-add-account-manual', { full: true })
  })
})

test('sites', async ({ page }, info) => {
  test.skip(!want('sites'))
  await signIn(page)
  await page.goto('/sites')
  await page.waitForTimeout(1000)
  await step(page, info, 'sites-home', { full: true })
  await dialog(page, info, 'sites-create', async () => { await page.getByRole('button', { name: 'Create site' }).click() })
  await part(page, info, 'team site', async () => {
    await page.locator('.site-card', { hasText: 'Design crew' }).first().click()
    await page.waitForTimeout(1200)
    await step(page, info, 'sites-team-site', { full: true })
    await openNav(page)
    const nav = page.getByRole('navigation', { name: 'Site' })
    const links = await nav.getByRole('link').all()
    const names: string[] = []
    for (const l of links) names.push(((await l.textContent()) ?? '').trim())
    for (const [i, n] of names.entries()) {
      await part(page, info, `site nav ${n}`, async () => {
        await openNav(page)
        await page.getByRole('navigation', { name: 'Site' }).getByRole('link').nth(i).click()
        await page.waitForTimeout(1000)
        await step(page, info, `sites-nav-${i}-${n.replace(/\W+/g, '-').toLowerCase()}`, { full: true })
      })
    }
  })
  await dialog(page, info, 'sites-permissions', async () => { await page.getByRole('button', { name: 'Site permissions' }).click() })
  await part(page, info, 'approvals', async () => {
    await page.goto('/sites/approvals')
    await page.waitForTimeout(1000)
    await step(page, info, 'sites-approvals')
  })
})

test('mail without a mailbox', async ({ page }, info) => {
  test.skip(!want('mailempty'))
  await signIn(page)
  await page.goto('/mail')
  await page.waitForTimeout(1200)
  await step(page, info, 'mail-empty', { full: true })
  await part(page, info, 'mail add first mailbox', async () => {
    await page.getByLabel('Email address or server').fill('someone@nowhere.invalid')
    await step(page, info, 'mail-empty-typed')
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.waitForTimeout(10000)
    await step(page, info, 'mail-empty-manual', { full: true })
  })
})

test('admin', async ({ page }, info) => {
  test.skip(!want('admin') || !process.env.QA_ADMIN_PASSWORD)
  await page.goto('/')
  await page.getByLabel('Username or email').fill(process.env.QA_ADMIN_USER ?? 'admin')
  await page.getByLabel('Password', { exact: true }).fill(process.env.QA_ADMIN_PASSWORD!)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await page.waitForTimeout(1500)
  for (const id of ['users', 'groups', 'team-folders', 'storage', 'theming', 'encryption', 'dictate', 'jobs', 'audit']) {
    await part(page, info, `admin ${id}`, async () => {
      await page.goto(`/admin/${id}`)
      await page.waitForTimeout(800)
      await step(page, info, `admin-${id}`, { full: true })
    })
  }
  await dialog(page, info, 'admin-new-user', async () => { await page.goto('/admin/users'); await page.getByRole('button', { name: 'New user' }).click() })
  await part(page, info, 'admin user row', async () => {
    await page.goto('/admin/users')
    await page.getByText('Sam Okafor').first().click()
    await page.waitForTimeout(600)
    await step(page, info, 'admin-user-open', { full: true })
    await page.keyboard.press('Escape')
  })
  await dialog(page, info, 'admin-new-team-folder', async () => { await page.goto('/admin/team-folders'); await page.getByRole('button', { name: 'New team folder' }).click() })
  await part(page, info, 'admin storage add', async () => {
    await page.goto('/admin/storage')
    await page.getByRole('button', { name: 'Add storage' }).click()
    await page.waitForTimeout(500)
    await step(page, info, 'admin-storage-add', { full: true })
  })
})

test('signed out', async ({ page }, info) => {
  test.skip(!want('public'))
  await page.goto('/')
  await step(page, info, 'signin')
  await page.getByLabel('Username or email').fill('nobody')
  await page.getByLabel('Password', { exact: true }).fill('wrong password')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await page.waitForTimeout(800)
  await step(page, info, 'signin-error')
  await page.goto('/s/doesnotexist')
  await page.waitForTimeout(800)
  await step(page, info, 'public-missing-link')
  await part(page, info, 'public link', async () => {
    const ctx = await page.context().request
    const res = await ctx.post('/api/v1/auth/signin', { data: { login: user, password: pw }, headers: { Origin: new URL(page.url()).origin } })
    const csrf = (await res.json()).csrf
    const list = await (await ctx.get('/api/v1/shares?path=' + encodeURIComponent('/Documents/Report.pdf'), { headers: { 'X-CSRF-Token': csrf } })).json()
    const token = (list.shares as { type: string; token?: string }[]).find((x) => x.type === 'link')?.token
    await ctx.post('/api/v1/auth/signout', { headers: { 'X-CSRF-Token': csrf, Origin: new URL(page.url()).origin } })
    await page.goto(`/s/${token}`)
    await page.waitForTimeout(1500)
    await step(page, info, 'public-link-pdf', { full: true })
  })
  await page.goto('/no/such/page')
  await page.waitForTimeout(800)
  await step(page, info, 'not-found')
})
