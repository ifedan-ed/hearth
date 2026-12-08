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
// kid) and /AS on each widget.
import { expect, request, test, type Page } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'
import { tool } from './pdfpage'
import { makeTickForm, tickRows, type TickField } from './pdfgen'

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

// saved reads the file's objects (the last definition of each, as a
// reader does after an incremental save) and answers, for each box, /V
// of its field and /AS of its widget.
function saved(pdf: Buffer, fields: TickField[]) {
  const text = pdf.toString('latin1')
  const objs = new Map<number, string>()
  for (const m of text.matchAll(/(\d+) 0 obj([\s\S]*?)endobj/g)) objs.set(Number(m[1]), m[2])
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

    await page.goto(`/pdf/${id}`)
    const boxes = page.locator('.page[data-page-number="1"] .annotationLayer input[type="checkbox"]')
    await expect(boxes).toHaveCount(tickRows.fields.length, { timeout: 30_000 })
    await page.locator('.page[data-page-number="1"]').evaluate((el) => el.scrollIntoView({ block: 'center' }))
    if (mode === 'edit') {
      await tool(page, 'Edit text and pictures')
      // The editor's text layer is on once its engine is there.
      await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
      await page.waitForTimeout(1500)
    }
    const touch = !!info.project.use.hasTouch
    for (const f of tickRows.fields) {
      const at = await press(page, f, touch)
      await page.waitForTimeout(400)
      const st = await state(page, f.name, at)
      expect({ ticked: st.ticked, onTop: st.onTop, editing: st.editing }, `box ${f.name} (${f.shape}) after a press`).toEqual({ ticked: true, onTop: true, editing: false })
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
    await expect.poll(async () => {
      const bytes = Buffer.from(await (await ctx.get('/api/v1/files/content?path=%2Fticks.pdf')).body())
      return saved(bytes, tickRows.fields)
    }, { timeout: 30_000 }).toEqual(Object.fromEntries(tickRows.fields.map((f) => [f.name, { V: 'Yes', AS: 'Yes' }])))
    const listed = (await (await ctx.get(`/api/v1/pdf/${id}/fields`, { headers: { 'X-CSRF-Token': csrf } })).json()).fields as { name: string; value: unknown }[]
    for (const f of tickRows.fields) expect(listed.find((l) => l.name === f.name)?.value, `box ${f.name} as the engine reads it`).toBe(true)

    // Opened again, the boxes are ticked.
    await page.reload()
    await expect(boxes).toHaveCount(tickRows.fields.length, { timeout: 30_000 })
    for (const f of tickRows.fields) await expect(page.locator(`.page[data-page-number="1"] .annotationLayer input[name="${f.name}"]`)).toBeChecked()
  })
}
