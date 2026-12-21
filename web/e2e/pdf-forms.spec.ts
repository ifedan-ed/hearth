// Prepare form (docs/plans/prepare-form.md; Maintainer, 2026-11-29: "I still
// don't understand how the form system works with create PDF; looks hard
// to deal with"). A form made from a blank page through Files' New menu:
// every kind of field placed by a click or a second press on the
// toolbar, named, made required, given choices, moved, nudged,
// resized, duplicated, aligned, deleted and undone; tried in Preview;
// handed to Request signatures. And Find fields on a flat printed form
// (the W-9, flattened). Pictures of each step in screenshots/pdf-forms.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { openNew } from './helpers'
import { open, person, settle, tool, type Rect } from './pdfpage'

test.setTimeout(300_000)
const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
const shots = 'screenshots/pdf-forms'
type Field = { name: string; value?: unknown; type: string; page: number; rect: Rect; required: boolean; options?: unknown[]; widgets?: { rect: Rect }[] }

const touch = (info: TestInfo) => !!info.project.use.hasTouch
// tapOrClick presses a point of the page the way the project's pointer
// does.
async function press(page: Page, info: TestInfo, x: number, y: number) {
  if (touch(info)) await page.touchscreen.tap(x, y)
  else await page.mouse.click(x, y)
}

// The point of page 1 at (x, y) points, brought into the part of the
// pages in view (on a phone the bars and the sheet cover the rest), once
// the page stays still.
async function at(page: Page, x: number, y: number, width = 612) {
  await page.evaluate(([y, width]) => {
    const scroller = document.querySelector('.pdf-scroll') as HTMLElement
    const pg = document.querySelector('.page[data-page-number="1"]') as HTMLElement
    const k = pg.getBoundingClientRect().width / width
    const view = scroller.getBoundingClientRect()
    const sheet = document.querySelector('aside.pdf-panel') as HTMLElement | null
    const bottom = sheet && getComputedStyle(sheet).position === 'fixed' ? Math.min(view.bottom, sheet.getBoundingClientRect().top) : view.bottom
    const want = (view.top + bottom) / 2
    scroller.scrollTop += pg.getBoundingClientRect().top + y * k - want
  }, [y, width] as const)
  let was = ''
  await expect.poll(async () => {
    const now = JSON.stringify(await page.locator('.page[data-page-number="1"]').boundingBox())
    const same = now === was
    was = now
    return same
  }, { intervals: [300] }).toBe(true)
  const b = (await page.locator('.page[data-page-number="1"]').boundingBox())!
  const k = b.width / width
  const p = { x: b.x + x * k, y: b.y + y * k, k }
  // Nothing of the screen's own over it.
  const hit = await page.evaluate(([x, y]) => { const el = document.elementFromPoint(x, y); return el?.closest('.page') ? 'page' : `${el?.tagName}.${el?.className}` }, [p.x, p.y] as const)
  expect(hit, `(${x}, ${y}) is not on the page in view`).toBe('page')
  return p
}

test('a form from a blank page: every kind placed, named, moved, aligned, undone, previewed and sent', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'prepform')
  const fields = async (id: number) => (await s.json('GET', `/pdf/${id}/fields`)).fields as Field[]
  const snap = async (name: string) => page.screenshot({ path: `${shots}/${info.project.name}-${name}.png` })

  // Files, New, New PDF form, Blank page: the PDF opens in Prepare form.
  const menu = await openNew(page)
  await menu.getByRole('menuitem', { name: 'New PDF form' }).click()
  const dlg = page.getByRole('dialog', { name: 'New PDF form' })
  await dlg.getByLabel('Name').fill('Intake')
  await snap('01-new')
  await dlg.getByRole('button', { name: 'Create' }).click()
  await expect(page).toHaveURL(/\/pdf\/\d+\?prepare=1/)
  const id = Number(/\/pdf\/(\d+)/.exec(page.url())![1])
  const panel = page.locator('aside.pdf-panel')
  await expect(panel.getByRole('heading', { name: 'Prepare form' })).toBeVisible({ timeout: 30_000 })
  await settle(page, 1)
  // A blank page: nothing found, said once.
  await expect(panel.getByText('No fields found')).toBeVisible({ timeout: 30_000 })
  await panel.getByRole('button', { name: 'Close', exact: true }).click()
  const bar = page.getByRole('toolbar', { name: 'Form fields' })
  const kindButton = (name: string) => bar.getByRole('button', { name, exact: true })
  await snap('02-prepare')

  // Text: pressed, then a click on the page; in the file at once and selected.
  await kindButton('Text').click()
  await expect(kindButton('Text')).toHaveAttribute('aria-pressed', 'true')
  let p = await at(page, 200, 120)
  await press(page, info, p.x, p.y)
  await expect.poll(async () => (await fields(id)).length, { timeout: 30_000 }).toBe(1)
  let f = (await fields(id))[0]
  expect(f.name).toBe('Text')
  expect(Math.abs((f.rect[0] + f.rect[2]) / 2 - 200)).toBeLessThan(3)
  expect(Math.round(f.rect[2] - f.rect[0])).toBe(180)
  await expect(kindButton('Text')).toHaveAttribute('aria-pressed', 'false')

  // Its properties: in a popover beside it on a computer, in the sheet on
  // a phone. Renamed and made required.
  const props = touch(info) ? panel : page.getByRole('dialog', { name: 'Field properties' })
  await expect(props.getByLabel('Name')).toHaveValue('Text', { timeout: 30_000 })
  await snap('03-text-placed')
  await props.getByLabel('Name').fill('Full name')
  await props.getByLabel('Name').press('Enter')
  await expect.poll(async () => (await fields(id)).map((x) => x.name), { timeout: 30_000 }).toEqual(['Full name'])
  await props.getByLabel('Required').check()
  await expect.poll(async () => (await fields(id))[0].required, { timeout: 30_000 }).toBe(true)
  await expect(panel.getByRole('button', { name: /Full name.*required/ })).toBeVisible()

  // A check box, and two radio buttons of one group (the second joins the
  // selected first).
  await kindButton('Check box').click()
  p = await at(page, 120, 180)
  await press(page, info, p.x, p.y)
  await expect.poll(async () => (await fields(id)).length, { timeout: 30_000 }).toBe(2)
  await kindButton('Radio').click()
  p = await at(page, 120, 220)
  await press(page, info, p.x, p.y)
  await expect.poll(async () => (await fields(id)).length, { timeout: 30_000 }).toBe(3)
  await kindButton('Radio').click()
  p = await at(page, 160, 220)
  await press(page, info, p.x, p.y)
  await expect.poll(async () => (await fields(id)).find((x) => x.type === 'radio')?.widgets?.length, { timeout: 30_000 }).toBe(2)

  // A drop-down given its choices.
  await kindButton('Drop-down').click()
  p = await at(page, 300, 280)
  await press(page, info, p.x, p.y)
  await expect.poll(async () => (await fields(id)).some((x) => x.type === 'combo'), { timeout: 30_000 }).toBe(true)
  await props.getByLabel('Choices').fill('Red\nGreen\nBlue')
  await props.getByLabel('Name').focus()
  await expect.poll(async () => (await fields(id)).find((x) => x.type === 'combo')?.options?.length, { timeout: 30_000 }).toBe(3)

  // Hold the viewer's new field list after saving Signature. Two more
  // placements made meanwhile must respect that field and one another.
  let release!: () => void
  const held = new Promise<void>((resolve) => { release = resolve })
  let waiting = false
  let released = false
  await page.route(`**/api/v1/pdf/${id}/fields`, async (route) => {
    if (released) return route.continue()
    const response = await route.fetch()
    if ((await response.json()).fields.some((f: Field) => f.name === 'Signature')) {
      waiting = true
      await held
    }
    await route.fulfill({ response })
  })
  const automatic = async (k: string) => {
    await kindButton(k).click()
    await kindButton(k).click()
  }
  try {
    await automatic('Signature')
    await expect.poll(() => waiting, { timeout: 30_000 }).toBe(true)
    await automatic('Initials')
    await automatic('Date signed')
  } finally {
    // Removing the route here also sends the requests still waiting
    // for their replies. Let the handlers finish each exactly once.
    released = true
    release()
  }
  await expect.poll(async () => (await fields(id)).map((x) => x.name), { timeout: 30_000 })
    .toEqual(expect.arrayContaining(['Signature', 'Initials', 'Date signed']))
  const checkBoxes = (all: Field[]) => {
    const boxes = all.flatMap((f) => (f.widgets?.length ? f.widgets : [f]).map(({ rect }) => ({ name: f.name, rect })))
    for (const [i, a] of boxes.entries()) {
      const [x, y, right, bottom] = a.rect
      expect(x).toBeGreaterThanOrEqual(0)
      expect(y).toBeGreaterThanOrEqual(0)
      expect(right).toBeLessThanOrEqual(612)
      expect(bottom).toBeLessThanOrEqual(792)
      for (const b of boxes.slice(0, i)) {
        const [l, t, r, end] = b.rect
        expect(x >= r || right <= l || y >= end || bottom <= t, `${a.name} overlaps ${b.name}`).toBe(true)
      }
    }
  }
  checkBoxes(await fields(id))
  await expect(props.getByLabel('Name')).toHaveValue('Date signed', { timeout: 30_000 })
  await settle(page, 1)
  if (touch(info)) {
    const name = await panel.locator('.pdf-field-props .field label').first().boundingBox()
    const header = (await panel.locator('.pdf-panel-head').boundingBox())!
    expect(name!.y).toBeGreaterThanOrEqual(header.y + header.height)
  }
  const labels = page.locator('.pdf-overlay .pdf-field-name')
  await expect(labels.filter({ hasText: 'Signature' })).toBeVisible()
  expect(await labels.evaluateAll((els) => els.filter((el) => {
    const label = el.getBoundingClientRect(), box = el.parentElement!.getBoundingClientRect()
    return label.top < box.top || label.bottom > box.bottom
  }).map((el) => el.textContent))).toEqual([])
  await snap('04-every-kind')

  // Selected from the list, Full name moves: dragged (a computer) or by
  // the arrows (ten points with Shift), saved once they rest.
  await panel.getByRole('button', { name: /^Full name/ }).click()
  const full = () => fields(id).then((l) => l.find((x) => x.name === 'Full name')!)
  const before = (await full()).rect
  const box = page.locator('.pdf-overlay .pdf-shape.movable[aria-label="Full name"]')
  await expect(box).toBeVisible()
  if (!touch(info)) {
    const b = (await box.boundingBox())!
    await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2)
    await page.mouse.down()
    await page.mouse.move(b.x + b.width / 2 + 40, b.y + b.height / 2 + 30, { steps: 6 })
    await page.mouse.up()
    await expect.poll(async () => Math.round((await full()).rect[1] - before[1]), { timeout: 30_000 }).toBeGreaterThan(15)
    const moved = (await full()).rect
    await expect(box).toBeFocused({ timeout: 30_000 })
    await page.keyboard.press('Shift+ArrowLeft')
    await expect.poll(async () => Math.round((await full()).rect[0] - moved[0]), { timeout: 30_000 }).toBe(-10)
    // Resized by its corner.
    const c = (await box.locator('.pdf-handle.se').boundingBox())!
    await page.mouse.move(c.x + c.width / 2, c.y + c.height / 2)
    await page.mouse.down()
    await page.mouse.move(c.x + c.width / 2 + 40, c.y + c.height / 2, { steps: 6 })
    await page.mouse.up()
    await expect.poll(async () => { const r = (await full()).rect; return Math.round(r[2] - r[0]) }, { timeout: 30_000 }).toBeGreaterThan(200)
  }

  // Duplicated: Full name 2 is required too, clear of the check box.
  await props.getByRole('button', { name: 'Duplicate' }).click()
  await expect.poll(async () => (await fields(id)).find((x) => x.name === 'Full name 2')?.required, { timeout: 30_000 }).toBe(true)

  checkBoxes(await fields(id))

  // Two selected (Shift on the list), aligned to the first's left edge.
  if (!touch(info)) {
    await panel.getByRole('button', { name: /^Full name\b/ }).first().click()
    await panel.getByRole('button', { name: /^Signature/ }).click({ modifiers: ['Shift'] })
    await page.getByRole('group', { name: 'Align' }).getByRole('button', { name: 'Left' }).click()
    await expect.poll(async () => {
      const l = await fields(id)
      return Math.round(l.find((x) => x.name === 'Signature')!.rect[0] - l.find((x) => x.name === 'Full name')!.rect[0])
    }, { timeout: 30_000 }).toBe(0)
    await snap('05-aligned')
  }

  // Deleted, and back with Undo.
  await panel.getByRole('button', { name: /^Full name 2/ }).click()
  await props.getByRole('button', { name: 'Delete' }).click()
  await expect.poll(async () => (await fields(id)).some((x) => x.name === 'Full name 2'), { timeout: 30_000 }).toBe(false)
  await tool(page, 'Undo')
  await expect.poll(async () => (await fields(id)).some((x) => x.name === 'Full name 2'), { timeout: 30_000 }).toBe(true)

  // Preview: pdf.js's own widgets; typing into Full name fills it.
  await bar.getByRole('button', { name: 'Preview' }).click()
  await expect(bar.getByRole('button', { name: 'Preview' })).toHaveAttribute('aria-pressed', 'true')
  await expect(kindButton('Text')).toHaveCount(0)
  const input = page.locator('.annotationLayer input[name="Full name"]')
  await expect(input).toBeVisible({ timeout: 30_000 })
  await input.fill('Ada Lovelace')
  await page.locator('.annotationLayer input[name="Full name 2"]').fill('Mary Somerville')
  await snap('06-preview')
  await bar.getByRole('button', { name: 'Preview' }).click()
  await expect(kindButton('Text')).toBeVisible()

  // Send for signature: Request signatures opens with the signature,
  // initials and date-signed places given to the signer.
  const send = panel.getByRole('button', { name: 'Send for signature' })
  const prompt = page.getByRole('dialog', { name: 'Save and continue' })
  await send.click()
  await expect(prompt).toContainText('Preview')
  await prompt.getByRole('button', { name: 'Cancel' }).click()
  await expect(input).toHaveValue('Ada Lovelace')
  expect((await full()).value).toBeFalsy()
  await send.click()
  await prompt.getByRole('button', { name: 'Save and continue' }).click()
  await expect(page).toHaveURL(new RegExp(`/pdf/signing/new\\?file=${id}`))
  const stored = await fields(id)
  checkBoxes(stored)
  expect(stored.find((f) => f.name === 'Full name')?.value).toBe('Ada Lovelace')
  expect(stored.find((f) => f.name === 'Full name 2')?.value).toBe('Mary Somerville')
  // Three places from the form, counted on the signer's row (a phone
  // draws the pages as they come into view, so their boxes are counted
  // there by the row, not on the pages).
  await expect(page.getByTestId('fields-of-1')).toHaveText('3 fields', { timeout: 30_000 })
  if (!touch(info)) {
    for (const k of ['Signature', 'Initials', 'Date']) {
      // Check that each field can actually receive a click in the
      // request, including the two smaller fields.
      await page.getByRole('button', { name: `Signer 1 · ${k}`, exact: true }).click({ trial: true, timeout: 30_000 })
    }
  }
  await snap('07-send')
})

test('a full page refuses automatic placement without writing to the PDF', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'prepfull')
  const { id } = await s.json('POST', '/pdf/new', { folder: '/', name: 'Comments', from: 'blank', pages: 1 })
  const doc = await s.json('GET', `/pdf/${id}`)
  await s.json('POST', `/pdf/${id}/edit`, {
    etag: doc.etag, ops: [{ op: 'add_field', page: 1, type: 'text', rect: [8, 8, 604, 784], name: 'Comments' }],
  })
  const content = () => s.get(`/files/content?path=${encodeURIComponent(doc.path)}`)
  const before = await content()
  await open(page, id)
  await tool(page, 'Prepare form')
  const panel = page.locator('aside.pdf-panel')
  await expect(panel.getByRole('heading', { name: 'Fields (1)' })).toBeVisible({ timeout: 30_000 })
  const kind = page.getByRole('toolbar', { name: 'Form fields' }).getByRole('button', { name: 'Check box' })
  await kind.click()
  await kind.click()
  await expect(panel.getByRole('alert')).toHaveText('No clear space for this field on page 1.')
  await page.screenshot({ path: `${shots}/${info.project.name}-08-full.png` })
  expect((await content()).equals(before)).toBe(true)
})

test('Find fields on a flat printed form proposes its blanks; one left out, the rest added', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'prepfind')
  const id = await s.upload('/w9.pdf', fx('fw9.pdf'))
  // Flattened: a printed form with no fields of its own.
  const etag = (await s.json('GET', `/pdf/${id}`)).etag
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: [{ op: 'flatten' }] })
  // (A few of its fields, kept by the flattening, stay: the count below
  // is of what is added.)
  const had = ((await s.json('GET', `/pdf/${id}/fields`)).fields as unknown[]).length
  await open(page, id)
  await tool(page, 'Prepare form')
  const panel = page.locator('aside.pdf-panel')
  await panel.getByRole('button', { name: 'Find fields' }).click()
  const found = panel.getByRole('heading', { name: /fields found/ })
  await expect(found).toBeVisible({ timeout: 60_000 })
  const all = Number(/of (\d+) fields found/.exec((await found.textContent())!)![1])
  expect(all).toBeGreaterThan(10)
  await page.screenshot({ path: `${shots}/${info.project.name}-10-found.png` })
  // One left out by a click on it.
  const first: Locator = page.locator('.pdf-overlay .pdf-shape.proposal').first()
  await first.scrollIntoViewIfNeeded()
  await first.click()
  await expect(found).toHaveText(`${all - 1} of ${all} fields found`)
  await panel.getByRole('button', { name: 'Add fields' }).click()
  await expect.poll(async () => ((await s.json('GET', `/pdf/${id}/fields`)).fields as unknown[]).length, { timeout: 60_000 }).toBe(had + all - 1)
  await expect(panel.getByRole('heading', { name: `Fields (${had + all - 1})` })).toBeVisible({ timeout: 30_000 })
  await page.screenshot({ path: `${shots}/${info.project.name}-11-added.png` })
})

// Field rules (docs/plans/pdf-forms-rules.md): set in a field's
// properties, written into the file (read back from it, and pdf.js's own
// widgets keep MaxLen), and kept by the workspace's filler: a number
// field takes no letters, a wrong value is marked with its message in
// the strip, Save refuses it and asks about an empty required field.
test('field rules: set in Prepare form, kept in the file, enforced while filling', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'preprules')
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Rules', from: 'text', text: 'Age\n\nEmail\n\nNote' })
  const id = made.id as number
  let etag = (await s.json('GET', `/pdf/${id}`)).etag
  // Each field on its label's row, beside it (the page's own text, as the
  // engine reads it), as a form would have them.
  const paras = (await s.json('GET', `/pdf/${id}/paragraphs?page=1`)).paragraphs as { text: string; rect: number[] }[]
  const row = (name: string) => paras.find((p) => p.text.trim() === name)!.rect
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: ['Age', 'Email', 'Note'].map((name) => {
    const r = row(name)
    const mid = (r[1] + r[3]) / 2
    return { op: 'add_field', page: 1, type: 'text', rect: [r[2] + 40, mid - 11, r[2] + 260, mid + 11], name }
  }) })
  type Ruled = { name: string; rules?: Record<string, unknown>; value?: unknown }
  const fields = async () => (await s.json('GET', `/pdf/${id}/fields`)).fields as Ruled[]
  const rulesOf = async (name: string) => (await fields()).find((f) => f.name === name)?.rules ?? {}
  await open(page, id)
  await tool(page, 'Prepare form')
  const panel = page.locator('aside.pdf-panel')
  const props = touch(info) ? panel : page.getByRole('dialog', { name: 'Field properties' })
  const pick = async (name: string) => {
    await panel.getByRole('button', { name: new RegExp(`^${name}`) }).click()
    await expect(props.getByLabel('Name')).toHaveValue(name, { timeout: 30_000 })
    const rules = props.getByRole('button', { name: /^Rules/ })
    if ((await rules.getAttribute('aria-expanded')) !== 'true') await rules.click()
  }

  // Age: a number from 18 to 99, required.
  await pick('Age')
  await props.getByLabel('Content').selectOption('number')
  await expect.poll(async () => (await rulesOf('Age')).kind, { timeout: 30_000 }).toBe('number')
  await props.getByLabel('Minimum').fill('18')
  await props.getByLabel('Maximum').fill('99')
  await props.getByLabel('Maximum').press('Enter')
  await expect.poll(async () => (await rulesOf('Age')).max, { timeout: 30_000 }).toBe(99)
  await props.getByLabel('Required').check()
  await expect.poll(async () => (await rulesOf('Age')).required, { timeout: 30_000 }).toBe(true)
  await page.screenshot({ path: `${shots}/${info.project.name}-20-rules-number.png` })
  // Email: an address, required.
  await pick('Email')
  await props.getByLabel('Content').selectOption('email')
  await expect.poll(async () => (await rulesOf('Email')).kind, { timeout: 30_000 }).toBe('email')
  await props.getByLabel('Required').check()
  await expect.poll(async () => (await rulesOf('Email')).required, { timeout: 30_000 }).toBe(true)
  // Note: at most 3 words and 30 characters.
  await pick('Note')
  await props.getByLabel('Max words').fill('3')
  await props.getByLabel('Max characters').fill('30')
  await props.getByLabel('Max characters').press('Enter')
  await expect.poll(async () => (await rulesOf('Note')).maxChars, { timeout: 30_000 }).toBe(30)
  expect((await rulesOf('Note')).maxWords).toBe(3)
  await expect(panel.getByRole('button', { name: /^Age.*Number, 18 to 99.*required/ })).toBeVisible()
  await page.screenshot({ path: `${shots}/${info.project.name}-21-rules-list.png` })

  // Filling: pdf.js's widgets, with the rules kept.
  await panel.getByRole('button', { name: 'Close panel' }).click()
  await page.reload()
  await settle(page, 1)
  const input = (name: string) => page.locator(`.annotationLayer [name="${name}"]`)
  await expect(input('Age')).toBeVisible({ timeout: 30_000 })
  // pdf.js reads MaxLen from the file itself.
  await expect(input('Note')).toHaveAttribute('maxlength', '30')
  await input('Age').click()
  await input('Age').pressSequentially('1a2')
  await expect(input('Age')).toHaveValue('12')
  await input('Note').click()
  await expect(input('Age')).toHaveAttribute('aria-invalid', 'true')
  const note = page.locator('.pdf-rule-note')
  await expect(note).toHaveText('Age: Enter a number from 18 to 99.')
  await input('Note').pressSequentially('one two three four')
  await expect(input('Note')).toHaveValue('one two three ')
  await page.screenshot({ path: `${shots}/${info.project.name}-22-filler-marked.png` })
  // Save refuses the wrong value and goes to it.
  await page.getByRole('button', { name: 'Save' }).first().click()
  await expect(page.getByText('Not saved: 1 field to correct')).toBeVisible()
  await expect(input('Age')).toBeFocused()
  await input('Age').fill('42')
  await expect(input('Age')).not.toHaveAttribute('aria-invalid', 'true')
  // An empty required field is asked about.
  await page.getByRole('button', { name: 'Save' }).first().click()
  const q = page.getByRole('dialog').filter({ hasText: '1 required field is empty: Email' })
  await expect(q).toBeVisible()
  await page.screenshot({ path: `${shots}/${info.project.name}-23-required-asked.png` })
  await q.getByRole('button', { name: 'Cancel' }).click()
  await input('Email').fill('not an address')
  await input('Age').click()
  await expect(note).toHaveText('Email: Enter an email address, such as name@example.com.')
  await input('Email').fill('ada@example.org')
  await page.getByRole('button', { name: 'Save' }).first().click()
  await expect.poll(async () => (await fields()).find((f) => f.name === 'Email')?.value, { timeout: 30_000 }).toBe('ada@example.org')
  // The rules are still the file's after pdf.js wrote it anew.
  expect((await rulesOf('Age')).min).toBe(18)
  expect((await rulesOf('Email')).kind).toBe('email')
  etag = (await s.json('GET', `/pdf/${id}`)).etag
  expect(etag).toBeTruthy()
})
