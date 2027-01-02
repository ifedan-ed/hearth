// What a person has typed into a PDF and not saved is never dropped
// without a word: not while the file is being saved, not when the server
// makes a version of its own (Recognise text), and a tool that makes a
// new file of the PDF puts it in. And the panels show what they name: a
// contents entry its own title, a comparison the pages it says.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { makePdf } from './pdfgen'
import { open, pageBox, person, tool } from './pdfpage'

test.setTimeout(180_000)

type Field = { name: string; value: unknown }

// form is a PDF of two text fields, First and Second.
async function form(page: Page, info: TestInfo, baseURL: string, name: string) {
  const s = await person(page, info, baseURL, name)
  const made = await s.json('POST', '/pdf/new', { folder: '/', name: 'Form', from: 'text', text: 'Two answers' })
  const { etag } = await s.json('GET', `/pdf/${made.id}`)
  const field = (n: string, y: number) => ({ op: 'add_field', page: 1, type: 'text', name: n, rect: [72, y, 272, y + 24] })
  await s.json('POST', `/pdf/${made.id}/edit`, { etag, ops: [field('First', 140), field('Second', 200)] })
  const values = async (id: number) => Object.fromEntries(((await s.json('GET', `/pdf/${id}/fields`)).fields as Field[]).map((f) => [f.name, f.value]))
  return { ...s, id: made.id as number, values }
}

const input = (page: Page, name: string) => page.locator(`.annotationLayer [name="${name}"]`)
const save = (page: Page) => page.getByRole('button', { name: 'Save', exact: true })

test('a field typed into while the PDF is being saved keeps what it shows', async ({ page, baseURL }, info) => {
  const f = await form(page, info, baseURL!, 'pdfwhile')
  await open(page, f.id)
  await input(page, 'First').fill('one')
  // A slow connection: the save's answer comes when the test lets it.
  let letGo = () => {}
  const answer = new Promise<void>((r) => { letGo = r })
  await page.route('**/api/v1/pdf/*/content*', async (route) => { await answer; await route.continue() })
  const sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().includes(`/pdf/${f.id}/content`))
  await save(page).click()
  await sent
  await input(page, 'Second').click()
  await page.keyboard.type('two')
  const shown = await input(page, 'Second').inputValue()
  letGo()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  // The new version is on screen (its fields are drawn anew).
  await expect(input(page, 'First')).toHaveValue('one', { timeout: 30_000 })
  await page.waitForTimeout(1500)
  await expect(input(page, 'Second'), 'what the field showed is still there').toHaveValue(shown)
  // And it takes typing again.
  await input(page, 'Second').fill('two')
  await save(page).click()
  await expect.poll(() => f.values(f.id), { timeout: 30_000 }).toMatchObject({ First: 'one', Second: 'two' })
})

test('a stroke drawn while the PDF is being saved is not taken and lost', async ({ page, baseURL }, info) => {
  const f = await form(page, info, baseURL!, 'pdfstroke')
  await open(page, f.id)
  const strokes = page.locator('.annotationEditorLayer .inkEditor')
  const draw = async (y: number) => {
    const b = await pageBox(page, 1)
    await page.mouse.move(b.x + b.width * 0.3, b.y + b.height * y)
    await page.mouse.down()
    await page.mouse.move(b.x + b.width * 0.5, b.y + b.height * (y + 0.03), { steps: 5 })
    await page.mouse.up()
  }
  const layer = page.locator('.page[data-page-number="1"] .annotationEditorLayer.inkEditing')
  await tool(page, 'Draw')
  await expect(layer).toBeAttached({ timeout: 10_000 })
  await draw(0.4)
  await expect(save(page)).toBeEnabled()
  let letGo = () => {}
  const answer = new Promise<void>((r) => { letGo = r })
  await page.route('**/api/v1/pdf/*/content*', async (route) => { await answer; await route.continue() })
  const sent = page.waitForRequest((r) => r.method() === 'PUT' && r.url().includes(`/pdf/${f.id}/content`))
  await save(page).click()
  await sent
  const before = await strokes.count()
  await tool(page, 'Draw')
  await expect(layer).toBeAttached({ timeout: 10_000 })
  await draw(0.46)
  expect(await strokes.count(), 'nothing is drawn that the new version would throw away').toBe(before)
  letGo()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  // The new version takes strokes again.
  await expect(save(page)).toBeDisabled()
  await expect(async () => {
    await tool(page, 'Draw')
    await expect(layer).toBeAttached({ timeout: 3_000 })
  }).toPass({ timeout: 30_000 })
  await draw(0.46)
  await expect(save(page)).toBeEnabled({ timeout: 10_000 })
})

test('the undo key pressed twice at once takes back one step', async ({ page, baseURL }, info) => {
  const f = await form(page, info, baseURL!, 'pdfundo')
  await open(page, f.id)
  await input(page, 'First').fill('one')
  await save(page).click()
  await expect.poll(() => f.values(f.id), { timeout: 30_000 }).toMatchObject({ First: 'one' })
  await expect(save(page)).not.toHaveAttribute('aria-busy', 'true', { timeout: 30_000 })
  let asked = 0
  page.on('request', (r) => { if (r.url().endsWith(`/pdf/${f.id}/undo`)) asked++ })
  await page.evaluate(() => {
    const mac = /Mac|iPhone|iPad/.test(navigator.platform)
    for (let i = 0; i < 2; i++) document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: !mac, metaKey: mac, bubbles: true, cancelable: true }))
  })
  await expect.poll(async () => (await f.values(f.id)).First || '', { timeout: 30_000 }).toBe('')
  await page.waitForTimeout(1500)
  expect(asked).toBe(1)
  await expect(page.getByText('can no longer be undone')).toHaveCount(0)
})

// catchEvents keeps the page's event stream at hand, so that a test can
// say what comes over it.
async function catchEvents(page: Page) {
  await page.addInitScript(() => {
    const Native = window.EventSource
    window.EventSource = class extends Native {
      constructor(url: string | URL, init?: EventSourceInit) {
        super(url, init)
        ;(window as unknown as { __events: EventSource }).__events = this
      }
    }
  })
}

test('text recognised meanwhile does not drop unsaved answers', async ({ page, baseURL }, info) => {
  await catchEvents(page)
  const f = await form(page, info, baseURL!, 'pdfmeanwhile')
  await open(page, f.id)
  await input(page, 'First').fill('typed, not saved')
  // The server's own new version of the file, and its notification.
  const { etag } = await f.json('GET', `/pdf/${f.id}`)
  await f.json('POST', `/pdf/${f.id}/edit`, { etag, ops: [{ op: 'note', page: 1, point: [300, 300], text: 'from the server' }] })
  await page.evaluate((id) => {
    const data = JSON.stringify({ kind: 'files', link: `/pdf/${id}`, subject: 'Text recognised' })
    ;(window as unknown as { __events: EventSource }).__events.dispatchEvent(new MessageEvent('notification', { data }))
  }, f.id)
  await expect.poll(() => f.values(f.id), { timeout: 30_000 }).toMatchObject({ First: 'typed, not saved' })
  await expect(input(page, 'First')).toHaveValue('typed, not saved', { timeout: 30_000 })
  const raw = (await f.raw('/Form.pdf')).toString('latin1')
  expect(raw, 'the server\'s own change is still in the file').toContain('from the server')
})

test('text recognised while the event stream was down does not drop unsaved answers', async ({ page, baseURL }, info) => {
  const f = await form(page, info, baseURL!, 'pdfcatchup')
  // The job runs, as the server would say while it does.
  await page.route('**/api/v1/pdf/*/needs*', async (route) => {
    const r = await route.fetch()
    await route.fulfill({ response: r, json: { ...(await r.json()), recognising: true } })
  })
  const told = page.waitForResponse((r) => r.url().includes('/needs'))
  await open(page, f.id)
  await told
  await input(page, 'First').fill('typed, not saved')
  const { etag } = await f.json('GET', `/pdf/${f.id}`)
  await f.json('POST', `/pdf/${f.id}/edit`, { etag, ops: [{ op: 'note', page: 1, point: [300, 300], text: 'from the server' }] })
  // The network is back: a new stream, and the page catches up.
  const drawn = page.waitForResponse((r) => r.url().includes('/needs'))
  await page.evaluate(() => { dispatchEvent(new Event('online')) })
  await drawn
  await expect(input(page, 'First')).toHaveValue('typed, not saved', { timeout: 30_000 })
  await expect.poll(() => f.values(f.id), { timeout: 30_000 }).toMatchObject({ First: 'typed, not saved' })
})

test('a copy of pages has the answers on screen', async ({ page, baseURL }, info) => {
  const f = await form(page, info, baseURL!, 'pdfcopy')
  await open(page, f.id)
  await input(page, 'First').fill('in the copy')
  await tool(page, 'Pages')
  const made = page.waitForResponse((r) => r.url().includes('/extract') && r.ok())
  await page.getByRole('button', { name: 'Copy to new PDF' }).click()
  const [copy] = (await (await made).json()).files as { id: number }[]
  expect(await f.values(copy.id)).toMatchObject({ First: 'in the copy' })
})

test('a contents entry that took another\'s place renames by its own title', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfentry')
  const id = await s.upload('/marks.pdf', makePdf([{ w: 612, h: 792, lines: ['A page'] }], [{ title: 'First entry', page: 1 }, { title: 'Second entry', page: 1 }]))
  await open(page, id)
  await tool(page, 'Contents')
  const panel = page.locator('.pdf-panel')
  await panel.getByRole('button', { name: 'Edit contents' }).click()
  await panel.getByRole('button', { name: 'Change First entry' }).click()
  await panel.getByRole('button', { name: 'Delete' }).click()
  await expect(panel.getByRole('button', { name: 'Change First entry' })).toHaveCount(0, { timeout: 30_000 })
  await panel.getByRole('button', { name: 'Change Second entry' }).click()
  await expect(panel.getByRole('textbox', { name: 'Title', exact: true })).toHaveValue('Second entry')
})

test('a comparison paged through quickly shows the page it names', async ({ page, baseURL }, info) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  const s = await person(page, info, baseURL!, 'pdfpages')
  // Long enough to draw that the next press comes before a page is done.
  const pages = (word: string) => makePdf([1, 2, 3, 4, 5].map((n) => ({ w: 612, h: 792, lines: [`Page ${n} of the letter`, `the ${word} of part ${n}`, ...Array.from({ length: 1500 }, () => 'and all the rest of it is the same, line after line after line')] })))
  const id = await s.upload('/letter.pdf', pages('beginning'))
  await s.upload('/letter.pdf', pages('conclusion'))
  await open(page, id)
  await tool(page, 'More tools')
  const panel = page.locator('.pdf-panel')
  await panel.getByRole('button', { name: 'Compare', exact: true }).first().click()
  const choice = panel.getByLabel('Version to compare with')
  await expect(choice.locator('option')).not.toHaveCount(0)
  await choice.selectOption({ index: (await choice.locator('option').count()) - 1 })
  await panel.getByRole('button', { name: 'Compare', exact: true }).last().click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.locator('.pdf-cmp-marks.new rect').first()).toBeAttached({ timeout: 60_000 })
  const next = dialog.getByRole('button', { name: 'Next page' })
  // Each press before the page it left is drawn.
  await next.evaluate(async (b) => {
    for (let i = 0; i < 4; i++) {
      ;(b as HTMLButtonElement).click()
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    }
  })
  await expect(dialog.getByText('Page 5', { exact: true })).toBeVisible()
  await expect(dialog.locator('canvas[aria-label="Page 5"]')).toHaveCount(2)
  await page.waitForTimeout(1000)
  expect(errors).toEqual([])
})
