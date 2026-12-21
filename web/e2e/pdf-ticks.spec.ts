// Tick boxes of a form exported from a word processor (Maintainer,
// 2026-12-08: in a rental application the No of "Are you in the
// Military?" and "Medical Resident?" could not be ticked, the Yes beside
// each could). The page prints "❑ Yes ❑ No" with a field over each box;
// some fields are one object, others a field with one unnamed kid
// (pdfgen.ts tickRows). A press on a box is the box's in every mode: in
// the Edit mode the text editor took it, opening the printed text under
// it for editing (or starting new text beside it). Each box is pressed
// where a person presses it, at its centre, in the Select mode and in
// the Edit mode, then the form is saved and read back: the ticked state
// must be what another reader reads, /V on the field (the parent of a
// kid) and /AS on each widget. One press also takes a tick off again
// (Maintainer: a ticked box took several clicks to clear), and in a Yes/No
// pair held as one field with two kids a press moves the tick, the
// ticked one clears it, and the field's /V follows the tick when saved.
//
// Fill & Sign's marks (marks.ts): a tick, a cross and a dot put on the
// page where no field is, one moved, one removed, saved on Done as page
// content the engine lists as pictures.
import { expect, request, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { tool } from './pdfpage'
import { makeTickForm, tickRows, type TickField, type TickPair } from './pdfgen'

test.setTimeout(180_000)

// press presses a box at its centre as a person does: a click with a
// mouse, a tap on a touch screen. It answers the point pressed.
async function press(page: Page, f: TickField, touch: boolean) {
  const at = await page.evaluate((r) => {
    const div = document.querySelector('.page[data-page-number="1"]') as HTMLElement
    const pr = div.getBoundingClientRect()
    const k = div.clientWidth / 612
    return { x: pr.left + div.clientLeft + ((r[0] + r[2]) / 2) * k, y: pr.top + div.clientTop + (792 - (r[1] + r[3]) / 2) * k }
  }, f.rect)
  if (touch) await page.touchscreen.tap(at.x, at.y)
  else await page.mouse.click(at.x, at.y)
  return at
}

// state is what the page shows of a box after a press: whether its
// control is ticked and still the top element at its centre, and whether
// the Edit mode opened text (a block's field or new text) instead.
async function state(page: Page, name: string, at: { x: number; y: number }) {
  return page.evaluate(({ name, at }) => {
    const box = [...document.querySelectorAll<HTMLInputElement>('.annotationLayer input[type="checkbox"]')].find((i) => i.name === name)
    return {
      ticked: !!box?.checked,
      onTop: document.elementFromPoint(at.x, at.y) === box,
      editing: document.activeElement instanceof HTMLTextAreaElement || document.querySelectorAll('.pdf-shape.newtext, .pdf-te-outline').length > 0,
    }
  }, { name, at })
}

// pairState is the pair's two boxes, Yes then No, as ticked on the page.
const pairState = (page: Page) => page.evaluate((name) => [...document.querySelectorAll<HTMLInputElement>('.annotationLayer input[type="checkbox"]')]
  .filter((i) => i.name === name).sort((a, b) => a.getBoundingClientRect().x - b.getBoundingClientRect().x).map((i) => i.checked), tickRows.pair.name)

// pressKid presses one of the pair's boxes by its answer.
const pressKid = (page: Page, state: string, touch: boolean) =>
  press(page, { name: tickRows.pair.name, shape: 'kid', rect: tickRows.pair.kids.find((k) => k.state === state)!.rect }, touch)

// objects reads a PDF's objects, the last definition of each (as a
// reader does after an incremental save).
function objects(pdf: Buffer) {
  const objs = new Map<number, string>()
  for (const m of pdf.toString('latin1').matchAll(/(\d+) 0 obj([\s\S]*?)endobj/g)) objs.set(Number(m[1]), m[2])
  return objs
}

// pairSaved answers the pair's /V and each kid's /AS by its answer.
function pairSaved(pdf: Buffer, pair: TickPair) {
  const objs = objects(pdf)
  const [num, body] = [...objs].find(([, b]) => new RegExp(`/T\\s*\\(${pair.name}\\)`).test(b)) ?? []
  if (num === undefined || body === undefined) return null
  const kids = [...objs.values()].filter((b) => new RegExp(`/Parent\\s+${num}\\s+0\\s+R`).test(b))
  const asOf = (state: string) => /\/AS\s*\/(\w+)/.exec(kids.find((k) => new RegExp(`/N\\s*<<[^>]*/${state}\\b`).test(k)) ?? '')?.[1]
  return { V: /\/V\s*\/(\w+)/.exec(body)?.[1], ...Object.fromEntries(pair.kids.map((k) => [k.state, asOf(k.state)])) }
}

const content = (ctx: Awaited<ReturnType<typeof request.newContext>>) => ctx.get('/api/v1/files/content?path=%2Fticks.pdf').then(async (r) => Buffer.from(await r.body()))

// saved reads the file's objects (the last definition of each, as a
// reader does after an incremental save) and answers, for each box, /V
// of its field and /AS of its widget.
function saved(pdf: Buffer, fields: TickField[]) {
  const objs = objects(pdf)
  const out: Record<string, { V?: string; AS?: string }> = {}
  for (const f of fields) {
    // The field: the object named (T) by the box's name.
    const [num, body] = [...objs].find(([, b]) => new RegExp(`/T\\s*\\(${f.name}\\)`).test(b)) ?? []
    if (num === undefined || body === undefined) continue
    const widget = f.shape === 'merged' ? body : [...objs.values()].find((b) => new RegExp(`/Parent\\s+${num}\\s+0\\s+R`).test(b)) ?? ''
    out[f.name] = { V: /\/V\s*\/(\w+)/.exec(body)?.[1], AS: /\/AS\s*\/(\w+)/.exec(widget)?.[1] }
  }
  return out
}

for (const mode of ['select', 'edit'] as const) {
  test(`every tick box takes a press (${mode} mode), and the ticks are saved for other readers`, async ({ page, baseURL }, info) => {
    const name = unique(test.info(), 'ticks')
    await makeUser(baseURL!, name)
    await signIn(page, name, password)
    await signedIn(page)
    const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
    const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
    const up = await ctx.put('/api/v1/files/content?path=%2Fticks.pdf', { data: makeTickForm(), headers: { 'X-CSRF-Token': csrf } })
    const id = (await up.json()).id as number

    // Reproduce the notice arriving just after the first mouse click.
    // Its height used to move the box away from the point pressed.
    const touch = !!info.project.use.hasTouch
    const notice = page.getByRole('button', { name: 'Fill & Sign', exact: true })
    let delayed = mode === 'select' && !touch
    let release!: () => void
    if (delayed) {
      const held = new Promise<void>((resolve) => { release = resolve })
      await page.route(`**/pdf/${id}/needs`, async (route) => {
        await held
        await route.continue()
      }, { times: 1 })
    }
    const renderErrors: string[] = []
    page.on('console', (m) => {
      if (m.type() === 'error' && m.text().includes('renderView:')) renderErrors.push(m.text())
    })
    await page.goto(`/pdf/${id}`)
    const boxes = page.locator('.page[data-page-number="1"] .annotationLayer input[type="checkbox"]')
    const all = tickRows.fields.length + tickRows.pair.kids.length
    await expect(boxes).toHaveCount(all, { timeout: 30_000 })
    if (delayed) await expect(notice).toHaveCount(0)
    else await expect(notice).toBeVisible({ timeout: 30_000 })
    await page.locator('.page[data-page-number="1"]').evaluate((el) => el.scrollIntoView({ block: 'center' }))
    if (mode === 'edit') {
      await tool(page, 'Edit text and pictures')
      // The editor's text layer is on once its engine is there.
      await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
      await page.waitForTimeout(1500)
    }
    // Each box: a press ticks it, the next takes the tick off, the next
    // ticks it again: one press each.
    for (const f of tickRows.fields) {
      for (const ticked of [true, false, true]) {
        const at = await press(page, f, touch)
        if (delayed) {
          expect(await state(page, f.name, at)).toEqual({ ticked: true, onTop: true, editing: false })
          release()
          delayed = false
          await expect(notice).toBeVisible({ timeout: 30_000 })
        }
        await page.waitForTimeout(300)
        expect(await state(page, f.name, at), `box ${f.name} (${f.shape}) after a press`).toEqual({ ticked, onTop: true, editing: false })
      }
    }
    // The pair: the tick goes where pressed, and the ticked one clears.
    for (const [answer, want] of [['No', [false, true]], ['Yes', [true, false]], ['Yes', [false, false]], ['No', [false, true]]] as const) {
      await pressKid(page, answer, touch)
      await page.waitForTimeout(300)
      expect(await pairState(page), `the pair after a press on ${answer}`).toEqual(want)
    }
    await page.screenshot({ path: `screenshots/pdf-ticks-${mode}-${info.project.name}.png` })
    if (mode === 'edit' && !touch) {
      // With the row's printed text open for editing (a click on "Yes"),
      // the boxes inside the block still take a press: the open block's
      // layer is not over them, and the block stays open. (Its side
      // handles keep their 44 px at its two edges, over the boxes there.)
      // Each box is pressed again (it was ticked: now unticked). With a
      // mouse only: at a phone's scale those handles cover the whole of
      // a short row like this one.
      const yes = tickRows.lines.find((l) => l.text === 'Yes')!
      await press(page, { name: 'Yes', shape: 'merged', rect: [yes.x + 2, yes.y + 1, yes.x + 12, yes.y + 7] }, touch)
      await expect(page.locator('.pdf-te-outline').first()).toBeVisible({ timeout: 10_000 })
      const inside = tickRows.fields.filter((f) => f.name === '05' || f.name === '06')
      for (const f of inside) {
        const at = await press(page, f, touch)
        await page.waitForTimeout(400)
        const s = await state(page, f.name, at)
        expect({ ticked: s.ticked, onTop: s.onTop, editing: s.editing }, `box ${f.name} (${f.shape}) inside text being edited`).toEqual({ ticked: false, onTop: true, editing: true })
      }
      await page.keyboard.press('Escape')
      for (const f of inside) await press(page, f, touch)
    }

    // Saved, every box reads as ticked: on the field (the parent of a
    // kid) and on its widget, in the file's bytes and in the engine's
    // own reading of the form.
    await page.getByRole('button', { name: 'Save', exact: true }).first().click()
    await expect.poll(async () => saved(await content(ctx), tickRows.fields), { timeout: 30_000 })
      .toEqual(Object.fromEntries(tickRows.fields.map((f) => [f.name, { V: 'Yes', AS: 'Yes' }])))
    expect(pairSaved(await content(ctx), tickRows.pair), 'the pair in the saved file').toEqual({ V: 'No', Yes: 'Off', No: 'No' })
    const listed = (await (await ctx.get(`/api/v1/pdf/${id}/fields`, { headers: { 'X-CSRF-Token': csrf } })).json()).fields as { name: string; value: unknown }[]
    for (const f of tickRows.fields) expect(listed.find((l) => l.name === f.name)?.value, `box ${f.name} as the engine reads it`).toBe(true)

    // Opened again, the boxes are ticked.
    await page.reload()
    await expect(boxes).toHaveCount(all, { timeout: 30_000 })
    for (const f of tickRows.fields) await expect(page.locator(`.page[data-page-number="1"] .annotationLayer input[name="${f.name}"]`)).toBeChecked()
    await expect.poll(() => pairState(page)).toEqual([false, true])

    // The pair's tick moved and saved twice: /V follows it each time,
    // also when the widget saved first is the one the tick left (pdf.js
    // wrote /V /Off then: pdfjs-worker-patches.mjs, 4).
    if (mode === 'select') {
      for (const [answer, want] of [['Yes', { V: 'Yes', Yes: 'Yes', No: 'Off' }], ['No', { V: 'No', Yes: 'Off', No: 'No' }]] as const) {
        const before = await content(ctx)
        await expect(notice).toBeVisible({ timeout: 30_000 })
        await page.locator('.page[data-page-number="1"]').evaluate((el) => el.scrollIntoView({ block: 'center' }))
        await pressKid(page, answer, touch)
        await page.getByRole('button', { name: 'Save', exact: true }).first().click()
        await expect.poll(async () => (await content(ctx)).length, { timeout: 30_000 }).not.toBe(before.length)
        expect(pairSaved(await content(ctx), tickRows.pair), `the pair saved on ${answer}`).toEqual(want)
        await page.reload()
        await expect(boxes).toHaveCount(all, { timeout: 30_000 })
        await expect.poll(() => pairState(page)).toEqual([want.Yes === 'Yes', want.No === 'No'])
      }
    }
    expect(renderErrors).toEqual([])
  })
}

test('Fill & Sign puts a tick, a cross and a dot on the page, kept on Done', async ({ page, baseURL }, info) => {
  const name = unique(test.info(), 'marks')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL! } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
  const up = await ctx.put('/api/v1/files/content?path=%2Fticks.pdf', { data: makeTickForm(), headers: { 'X-CSRF-Token': csrf } })
  const id = (await up.json()).id as number
  const pictures = async () => ((await (await ctx.get(`/api/v1/pdf/${id}/images?page=1`, { headers: { 'X-CSRF-Token': csrf } })).json()).images ?? []) as { rect: number[] }[]
  expect(await pictures()).toHaveLength(0)

  await page.goto(`/pdf/${id}`)
  await page.getByRole('button', { name: 'Fill & Sign' }).click()
  // The guide scrolls to its first field; marks are added once it has.
  await page.waitForTimeout(1500)
  const marks = page.locator('.pdf-overlay .pdf-shape.placed')
  for (const label of ['Add a tick', 'Add a cross', 'Add a dot']) await page.getByRole('button', { name: label }).click()
  await expect(marks).toHaveCount(3)
  // The dot (picked, as the last added) is moved: dragged with a mouse.
  const dot = page.getByRole('group', { name: 'Dot' })
  // A box relative to the page (the view may scroll meanwhile).
  const onPage = async () => {
    const [d, p] = [(await dot.boundingBox())!, (await page.locator('.page[data-page-number="1"]').boundingBox())!]
    return { ...d, x: d.x - p.x, y: d.y - p.y }
  }
  if (!info.project.use.hasTouch) {
    const b = (await dot.boundingBox())!
    const before = await onPage()
    await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2)
    await page.mouse.down()
    await page.mouse.move(b.x + b.width / 2 + 60, b.y + b.height / 2 + 40, { steps: 6 })
    await page.mouse.up()
    // Taken by its middle, a mark moves and keeps its size.
    const a = await onPage()
    expect(Math.abs(a.x - before.x - 60) <= 2 && Math.abs(a.y - before.y - 40) <= 2 && Math.abs(a.width - before.width) <= 1, `dot moved from ${JSON.stringify(before)} to ${JSON.stringify(a)}`).toBe(true)
  }
  // The cross is picked and removed.
  await page.getByTitle('Cross', { exact: true }).click()
  await page.getByRole('button', { name: 'Remove mark' }).click()
  await expect(marks).toHaveCount(2)
  await page.screenshot({ path: `screenshots/pdf-marks-${info.project.name}.png` })
  await page.getByRole('button', { name: 'Done' }).click()
  // Saved as page content: the engine lists two pictures on the page.
  await expect.poll(async () => (await pictures()).length, { timeout: 30_000 }).toBe(2)
  await expect(marks).toHaveCount(0)
})
