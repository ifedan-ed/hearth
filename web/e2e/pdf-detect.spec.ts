// What a PDF asks for, end to end, at desktop, phone and on an iPhone
// (WebKit), as Acrobat reads it (Maintainer, 2026-12-08): the bar counts the
// document's own fields and signature fields, nothing found on its
// printed lines. Fill & Sign through a form (fields focused in turn, Next
// and Previous, a signature drawn where the form has no field, by hand
// with Add); through an author form's rows (each row's signature field is
// the place to sign, never the degree's column beside it; text added by
// hand, and initials below it); no bar for a flat form or a scan; the Files mark and "Needs my
// signature" for a signature field; and a signing request whose fields
// are placed for two signers from the layout, then moved, given to the
// other signer and removed (the sender's own suggestions, kept); and a
// form locked by its own security settings, filled and signed in its
// fields, with what the settings refuse switched off beforehand.
//
// Fixtures (all US government works, public domain): fw9.pdf (IRS Form
// W-9: fields, and a flat signature line), flat-form.pdf (CIA's FOIA
// Certification of Identity: no fields, "Signature: ____ Date: ____"),
// scanned-contract.pdf (Civil Service Form 2806-1 of 1939, image only),
// tenancy-request.pdf (HUD-52517: the owner's and the household head's
// signature blocks). The author form is made in the test.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, request, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const fx = (n: string) => readFileSync(fileURLToPath(new URL(`fixtures/${n}`, import.meta.url)))
test.setTimeout(240_000)

// person makes an account, signs it in, and returns an API client.
async function person(page: Page, info: TestInfo, baseURL: string, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
  const h = { 'X-CSRF-Token': csrf }
  return {
    name,
    upload: async (path: string, data: Buffer) => {
      const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: h })
      expect(r.status(), await r.text()).toBeLessThan(300)
      return (await r.json()).id as number
    },
    // bytes downloads a file's content by its path.
    bytes: async (path: string) => {
      const r = await ctx.get(`/api/v1/files/content?path=${encodeURIComponent(path)}`)
      expect(r.status(), path).toBe(200)
      return r.body()
    },
    json: async (method: string, path: string, data?: unknown) => {
      const r = await ctx.fetch('/api/v1' + path, { method, data, headers: h })
      expect(r.status(), await r.text()).toBeLessThan(300)
      return r.json()
    },
  }
}

// openWithBar goes to the workspace and waits for the bar's sentence.
async function openWithBar(page: Page, id: number, text: RegExp) {
  await page.goto(`/pdf/${id}`)
  await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.locator('.pdf-needs > span')).toHaveText(text, { timeout: 120_000 })
}

// draw makes a signature stroke on the pad.
async function draw(page: Page) {
  const pad = page.getByTestId('sign-pad')
  await expect(pad).toBeVisible()
  const b = (await pad.boundingBox())!
  await page.mouse.move(b.x + 20, b.y + b.height * 0.6)
  await page.mouse.down()
  for (let i = 1; i <= 12; i++) await page.mouse.move(b.x + 20 + i * (b.width - 60) / 12, b.y + b.height * (i % 2 ? 0.3 : 0.7))
  await page.mouse.up()
}

// The guide's buttons are icons only on narrow screens: found by name.
const guide = (page: Page) => page.getByRole('toolbar', { name: 'Fill & Sign' })

test('Fill & Sign keeps the draft and staged tick when a required-field save is cancelled', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'fillcancel')
  const { id } = await p.json('POST', '/pdf/new', { folder: '/', name: 'Review.pdf', from: 'blank', pages: 1 })
  const doc = await p.json('GET', `/pdf/${id}`)
  await p.json('POST', `/pdf/${id}/edit`, {
    etag: doc.etag,
    ops: [
      { op: 'add_field', page: 1, type: 'text', rect: [60, 110, 340, 140], name: 'Name' },
      { op: 'add_field', page: 1, type: 'text', rect: [60, 164, 340, 194], name: 'Contact' },
      { op: 'field_props', field: 'Name', required: true },
      { op: 'field_props', field: 'Contact', required: true },
    ],
  })
  const before = await p.bytes(doc.path)
  const writes: string[] = []
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname
    if (path === `/api/v1/pdf/${id}/content` && req.method() === 'PUT') writes.push('save')
    if (path === `/api/v1/pdf/${id}/edit` && req.method() === 'POST') writes.push('edit')
  })
  // The field rules are read independently of the Fill & Sign notice.
  const [rules] = await Promise.all([
    page.waitForResponse((r) => new URL(r.url()).pathname === `/api/v1/pdf/${id}/fields` && r.ok(), { timeout: 120_000 }),
    openWithBar(page, id, /^This document has 2 fields to fill$/),
  ])
  await rules.finished()
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  const name = page.locator('.annotationLayer input[name="Name"]')
  const contact = page.locator('.annotationLayer input[name="Contact"]')
  await expect(name).toBeFocused()
  await page.keyboard.type('Dana!')
  await page.keyboard.press('Backspace')
  await expect(name).toHaveValue('Dana')
  await g.getByRole('button', { name: 'Add a tick' }).click()
  const tick = page.locator('.pdf-overlay .pdf-shape.placed')
  await expect(tick).toHaveCount(1)
  const done = g.getByRole('button', { name: 'Done' })
  await done.click()
  const question = page.getByRole('dialog').filter({ hasText: '1 required field is empty: Contact' })
  await expect(question).toBeVisible()
  await question.getByRole('button', { name: 'Cancel' }).click()
  await expect(question).toBeHidden()
  // The complete Done handler must have returned. Before the fix it
  // retried saving without the question on its way to adding the tick.
  await expect(done).toBeEnabled()
  await expect(tick).toHaveCount(1)
  await expect(name).toHaveValue('Dana')
  await expect(contact).toHaveValue('')
  await expect(page.getByText('Saved', { exact: true })).toHaveCount(0)
  expect((await p.bytes(doc.path)).equals(before), 'Cancel left the original bytes intact').toBe(true)
  expect(writes).toEqual([])

  // Correcting the omission should save this draft and its one tick once.
  await g.getByRole('button', { name: 'Next' }).click()
  await expect(contact).toBeFocused()
  await page.keyboard.type('Office')
  await done.click()
  await expect(g).toBeHidden({ timeout: 60_000 })
  await expect.poll(async () => (await p.json('GET', `/pdf/${id}/images?page=1`)).images?.length ?? 0, { timeout: 30_000 }).toBe(1)
  const fields = (await p.json('GET', `/pdf/${id}/fields`)).fields
  expect(fields).toEqual(expect.arrayContaining([
    expect.objectContaining({ name: 'Name', value: 'Dana' }),
    expect.objectContaining({ name: 'Contact', value: 'Office' }),
  ]))
  expect(writes).toEqual(['save', 'edit'])
})

test('Fill & Sign through a form', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'fill')
  const id = await p.upload('/w9.pdf', fx('fw9.pdf'))
  // The W-9's fields only: its signature line is printed, not a field.
  await openWithBar(page, id, /^This document has \d+ fields to fill$/)
  await shot(page, info, 'pdf-detect-bar')
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  await expect(g).toContainText(/1 of \d+ · Field/)
  // Nothing guessed from the page: no place to sign is drawn.
  await expect(page.locator('.pdf-shape.place')).toHaveCount(0)
  // The first field is focused: typing fills it.
  await expect.poll(() => page.evaluate(() => document.activeElement?.closest('.annotationLayer') !== null), { timeout: 10_000 }).toBe(true)
  await page.keyboard.type('Ada Lovelace')
  await g.getByRole('button', { name: 'Next' }).click()
  await expect(g).toContainText(/2 of \d+/)
  await g.getByRole('button', { name: 'Previous' }).click()
  await expect(g).toContainText(/1 of \d+/)
  await expect.poll(() => page.evaluate(() => (document.activeElement as HTMLInputElement | null)?.value ?? '')).toBe('Ada Lovelace')
  if (isPhone(info)) {
    // On a phone the guide sits at the foot of the screen, its buttons
    // at least 44 px, the field above it.
    const gb = (await g.boundingBox())!
    expect(gb.y + gb.height).toBeGreaterThan(page.viewportSize()!.height - 4)
    for (const name of ['Previous', 'Next', 'Add', 'Done']) expect((await g.getByRole('button', { name, exact: true }).boundingBox())!.height).toBeGreaterThanOrEqual(44)
    const fb = await page.evaluate(() => document.activeElement!.getBoundingClientRect().bottom)
    expect(fb).toBeLessThan(gb.y)
  }
  await shot(page, info, 'pdf-detect-field')
  // A signature where the form has no field: put there by hand.
  const steps = Number(/of (\d+)/.exec((await g.textContent())!)![1])
  await g.getByRole('button', { name: 'Add', exact: true }).click()
  await shot(page, info, 'pdf-detect-add')
  await page.getByRole('menuitem', { name: 'Signature' }).click()
  const dlg = page.getByRole('dialog', { name: 'Signature' })
  await draw(page)
  await shot(page, info, 'pdf-detect-draw')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'pdf-detect-draw-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await dlg.getByRole('button', { name: 'Use this' }).click()
  await expect(page.locator('.pdf-shape.placed img')).toBeVisible()
  await expect(g).toContainText(`${steps + 1} of ${steps + 1} · Signature`)
  await shot(page, info, 'pdf-detect-placed')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
  await expect(g).toBeHidden({ timeout: 60_000 })
  // The new version: the name in its field; nothing to sign is counted.
  const left = await p.json('GET', `/pdf/${id}/needs`)
  expect(left.counts.sign).toBe(0)
  expect(left.fields.some((f: { filled: boolean }) => f.filled)).toBe(true)
})

// authorForm makes an author statement's rows (as a journal's author
// form has them, 2026-12-08): "Title and name:" and its field, "Highest
// degree:" and its field, "Signature:" with a printed run of dots and a
// signature field over it, "Date:" and its field. Points from the page's
// top left.
async function authorForm(p: Awaited<ReturnType<typeof person>>) {
  const made = await p.json('POST', '/pdf/new', { folder: '/', name: 'Authors.pdf', from: 'blank', pages: 1 })
  const ops: unknown[] = []
  for (let r = 0; r < 3; r++) {
    const y = 200 + r * 26
    ops.push(
      { op: 'add_text', page: 1, point: [42, y + 5], text: 'Title and name:', size: 9 },
      { op: 'add_field', page: 1, type: 'text', rect: [104, y, 227, y + 21], name: `Name ${r + 1}` },
      { op: 'add_text', page: 1, point: [230, y + 5], text: 'Highest degree:', size: 9 },
      { op: 'add_field', page: 1, type: 'text', rect: [287, y, 343, y + 21], name: `Deg ${r + 1}` },
      { op: 'add_text', page: 1, point: [346, y + 5], text: 'Signature: ..............................', size: 9 },
      { op: 'add_field', page: 1, type: 'signature', rect: [385, y, 484, y + 21], name: `Signature ${r + 1}` },
      { op: 'add_text', page: 1, point: [488, y + 5], text: 'Date:', size: 9 },
      { op: 'add_field', page: 1, type: 'text', rect: [515, y, 568, y + 21], name: `Date ${r + 1}` })
  }
  const doc = await p.json('GET', `/pdf/${made.id}`)
  await p.json('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops })
  return made.id as number
}

test('Fill & Sign through an author form: each signature in its own field', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'rows')
  const id = await authorForm(p)
  await openWithBar(page, id, /^This document has 9 fields to fill and 3 places to sign$/)
  await shot(page, info, 'pdf-detect-rows-bar')
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  // The signature fields first (a signature field is required), then the
  // text fields in reading order: twelve steps, three places.
  await expect(g).toContainText('1 of 12 · Signature')
  const places = page.locator('.pdf-shape.place')
  await expect(places).toHaveCount(3)
  // Each place is on its row's dots: right of the degree's field, left of
  // the date's, over no field the form has.
  const inputs = page.locator('.page[data-page-number="1"] .annotationLayer input')
  await expect(inputs).toHaveCount(9, { timeout: 15_000 })
  const boxes = await inputs.evaluateAll((els) => els.map((e) => { const r = e.getBoundingClientRect(); return [r.left, r.top, r.right, r.bottom] }))
  // Three columns of inputs by their left edges: names, degrees, dates.
  const lefts = boxes.map((f) => f[0]).sort((x, y) => x - y)
  const degRight = Math.max(...boxes.filter((f) => f[0] >= lefts[3] - 1 && f[0] <= lefts[5] + 1).map((f) => f[2]))
  const dateLeft = lefts[6]
  for (let i = 0; i < 3; i++) {
    const b = (await places.nth(i).boundingBox())!
    for (const f of boxes) {
      const overlap = Math.min(b.x + b.width, f[2]) - Math.max(b.x, f[0]) > 1 && Math.min(b.y + b.height, f[3]) - Math.max(b.y, f[1]) > 1
      expect(overlap, `place ${i} over a field`).toBe(false)
    }
    expect(b.x).toBeGreaterThanOrEqual(degRight - 1)
    expect(b.x + b.width).toBeLessThanOrEqual(dateLeft + 1)
  }
  await shot(page, info, 'pdf-detect-rows-guide')
  await g.getByRole('button', { name: 'Sign', exact: true }).click()
  await draw(page)
  await page.getByRole('dialog', { name: 'Signature' }).getByRole('button', { name: 'Use this' }).click()
  await expect(page.locator('.pdf-shape.placed img')).toBeVisible()
  await expect(g).toContainText('2 of 12 · Signature')
  // Text anywhere, by hand.
  await g.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Text' }).click()
  const dlg = page.getByRole('dialog', { name: 'Text' })
  await dlg.getByLabel('Text').fill('Corresponding author')
  await dlg.getByRole('button', { name: 'Place' }).click()
  await expect(page.locator('.pdf-shape.placed', { hasText: 'Corresponding author' })).toBeVisible()
  await expect(g).toContainText('13 of 13 · Text')
  // Initials, added by hand too: below the text, never over it.
  await g.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Initials' }).click()
  await draw(page)
  await page.getByRole('dialog', { name: 'Initials' }).getByRole('button', { name: 'Use this' }).click()
  await expect(g).toContainText('14 of 14 · Initials')
  await expect(page.locator('.pdf-shape.placed img')).toHaveCount(2)
  const put = await Promise.all([page.locator('.pdf-shape.placed', { hasText: 'Corresponding author' }), page.locator('.pdf-shape.placed img').last().locator('..')]
    .map(async (l) => { const r = (await l.boundingBox())!; return [r.x, r.y, r.x + r.width, r.y + r.height] }))
  for (let i = 0; i < put.length; i++) {
    for (let j = i + 1; j < put.length; j++) {
      const [a, b] = [put[i], put[j]]
      expect(Math.min(a[2], b[2]) - Math.max(a[0], b[0]) > 1 && Math.min(a[3], b[3]) - Math.max(a[1], b[1]) > 1, `placed ${i} and ${j} overlap`).toBe(false)
    }
  }
  await shot(page, info, 'pdf-detect-rows-placed')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
})

// lockedForm makes a form (a name, a tick box, a signature field) and a
// protected copy of it with a permissions password and no password to
// open: `changes` is what its security settings still allow, as Protect
// names it. Made here, with nobody's data in it. It returns the copy's
// id, path and bytes, and the /P flags of its /Encrypt dictionary.
async function lockedForm(p: Awaited<ReturnType<typeof person>>, name: string, changes: string, printing: string) {
  const made = await p.json('POST', '/pdf/new', { folder: '/', name: `${name}.pdf`, from: 'blank', pages: 1 })
  const doc = await p.json('GET', `/pdf/${made.id}`)
  await p.json('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops: [
    { op: 'add_text', page: 1, point: [72, 126], text: 'Name', size: 11 },
    { op: 'add_field', page: 1, type: 'text', rect: [150, 120, 400, 142], name: 'Name' },
    { op: 'add_text', page: 1, point: [72, 173], text: 'I agree', size: 11 },
    { op: 'add_field', page: 1, type: 'checkbox', rect: [150, 170, 164, 184], name: 'Agree' },
    { op: 'add_text', page: 1, point: [72, 240], text: 'Signature', size: 11 },
    { op: 'add_field', page: 1, type: 'signature', rect: [150, 220, 400, 270], name: 'Signature' },
  ] })
  const copy = await p.json('POST', `/pdf/${made.id}/protect`, { owner: 'owner-pw', changes, printing })
  const bytes = await p.bytes(copy.path)
  return { id: copy.id as number, path: copy.path as string, bytes, flags: flagsOf(bytes) }
}

// flagsOf reads /P from a PDF's /Encrypt dictionary (never itself
// encrypted): the permission flags.
function flagsOf(pdf: Buffer): number {
  const text = pdf.toString('latin1')
  const at = text.lastIndexOf('/Standard')
  const m = /\/P\s+(-?\d+)\b/.exec(text.slice(Math.max(0, at - 600), at + 900))
  expect(m, 'the file has an /Encrypt dictionary with /P').not.toBeNull()
  return Number(m![1])
}

// On a touch screen there is no hover to read a switched-off tool's
// reason by: a tap on it says the reason, in the server's words, as
// Hearth says other refusals (a note at the top that goes by itself),
// and does nothing else. Every tool the file refuses, wherever the
// phone keeps it: in the row, under Annotate, under More, in Fill &
// Sign. Real taps (touch events, as a finger's), not clicks.
test('a tap on a tool the PDF refuses says why', async ({ page, baseURL }, info) => {
  test.skip(!info.project.use.hasTouch, 'touch screens')
  const p = await person(page, info, baseURL!, 'lockedtap')
  const form = await lockedForm(p, 'Application', 'fill-sign', 'high')
  const told = (await p.json('GET', `/pdf/${form.id}`)).restricted as Record<string, string>
  await openWithBar(page, form.id, /^This document has 2 fields to fill and 1 place to sign$/)
  const bar = page.getByRole('toolbar', { name: 'PDF tools' })
  // said: the reason shows, whole, in view.
  const said = async (reason: string) => {
    const note = page.locator('.toast', { hasText: reason }).last()
    await expect(note, reason).toBeVisible()
    await expect(note).toBeInViewport({ ratio: 1 })
    // Gone by itself before the next tap, so each tap's own note is seen.
    await expect(note).toBeHidden({ timeout: 10_000 })
  }
  const tapOff = async (b: Locator, reason: string) => {
    await expect(b).toHaveAttribute('aria-disabled', 'true')
    // (force: Playwright waits for an aria-disabled button to be enabled;
    // the tap itself is a finger's.)
    await b.tap({ force: true })
    await said(reason)
  }
  // In the row.
  await tapOff(bar.getByRole('button', { name: 'Edit text and pictures', exact: true }), told.edit)
  await expect(page.locator('.pdf-panel-body')).toHaveCount(0)
  // Under Annotate: each drawing tool.
  for (const name of ['Highlight', 'Draw', 'Text box', 'Stamp', 'Comment']) {
    if (!(await page.getByRole('group', { name: 'Annotate' }).isVisible())) await bar.getByRole('button', { name: 'Annotate', exact: true }).tap()
    await tapOff(page.getByRole('group', { name: 'Annotate' }).getByRole('button', { name, exact: true }), told.annotate)
  }
  await shot(page, info, 'pdf-locked-tap-annotate')
  if (await page.getByRole('group', { name: 'Annotate' }).isVisible()) await bar.getByRole('button', { name: 'Annotate', exact: true }).tap()
  // Under More: Prepare form and Redact.
  for (const [name, reason] of [['Prepare form', told.form], ['Redact', told.content]] as const) {
    if (!(await page.getByRole('group', { name: 'More' }).isVisible())) await bar.getByRole('button', { name: 'More', exact: true }).tap()
    await tapOff(page.getByRole('group', { name: 'More' }).getByRole('button', { name, exact: true }), reason)
  }
  if (await page.getByRole('group', { name: 'More' }).isVisible()) await bar.getByRole('button', { name: 'More', exact: true }).tap()
  await expect(page.locator('.pdf-panel-body')).toHaveCount(0)
  // In Fill & Sign: the marks and Add.
  await page.getByRole('button', { name: 'Fill & Sign' }).tap()
  const g = guide(page)
  await expect(g).toContainText('1 of 3 · Signature')
  await tapOff(g.getByRole('button', { name: 'Add a tick' }), told.place)
  await tapOff(g.getByRole('button', { name: 'Add', exact: true }), told.place)
  await expect(page.locator('.pdf-shape.placed')).toHaveCount(0)
})

// A form its author locked against changes still allows filling in its
// fields and signing its signature field (the PDF's permission flags,
// ISO 32000-2 Table 22: bit 9), and that is what Fill & Sign does there:
// the fields filled, the signature put into the signature field itself,
// saved as an update of the same file with its security untouched. What
// the flags do refuse (marks and anything else drawn onto the pages,
// comments, editing) is switched off beforehand, each tool saying why
// when pressed: never a refusal after the work (Maintainer, 2026-12-09: a
// rental application filled in, then "the document's security settings
// don't allow changes to the document" on Done).
test('a locked form is filled and signed in its own fields; what its security refuses is switched off', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'locked')
  const form = await lockedForm(p, 'Application', 'fill-sign', 'high')
  // Bit 9 (filling), not bits 4 (changes), 6 (comments) or 11 (pages).
  const bit = (n: number) => ((form.flags >>> 0) >> (n - 1)) & 1
  expect([bit(9), bit(4), bit(6), bit(11)]).toEqual([1, 0, 0, 0])
  const told = (await p.json('GET', `/pdf/${form.id}`)).restricted as Record<string, string>
  expect(Object.keys(told).sort()).toEqual(['annotate', 'content', 'copy', 'edit', 'form', 'pages', 'place'])

  await openWithBar(page, form.id, /^This document has 2 fields to fill and 1 place to sign$/)
  // The tools the file refuses keep their places, switched off; a press
  // says why and does nothing else.
  const tools = page.getByRole('toolbar', { name: 'PDF tools' })
  const editText = tools.getByRole('button', { name: 'Edit text and pictures' })
  await expect(editText).toHaveAttribute('aria-disabled', 'true')
  // (force: Playwright itself waits for an aria-disabled button to be enabled.)
  await editText.click({ force: true })
  await expect(page.getByText('This PDF allows filling its form but not editing its text and pictures').first()).toBeVisible()
  await expect(page.locator('.pdf-panel-body')).toHaveCount(0)
  await shot(page, info, 'pdf-locked-tools')

  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  const g = guide(page)
  await expect(g).toContainText('1 of 3 · Signature')
  // Marks and Add draw onto the page: off, with the reason.
  for (const name of ['Add a tick', 'Add a cross', 'Add a dot', 'Add']) await expect(g.getByRole('button', { name, exact: true })).toHaveAttribute('aria-disabled', 'true')
  await g.getByRole('button', { name: 'Add', exact: true }).click({ force: true })
  await expect(page.getByText('This PDF allows filling its form but not adding marks, text or pictures').first()).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Signature' })).toHaveCount(0)
  await g.getByRole('button', { name: 'Add a tick' }).click({ force: true })
  await expect(page.locator('.pdf-shape.placed')).toHaveCount(0)
  await shot(page, info, 'pdf-locked-guide')

  // The signature goes into the form's signature field, where it is.
  await g.getByRole('button', { name: 'Sign', exact: true }).click()
  await draw(page)
  await page.getByRole('dialog', { name: 'Signature' }).getByRole('button', { name: 'Use this' }).click()
  await expect(page.locator('.pdf-shape.placed img')).toBeVisible()
  await expect(page.locator('.pdf-shape.movable')).toHaveCount(0)
  // Then its fields, each focused in turn.
  await expect(g).toContainText('2 of 3 · Field')
  await expect.poll(() => page.evaluate(() => document.activeElement?.closest('.annotationLayer') !== null), { timeout: 10_000 }).toBe(true)
  await page.keyboard.type('Ada Lovelace')
  await g.getByRole('button', { name: 'Next' }).click()
  await expect(g).toContainText('3 of 3 · Tick box')
  await page.locator('.annotationLayer input[type="checkbox"]').first().check()
  await shot(page, info, 'pdf-locked-filled')
  await g.getByRole('button', { name: 'Done' }).click()
  await expect(page.getByText('Saved').first()).toBeVisible({ timeout: 60_000 })
  await expect(g).toBeHidden({ timeout: 60_000 })
  await expect(page.locator('.error-text')).toHaveCount(0)

  // Saved: the values and the signature in its field, nothing left to
  // ask for, and the file's security exactly as it was (the same flags,
  // the same bytes with the change appended).
  await expect.poll(async () => (await p.json('GET', `/pdf/${form.id}/needs`)).counts, { timeout: 30_000 }).toEqual({ fill: 0, sign: 0 })
  const fields = (await p.json('GET', `/pdf/${form.id}/fields`)).fields as { name: string; value: unknown; picture?: boolean }[]
  const field = (n: string) => fields.find((f) => f.name === n)!
  expect(field('Name').value).toBe('Ada Lovelace')
  expect(field('Agree').value).toBe(true)
  expect([field('Signature').picture, field('Signature').value]).toEqual([true, null])
  const saved = await p.bytes(form.path)
  expect(flagsOf(saved)).toBe(form.flags)
  expect(saved.subarray(0, form.bytes.length).equals(form.bytes), 'saved as an update of the same file').toBe(true)
  const after = await p.json('GET', `/pdf/${form.id}`)
  expect([after.encrypted, Object.keys(after.restricted).sort()]).toEqual([true, Object.keys(told).sort()])
  // The bar is gone (nothing to fill or sign), the signature drawn in its field.
  await expect(page.locator('.pdf-needs')).toHaveCount(0, { timeout: 30_000 })
  await shot(page, info, 'pdf-locked-saved')

  // A form that allows no filling at all says so in the bar, in place of
  // Fill & Sign, and its fields take no typing.
  const none = await lockedForm(p, 'Sealed', 'none', 'none')
  await openWithBar(page, none.id, /^This PDF doesn't allow filling its form$/)
  await expect(page.getByRole('button', { name: 'Fill & Sign' })).toHaveCount(0)
  const inputs = page.locator('.page[data-page-number="1"] .annotationLayer input')
  await expect(inputs).toHaveCount(2, { timeout: 15_000 })
  for (const el of await inputs.all()) await expect(el).toBeDisabled()
  await shot(page, info, 'pdf-locked-sealed')
})

test('no bar for a flat form or a scan: printed lines are not fields', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'flat')
  for (const [name, file] of [['foia.pdf', 'flat-form.pdf'], ['contract.pdf', 'scanned-contract.pdf']]) {
    const id = await p.upload('/' + name, fx(file))
    const needs = await p.json('GET', `/pdf/${id}/needs`)
    expect(needs.counts).toEqual({ fill: 0, sign: 0 })
    const answered = page.waitForResponse((r) => r.url().includes(`/pdf/${id}/needs`))
    await page.goto(`/pdf/${id}`)
    await answered
    await expect(page.locator('.page[data-page-number="1"] .canvasWrapper canvas').first()).toBeVisible({ timeout: 30_000 })
    await expect(page.locator('.pdf-needs')).toHaveCount(0)
  }
  await shot(page, info, 'pdf-detect-scan-no-bar')
})

test('Files marks PDFs that need a signature and lists them', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'badge')
  await p.json('POST', '/files/folder', { path: '/Forms' })
  const flat = await p.upload('/Forms/foia.pdf', fx('flat-form.pdf'))
  const letter = await p.upload('/Forms/letter.pdf', fx('doc.pdf'))
  // Give each browser its own bytes so another run cannot supply its badge.
  const made = await p.json('POST', '/pdf/new', { folder: '/Forms', name: 'agreement.pdf', from: 'text', text: p.name })
  const doc = await p.json('GET', `/pdf/${made.id}`)
  await p.json('POST', `/pdf/${made.id}/edit`, { etag: doc.etag, ops: [{ op: 'add_field', page: 1, type: 'signature', rect: [72, 600, 300, 640], name: 'Signature' }] })
  // Only the background worker can populate this answer. Asking for an
  // individual analysis here would also fill a missing cache entry.
  const ids = [flat, letter, made.id]
  await expect.poll(async () => (await p.json('POST', '/pdf/needs', { ids })).items, { timeout: 120_000 })
    .toEqual([{ id: made.id, fill: 0, sign: 1 }])
  await page.goto('/files/all/Forms')
  const row = page.getByRole('row').filter({ hasText: 'agreement.pdf' })
  await expect(row.locator('.badge', { hasText: 'Sign' })).toBeVisible()
  for (const other of ['foia.pdf', 'letter.pdf']) {
    const file = page.getByRole('row').filter({ hasText: other })
    await expect(file).toBeVisible()
    await expect(file.locator('.badge', { hasText: /Sign|Fill/ })).toHaveCount(0)
  }
  expect((await p.json('GET', `/pdf/${made.id}/needs`)).counts).toEqual({ fill: 0, sign: 1 })
  await shot(page, info, 'pdf-detect-badge')
  await page.goto('/files/to-sign')
  await expect(page.locator('.files-head .crumbs')).toContainText('Needs my signature')
  await expect(page.getByRole('row').filter({ hasText: 'agreement.pdf' })).toBeVisible()
  await expect(page.getByRole('row').filter({ hasText: 'foia.pdf' })).toHaveCount(0)
  await expect(page.getByRole('row').filter({ hasText: 'letter.pdf' })).toHaveCount(0)
  await shot(page, info, 'pdf-detect-to-sign')
  await page.emulateMedia({ colorScheme: 'dark' })
  await shot(page, info, 'pdf-detect-to-sign-dark')
})

test('a request places fields for two signers from the layout', async ({ page, baseURL }, info) => {
  const p = await person(page, info, baseURL!, 'req')
  const id = await p.upload('/tenancy.pdf', fx('tenancy-request.pdf'))
  await page.goto(`/pdf/signing/new?file=${id}`)
  await page.getByRole('button', { name: 'Add a signer' }).click()
  const names = page.getByLabel('Name')
  await names.nth(0).fill('Olu Owner')
  await page.getByLabel('Email').nth(0).fill('olu@example.org')
  await names.nth(1).fill('Hana Head')
  await page.getByLabel('Email').nth(1).fill('hana@example.org')
  // The owner's and the household head's blocks, given to signers 1 and
  // 2: each field says its signer's name, in their colour.
  const boxes = page.locator('.sign-box:not(.sign-ghost)')
  await expect(page.locator('.sign-box.signer-0[title*="(Owner)"]').first()).toBeVisible({ timeout: 60_000 })
  await expect(page.locator('.sign-box.signer-0[title*="(Owner)"]').first()).toContainText('Olu Owner')
  await expect(page.locator('.sign-box.signer-1[title*="(Head of household)"]').first()).toContainText('Hana Head')
  // Fields whose party the layout does not name are unassigned: the
  // first is given to the second signer from its menu, the rest removed.
  const loose = page.locator('.sign-box.unassigned')
  await boxes.first().scrollIntoViewIfNeeded()
  await shot(page, info, 'pdf-detect-request')
  if (await loose.count()) {
    await expect(loose.first()).toContainText('Unassigned')
    await loose.first().click()
    await page.getByRole('menuitemcheckbox', { name: 'Hana Head' }).click()
    while (await loose.count()) {
      await loose.first().click()
      await page.getByRole('menuitem', { name: 'Remove' }).click()
    }
  }
  // Moved: dragged 40 pixels to the right.
  const first = boxes.filter({ hasText: /Olu Owner · Signature/ }).first()
  await first.scrollIntoViewIfNeeded()
  const b = (await first.boundingBox())!
  await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2)
  await page.mouse.down()
  await page.mouse.move(b.x + b.width / 2 + 40, b.y + b.height / 2, { steps: 5 })
  await page.mouse.up()
  const moved = (await first.boundingBox())!
  expect(moved.x).toBeGreaterThan(b.x + 20)
  // Given to the other signer, then removed.
  const hana = await boxes.filter({ hasText: /Hana Head · Signature/ }).count()
  await page.mouse.click(moved.x + moved.width / 2, moved.y + moved.height / 2)
  await page.getByRole('menuitemcheckbox', { name: 'Hana Head' }).click()
  await expect(boxes.filter({ hasText: /Hana Head · Signature/ })).toHaveCount(hana + 1)
  const before = await boxes.count()
  await page.mouse.click(moved.x + moved.width / 2, moved.y + moved.height / 2)
  await page.getByRole('menuitem', { name: 'Remove' }).click()
  await expect(boxes).toHaveCount(before - 1)
  // Put back by hand, then sent.
  await page.getByRole('radiogroup', { name: 'For' }).getByRole('radio', { name: 'Olu Owner' }).click()
  await page.getByRole('radiogroup', { name: 'Field' }).getByRole('radio', { name: 'Signature' }).click()
  await page.getByTestId('page-2').click({ position: { x: 100, y: 200 } })
  await shot(page, info, 'pdf-detect-request-edited')
  await page.getByRole('button', { name: 'Send' }).click()
  await expect(page).toHaveURL(/\/pdf\/signing\/requests\/\d+/, { timeout: 60_000 })
})
