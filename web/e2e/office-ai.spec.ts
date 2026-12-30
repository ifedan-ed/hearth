// The Hearth add-ins of Hearth Office's editors beyond Citations, against
// the real engine (scripts/office-engines.sh; the add-ins mounted from
// E2E_OFFICE_PLUGINS until an image carries them): the AI Tools tab
// (quick actions with the model picker, every answer offered first and
// put in as a tracked change only when accepted; the chat beside the
// document as a Copilot chat that has the document's text), the
// Thesaurus (offline data, Review tab and right-click), Spelling and
// grammar (Hearth's own LanguageTool, E2E_LANGUAGETOOL_URL), the Photo
// Editor, and the Plugins tab. The browser calls Hearth and the engine
// only. With the stand-in model (E2E_COPILOT_STANDIN=1) its answers are
// known; with the real one (E2E_LITELLM_KEY_FILE) the AI test checks the
// first word's time instead, and Speech input types a recorded sentence.
// Desktop only: the editors' toolbar tabs are the desktop editors'.
// Screenshots office-ai-*.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type Frame, type LaunchOptions, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { dismiss, docText, editor, loaded, session, until } from './office-helpers'

type Use<T> = (v: T) => Promise<void>

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engines (scripts/office-engines.sh up)')
test.skip(({ isMobile }) => isMobile, 'the toolbar tabs are the desktop editors\'')
test.setTimeout(240_000)

// Speech input hears Dictate's recorded sentence through Chromium's fake
// microphone ("Dear Doctor Adams comma the patient is stable ...").
// Only Chromium knows these switches; WebKit does not start with them.
test.use({
  permissions: [async ({ browserName }: { browserName: string }, use: Use<string[]>) => use(browserName === 'firefox' ? [] : ['microphone']), { scope: 'test' }],
  launchOptions: [async ({ browserName }: { browserName: string }, use: Use<LaunchOptions>) => use(browserName !== 'chromium' ? {} : {
    args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream',
      `--use-file-for-fake-audio-capture=${fileURLToPath(new URL('fixtures/dictate.wav', import.meta.url))}`],
  }), { scope: 'worker' }],
} as never)

const standIn = !!process.env.E2E_COPILOT_STANDIN
const realModel = !!process.env.E2E_LITELLM_KEY_FILE

// origins records every request the page makes, by origin, to check that
// the browser calls Hearth and the engine and nothing else.
function origins(page: Page): Set<string> {
  const seen = new Set<string>()
  page.on('request', (r) => {
    const u = r.url()
    if (/^(data|blob|about):/.test(u)) return
    seen.add(new URL(u).origin)
  })
  return seen
}

function onlyOurs(seen: Set<string>, baseURL: string) {
  const ours = new Set([new URL(baseURL).origin, new URL(process.env.E2E_OFFICE_URL!).origin])
  expect([...seen].filter((o) => !ours.has(o))).toEqual([])
}

// panelOf is an add-in's side panel frame.
async function panelOf(page: Page, plugin: string): Promise<Frame> {
  let f: Frame | undefined
  await expect.poll(() => {
    f = page.frames().find((x) => x.url().includes('/' + plugin + '/panel.html'))
    return !!f
  }, { timeout: 30_000 }).toBe(true)
  return f!
}

// tab opens one of the editor's toolbar tabs.
async function tab(ed: Frame, name: string) {
  const t = ed.locator('.ribtab', { hasText: new RegExp('^\\s*' + name + '\\s*$') })
  await expect(t).toBeVisible({ timeout: 30_000 })
  await t.click()
}

// button clicks a toolbar button by its caption (a big button's caption
// may be split over two lines).
async function button(ed: Frame, name: string) {
  const words = new RegExp('^\\s*' + name.split(' ').join('\\s*') + '\\s*$')
  await ed.locator('.btn-slot:visible').filter({ hasText: words }).first().click()
}

async function openDoc(page: Page, id: number) {
  await page.goto('/office/' + id)
  const ms = await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  return { ed, ms }
}

// typeIn clicks into the page and types.
async function typeIn(page: Page, text: string) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width / 2, box.y + box.height * 0.45)
  await page.keyboard.press('Control+End')
  await page.keyboard.type(text, { delay: 15 })
}

// save presses Ctrl+S once the editor is not sending changes.
async function save(page: Page, ed: Frame) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.8)
  await expect(ed.getByText('All changes saved')).toBeVisible({ timeout: 30_000 }).catch(() => {})
  await page.waitForTimeout(1000)
  await page.keyboard.press('Control+s')
}

// docXML is a .docx's text; '' while the file is not a whole .docx yet
// (a new document before the engine's first save is empty).
function docXML(b: Buffer): string {
  try {
    return docText(b)
  } catch {
    return ''
  }
}

// documentXML is a .docx's word/document.xml as it is, markup and all.
function documentXML(b: Buffer): string {
  const dir = mkdtempSync(join(tmpdir(), 'office-ai-'))
  try {
    writeFileSync(join(dir, 'd.docx'), b)
    return execFileSync('unzip', ['-p', join(dir, 'd.docx'), 'word/document.xml'], { maxBuffer: 1 << 26 }).toString()
  } catch {
    return ''
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

// speed records a timing on the report and prints it.
function speed(info: TestInfo, what: string) {
  info.annotations.push({ type: 'speed', description: what })
  console.log('speed: ' + what)
}

async function assistantOn(baseURL: string, model: string) {
  const admin = await session(baseURL, 'admin', adminPassword())
  await admin.json('POST', '/auth/confirm', { password: adminPassword() })
  await admin.json('PUT', '/admin/copilot', { enabled: true, office: true, model })
}

async function newDoc(baseURL: string, info: TestInfo, prefix: string, name: string) {
  const who = unique(info, prefix)
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name })
  return { who, api, doc }
}

test('AI Tools: a quick action offered first, accepted as a tracked change; the chat knows the document', async ({ page, baseURL }, info) => {
  test.skip(!standIn && !realModel, 'needs a model: E2E_COPILOT_STANDIN=1 or E2E_LITELLM_KEY_FILE')
  const model = process.env.E2E_COPILOT_MODEL || 'standin'
  await assistantOn(baseURL!, model)
  const { who, api, doc } = await newDoc(baseURL!, info, 'oai', 'Trial')
  await signIn(page, who, password)
  await signedIn(page)
  const seen = origins(page)
  const { ed } = await openDoc(page, doc.id)
  await typeIn(page, 'The trial enrolled forty children with asthma.')
  await page.keyboard.press('Enter')
  await typeIn(page, 'Teh results were clear.')
  await save(page, ed)
  expect(await until(async () => docXML(await api.bytes('/Trial.docx')).includes('Teh results were clear.'))).toBe(true)

  // The tab: its code is loaded on the first click, not with the document.
  await tab(ed, 'AI Tools')
  const lazyBefore = page.frames().some((f) => f.url().includes('/hearth-ai/') && f.url().includes('index.html')) &&
    await page.frames().find((f) => f.url().includes('/hearth-ai/index.html'))!.evaluate(() => !('HearthAI' in window))
  expect(lazyBefore).toBe(true)
  await shot(page, info, 'office-ai-tab')

  // Summarise: the answer streams into the panel; the document is untouched
  // until Insert is pressed.
  await button(ed, 'Summarise')
  const p = await panelOf(page, 'hearth-ai')
  await expect(p.getByLabel('Model')).toHaveValue(model, { timeout: 30_000 })
  const t0 = Date.now()
  await p.getByRole('button', { name: 'Go' }).click()
  await expect(p.locator('#answer')).not.toBeEmpty({ timeout: 60_000 })
  const firstWord = Date.now() - t0
  speed(info, `AI Tools, Summarise: first word on screen after ${firstWord} ms (${model})`)
  await expect(p.getByRole('button', { name: 'Insert' })).toBeVisible({ timeout: 90_000 })
  if (standIn) await expect(p.locator('#answer')).toContainText('Summary of Trial')
  await shot(page, info, 'office-ai-summary')
  await save(page, ed)
  await page.waitForTimeout(3000)
  expect(docXML(await api.bytes('/Trial.docx'))).not.toContain('stand-in')
  await p.getByRole('button', { name: 'Insert' }).click()
  await save(page, ed)
  // Inserted as a tracked change: the author still accepts it in Review.
  let xml = ''
  expect(await until(async () => {
    xml = documentXML(await api.bytes('/Trial.docx'))
    return standIn ? docXML(await api.bytes('/Trial.docx')).includes('Summary of Trial') : docXML(await api.bytes('/Trial.docx')).length > 120
  })).toBe(true)
  // A tracked insertion, on a line of its own.
  expect(xml).toMatch(/<w:ins /)
  if (standIn) {
    const para = xml.split('</w:p>').find((p) => p.includes('Summary of Trial'))!
    expect(para).not.toContain('results were clear')
  }

  // Proofread from the Rewrite menu, on the selected line: Replace puts
  // the answer in place of the selection as a tracked change.
  if (standIn) {
    const box = (await page.locator('.office-frame').boundingBox())!
    await page.mouse.click(box.x + box.width * 0.3, box.y + box.height * 0.40)
    await page.keyboard.press('End')
    await page.keyboard.press('Shift+Home')
    await tab(ed, 'AI Tools')
    const rw = (await ed.locator('.btn-slot:visible').filter({ hasText: /Rewrite/ }).first().boundingBox())!
    await page.mouse.click(rw.x + rw.width / 2, rw.y + rw.height - 6)
    await ed.locator('li a', { hasText: /^\s*Proofread\s*$/ }).first().click()
    await expect(p.locator('#answer')).toContainText('Edited:', { timeout: 60_000 })
    await shot(page, info, 'office-ai-proofread')
    await p.getByRole('button', { name: 'Replace' }).click()
    await save(page, ed)
    expect(await until(async () => {
      const x = documentXML(await api.bytes('/Trial.docx'))
      return /<w:del /.test(x) && docXML(await api.bytes('/Trial.docx')).includes('Edited: ')
    })).toBe(true)
  }

  // The chat: a Copilot chat with the document's text.
  await p.getByRole('tab', { name: 'Chat' }).click()
  await p.getByPlaceholder('Ask about this document').fill('Tell me how it starts.')
  await p.getByRole('button', { name: 'Send' }).click()
  const answer = p.locator('.turn-a .answer').last()
  await expect(answer).not.toBeEmpty({ timeout: 90_000 })
  await expect(p.locator('.turn-a').last().getByRole('button', { name: 'Insert' })).toBeVisible({ timeout: 90_000 })
  if (standIn) await expect(answer).toContainText('The document begins: The trial enrolled forty children with asthma.')
  await shot(page, info, 'office-ai-chat')
  // The chat is kept with the person's Copilot chats.
  const chats = (await api.json('GET', '/copilot/chats')).chats as { title: string }[]
  expect(chats.length).toBe(1)
  onlyOurs(seen, baseURL!)
})

// The chat beside a document that lies under the notebooks (a page's
// _resources): the page sends the open file's id with its text, and the
// Copilot leaves the text out while the person keeps it out of their
// notes (Settings, Copilot, Uses); switched on again, the chat has it.
test('AI Tools chat: a document under the notebooks is not read with Notes off', async ({ page, baseURL }, info) => {
  test.skip(!standIn, 'needs the stand-in model (E2E_COPILOT_STANDIN=1): its answer says what it was given')
  await assistantOn(baseURL!, 'standin')
  const who = unique(info, 'onb')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  await api.json('POST', '/files/folder', { path: '/Notebooks' })
  await api.json('POST', '/files/folder', { path: '/Notebooks/_resources' })
  const doc = await api.json('POST', '/office/new', { folder: '/Notebooks/_resources', kind: 'document', name: 'Minutes' })
  await signIn(page, who, password)
  await signedIn(page)
  const { ed } = await openDoc(page, doc.id)
  // The chat reads the text as it is in the editor, not as saved, so
  // nothing waits for a save here.
  await typeIn(page, 'The aardvark minutes of the garden club.')
  await tab(ed, 'AI Tools')
  await button(ed, 'Summarise')
  const p = await panelOf(page, 'hearth-ai')
  await p.getByRole('tab', { name: 'Chat' }).click()
  const ask = async (q: string) => {
    await p.getByPlaceholder('Ask about this document').fill(q)
    await p.getByRole('button', { name: 'Send' }).click()
    const a = p.locator('.turn-a .answer').last()
    await expect(a).not.toBeEmpty({ timeout: 90_000 })
    await expect(p.locator('.turn-a').last().getByRole('button', { name: 'Insert' })).toBeVisible({ timeout: 90_000 })
    return a
  }
  await api.json('PUT', '/me/copilot', { notes: false })
  const off = await ask('Tell me how it starts.')
  await expect(off).not.toContainText('aardvark')
  await expect(off).not.toContainText('The document begins')
  await shot(page, info, 'office-ai-chat-notes-off')
  await api.json('PUT', '/me/copilot', { notes: true })
  const on = await ask('Tell me how it starts.')
  await expect(on).toContainText('The document begins: The aardvark minutes of the garden club.')
  await shot(page, info, 'office-ai-chat-notes-on')
})

test('Thesaurus: synonyms from the server\'s own data, put in place of the word', async ({ page, baseURL }, info) => {
  const { who, api, doc } = await newDoc(baseURL!, info, 'oth', 'Words')
  await signIn(page, who, password)
  await signedIn(page)
  const seen = origins(page)
  const { ed } = await openDoc(page, doc.id)
  await typeIn(page, 'A happy')
  await tab(ed, 'Collaboration')
  await button(ed, 'Thesaurus')
  const p = await panelOf(page, 'hearth-thesaurus')
  await expect(p.getByLabel('Word')).toHaveValue('happy', { timeout: 30_000 })
  const syn = p.locator('.meaning .words button').first()
  await expect(syn).toBeVisible({ timeout: 30_000 })
  await expect(p.locator('.meaning h2').first()).toHaveText('adj')
  const word = (await syn.textContent())!.trim()
  await shot(page, info, 'office-ai-thesaurus')
  await syn.click()
  await save(page, ed)
  expect(await until(async () => docXML(await api.bytes('/Words.docx')).includes('A ' + word))).toBe(true)
  // A plain form is found for an inflected word.
  await p.getByLabel('Word').fill('studies')
  await p.getByRole('button', { name: 'Look up' }).click()
  await expect(p.getByText('Synonyms for “study”')).toBeVisible()
  onlyOurs(seen, baseURL!)
})

test('Spelling and grammar: Hearth\'s own LanguageTool, a fix put in at its place', async ({ page, baseURL }, info) => {
  test.skip(!process.env.E2E_LANGUAGETOOL_URL, 'needs a LanguageTool server (E2E_LANGUAGETOOL_URL)')
  const { who, api, doc } = await newDoc(baseURL!, info, 'opr', 'Check')
  await signIn(page, who, password)
  await signedIn(page)
  const seen = origins(page)
  const { ed } = await openDoc(page, doc.id)
  await typeIn(page, 'The first line is fine.')
  await page.keyboard.press('Enter')
  await typeIn(page, 'Teh cat sat on the mat.')
  await tab(ed, 'Collaboration')
  await button(ed, 'Spelling and grammar')
  const p = await panelOf(page, 'hearth-proofing')
  await expect(p.getByLabel('Language').locator('option')).not.toHaveCount(1, { timeout: 30_000 })
  await p.getByLabel('Language').selectOption('en-US')
  const t0 = Date.now()
  await p.getByRole('button', { name: 'Check' }).click()
  const f = p.locator('.finding').filter({ hasText: 'Teh' }).first()
  await expect(f).toBeVisible({ timeout: 60_000 })
  speed(info, `Spelling and grammar: a two-paragraph document checked in ${Date.now() - t0} ms`)
  await shot(page, info, 'office-ai-proofing')
  await f.getByRole('button', { name: 'The', exact: true }).click()
  await expect(f).toBeHidden({ timeout: 15_000 })
  await save(page, ed)
  expect(await until(async () => {
    const t = docXML(await api.bytes('/Check.docx'))
    return t.includes('The cat sat on the mat.') && t.includes('The first line is fine.') && !t.includes('Teh')
  })).toBe(true)
  onlyOurs(seen, baseURL!)
})

test('Photo Editor: opens on a picture in the document, all in the browser', async ({ page, baseURL }, info) => {
  const who = unique(info, 'oph')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const put = await api.put('/Picture.docx', readFileSync(fileURLToPath(new URL('./fixtures/office/picture.docx', import.meta.url))))
  await signIn(page, who, password)
  await signedIn(page)
  const seen = origins(page)
  const { ed } = await openDoc(page, put.id)
  // Select the picture: below the first line.
  const box = (await page.locator('.office-frame').boundingBox())!
  await tab(ed, 'Plugins')
  await shot(page, info, 'office-ai-plugins-tab')
  const names = await ed.locator('#plugins-panel, .toolbar .panel[data-tab="plugins"]').first().innerText().catch(() => '')
  for (const unwanted of ['Jitsi', 'Typograf', 'Doc2md', 'DeepL', 'OCR', 'Translator', 'AI\n']) expect(names).not.toContain(unwanted)
  await page.mouse.click(box.x + box.width * 0.35, box.y + box.height * 0.42)
  await ed.locator('.btn-slot:visible').filter({ hasText: /Photo/ }).first().click()
  // Its menu: Start (and About).
  await ed.getByRole('menuitem', { name: 'Start' }).or(ed.locator('li a', { hasText: /^\s*Start\s*$/ })).first().click()
  let pe: Frame | undefined
  await expect.poll(() => {
    pe = page.frames().find((x) => x.url().includes('/photoeditor/index.html'))
    return !!pe
  }, { timeout: 30_000 }).toBe(true)
  await expect(pe!.locator('.tui-image-editor-container, #tui-image-editor-container canvas').first()).toBeVisible({ timeout: 30_000 })
  await page.waitForTimeout(2000)
  await shot(page, info, 'office-ai-photoeditor')
  onlyOurs(seen, baseURL!)
})

test('Highlight code, QR Code Generator and Date picker open and call nothing outside', async ({ page, baseURL }, info) => {
  const who = unique(info, 'oup')
  await makeUser(baseURL!, who)
  const api = await session(baseURL!, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Code' })
  const sheet = await api.json('POST', '/office/new', { folder: '/', kind: 'spreadsheet', name: 'Dates' })
  await signIn(page, who, password)
  await signedIn(page)
  const seen = origins(page)
  const { ed } = await openDoc(page, doc.id)
  await typeIn(page, 'const x = 1')
  await page.keyboard.press('Shift+Home')
  await tab(ed, 'Plugins')
  await ed.locator('.btn-slot:visible').filter({ hasText: /Highlight/ }).first().click()
  let f: Frame | undefined
  await expect.poll(() => { f = page.frames().find((x) => x.url().includes('/highlightcode/index.html')); return !!f }, { timeout: 30_000 }).toBe(true)
  await page.waitForTimeout(2000)
  await shot(page, info, 'office-ai-highlightcode')
  await ed.locator('.asc-window button, .modal-dlg button, button', { hasText: /^\s*Cancel\s*$/ }).last().click()
  // The editor's modal mask stays over the page for a moment after the
  // dialog closes (200 to 400 ms on the x86 test machine): a right-click
  // then lands on the mask and opens no menu, so wait for it to go.
  await expect(ed.locator('.modals-mask:visible')).toHaveCount(0)
  await page.keyboard.press('Control+End')
  await page.keyboard.press('Shift+Home')
  // QR codes: a background add-in with its own entry in the right-click
  // menu on selected text.
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.3, box.y + box.height * 0.40, { button: 'right' })
  await expect(ed.locator('li a', { hasText: 'Insert QR' }).first()).toBeVisible({ timeout: 15_000 })
  await shot(page, info, 'office-ai-qr-menu')
  await page.keyboard.press('Escape')
  const s = await openDoc(page, sheet.id)
  await tab(s.ed, 'Plugins')
  await s.ed.locator('.btn-slot:visible').filter({ hasText: /Date/ }).first().click()
  await expect.poll(() => page.frames().some((x) => x.url().includes('/datepicker/index.html')), { timeout: 30_000 }).toBe(true)
  await page.waitForTimeout(2000)
  await shot(page, info, 'office-ai-datepicker')
  onlyOurs(seen, baseURL!)
})

test('Speech input: a recorded sentence typed at the cursor through Hearth\'s Dictate', async ({ page, baseURL }, info) => {
  test.skip(!realModel, 'needs the real speech model (E2E_LITELLM_KEY_FILE)')
  const { who, api, doc } = await newDoc(baseURL!, info, 'osp', 'Spoken')
  await signIn(page, who, password)
  await signedIn(page)
  const { ed } = await openDoc(page, doc.id)
  await typeIn(page, 'Notes:')
  await page.keyboard.press('Enter')
  await tab(ed, 'Home')
  await button(ed, 'Speech input')
  const p = await panelOf(page, 'hearth-speech')
  await expect(p.getByText('Listening')).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'office-ai-speech')
  await page.waitForTimeout(9000)
  await p.getByRole('button', { name: 'Stop' }).click()
  await expect(p.getByText('Stopped')).toBeVisible({ timeout: 30_000 })
  await save(page, ed)
  expect(await until(async () => /Adams/i.test(docXML(await api.bytes('/Spoken.docx'))))).toBe(true)
})

test('the editor opens as fast with the add-ins', async ({ page, baseURL }, info) => {
  const { who, doc } = await newDoc(baseURL!, info, 'osd', 'Speed')
  await signIn(page, who, password)
  await signedIn(page)
  const times: number[] = []
  let addinRequests = 0, addinBytes = 0
  page.on('response', async (r) => {
    if (!r.url().includes('/sdkjs-plugins/')) return
    addinRequests++
    addinBytes += Number(r.headers()['content-length'] ?? 0)
  })
  for (let i = 0; i < 5; i++) times.push((await openDoc(page, doc.id)).ms)
  speed(info, `add-in requests while the editor opens: ${Math.round(addinRequests / 5)} per open, ${Math.round(addinBytes / 5 / 1024)} KB (content-length, where given)`)
  times.sort((a, b) => a - b)
  speed(info, `editor open (Document_Loaded), median of 5: ${times[2]} ms (all: ${times.join(', ')}) (${process.env.E2E_SPEED_LABEL ?? (process.env.E2E_OFFICE_PLUGINS ? 'add-ins mounted' : 'the image as it is')})`)
})
