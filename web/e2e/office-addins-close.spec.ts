// Closing Hearth Office's add-in panels, against the real engine
// (scripts/office-engines.sh; the add-ins mounted from E2E_OFFICE_PLUGINS
// until an image carries them). Maintainer, 2026-11-30: Speech input "sort of
// freezes, can't close the speech plugin with x". The panel's ✕ and
// Escape inside it close it at once in every state (idle, listening,
// waiting for words, after a refused microphone), the microphone's tracks
// end (the browser's mic indicator goes off), words still being
// recognised are dropped rather than typed after the close, and the
// document takes typing again. The other panels (AI Tools, Citations,
// Spelling and grammar, Thesaurus) close the same way; the Photo Editor
// (upstream's modal) closes with its ✕ and Cancel.
//
// The microphone: the browser's own (Chromium's and Firefox's fake
// device, WebKit's mock one) is asked for as Dictate asks, and the
// stream handed to Dictate is a tone that comes and goes, so pieces of
// "speech" are cut in every engine alike; stopping that track stops the
// browser's. Recognition (/api/v1/dictate/transcribe) is held back or
// answered by the test, so no model is needed.
//
// Desktop in Chromium, Firefox and WebKit (the toolbar tabs are the
// desktop editors'); the phone editor has no add-in buttons, which the
// last test checks. Screenshots office-close-*.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Frame, type LaunchOptions, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { dismiss, docText, editor, loaded, session, until } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engines (scripts/office-engines.sh up)')
test.setTimeout(240_000)

// Speech input and the AI Tools are offered only while Hearth reaches a
// model gateway: the stand-in (E2E_COPILOT_STANDIN=1) or the real one.
const gateway = !!process.env.E2E_COPILOT_STANDIN || !!process.env.E2E_LITELLM_KEY_FILE

// The microphone may be used without a prompt, in each engine its own way.
type Use<T> = (v: T) => Promise<void>
test.use({
  permissions: [async ({ browserName }: { browserName: string }, use: Use<string[]>) => use(browserName === 'firefox' ? [] : ['microphone']), { scope: 'test' }],
  launchOptions: [async ({ browserName }: { browserName: string }, use: Use<LaunchOptions>) => use(
    browserName === 'chromium' ? { args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required'] }
    : browserName === 'firefox' ? { firefoxUserPrefs: { 'media.navigator.streams.fake': true, 'media.navigator.permission.disabled': true, 'media.autoplay.default': 0 } }
    : {}), { scope: 'worker' }],
} as never)

// The page's microphone, seen from the test: every track the browser
// gave Dictate, a switch to refuse it, and the tone Dictate hears.
declare global {
  interface Window { __mic: { tracks: MediaStreamTrack[]; refuse: boolean; calls: number } }
}

// microphone wraps getUserMedia on Hearth's own page (the top frame: the
// microphone is Hearth's, never the editor's).
function microphone() {
  if (window.top !== window || !window.MediaDevices) return
  // On the prototype: WebKit's navigator.mediaDevices takes no own
  // property for it.
  const realFn = MediaDevices.prototype.getUserMedia
  const real = (c?: MediaStreamConstraints) => realFn.call(navigator.mediaDevices, c)
  window.__mic = { tracks: [], refuse: false, calls: 0 }
  // The browser's tracks behind each track handed to Dictate, by its id
  // (an engine may hand out another wrapper object for the same track).
  const behind = new Map<string, MediaStream>()
  const stopFn = MediaStreamTrack.prototype.stop
  MediaStreamTrack.prototype.stop = function (this: MediaStreamTrack) {
    stopFn.call(this)
    // Stopping what Dictate holds stops the browser's microphone.
    behind.get(this.id)?.getTracks().forEach((t) => stopFn.call(t))
  }
  MediaDevices.prototype.getUserMedia = async (c?: MediaStreamConstraints) => {
    window.__mic.calls++
    if (window.__mic.refuse) throw new DOMException('Permission denied', 'NotAllowedError')
    // Made before the wait, while the press still counts for audio.
    const ctx = new AudioContext()
    const stream = await real(c)
    window.__mic.tracks.push(...stream.getTracks())
    // 1.5 s of tone after 0.8 s of quiet, for two minutes: loud against
    // a silent room, so Dictate's segmenter cuts a piece each time.
    const osc = ctx.createOscillator()
    const gain = ctx.createGain()
    gain.gain.value = 0
    for (let t = 0; t < 120; t += 2.3) {
      gain.gain.setValueAtTime(0, ctx.currentTime + t)
      gain.gain.setValueAtTime(0.3, ctx.currentTime + t + 0.8)
    }
    const dest = ctx.createMediaStreamDestination()
    osc.connect(gain).connect(dest)
    osc.start()
    void ctx.resume()
    const voice = dest.stream.getAudioTracks()[0]
    behind.set(voice.id, stream)
    return new MediaStream([voice])
  }
}

// liveTracks is how many of the browser's microphone tracks are still on.
const liveTracks = (page: Page) => page.evaluate(() => window.__mic.tracks.filter((t) => t.readyState === 'live').length)

// assistantOn turns on the editor's AI Tools with the gateway's model.
async function assistantOn(baseURL: string) {
  const admin = await session(baseURL, 'admin', adminPassword())
  await admin.json('POST', '/auth/confirm', { password: adminPassword() })
  await admin.json('PUT', '/admin/copilot', { enabled: true, office: true, model: process.env.E2E_COPILOT_MODEL || 'standin' })
}

async function newDoc(baseURL: string, info: TestInfo, prefix: string, name: string) {
  const who = unique(info, prefix)
  await makeUser(baseURL, who)
  const api = await session(baseURL, who)
  const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name })
  return { who, api, doc }
}

async function openDoc(page: Page, id: number) {
  await page.goto('/office/' + id)
  await loaded(page)
  const ed = await editor(page)
  await dismiss(page)
  return ed
}

async function tab(ed: Frame, name: string) {
  const t = ed.locator('.ribtab', { hasText: new RegExp('^\\s*' + name + '\\s*$') })
  await expect(t).toBeVisible({ timeout: 30_000 })
  await t.click()
}

// toolbarButton is a toolbar button by its caption (a big button's
// caption may be split over two lines).
function toolbarButton(ed: Frame, name: string) {
  const words = new RegExp('^\\s*' + name.split(' ').join('\\s*') + '\\s*$')
  return ed.locator('.btn-slot:visible').filter({ hasText: words }).first()
}

// panelFrame is an add-in's panel page, while it is open.
const panelFrame = (page: Page, plugin: string) => page.frames().find((x) => x.url().includes('/' + plugin + '/panel.html'))

async function panelOf(page: Page, plugin: string): Promise<Frame> {
  await expect.poll(() => !!panelFrame(page, plugin), { timeout: 30_000 }).toBe(true)
  return panelFrame(page, plugin)!
}

// panelBox is the editor's box around an add-in's panel (its header holds
// the ✕).
const panelBox = (ed: Frame, plugin: string) => ed.locator('.plugin-panel').filter({ has: ed.locator(`iframe[src*="/${plugin}/panel.html"]`) })

// closeX presses the panel's ✕.
async function closeX(ed: Frame, plugin: string) {
  await panelBox(ed, plugin).locator('.plugin-close button, .plugin-close').first().click()
}

// gone checks the panel is closed at once: its page and its box are no
// longer there within two seconds of the press.
async function gone(page: Page, ed: Frame, plugin: string) {
  await expect.poll(() => !!panelFrame(page, plugin), { timeout: 2_000 }).toBe(false)
  await expect(panelBox(ed, plugin)).toHaveCount(0, { timeout: 2_000 })
}

// escapeIn clicks the panel's blank space and presses Escape, as a person
// whose keyboard is in the panel. (Firefox kept the keyboard with the
// editor after such a click until the panel's body took focus.)
async function escapeIn(p: Frame) {
  await p.locator('body').click({ position: { x: 5, y: 5 } })
  await p.locator('body').press('Escape')
}

// typeInDoc clicks into the page and types at the document's end.
async function typeInDoc(page: Page, text: string) {
  const box = (await page.locator('.office-frame').boundingBox())!
  await page.mouse.click(box.x + box.width * 0.4, box.y + box.height * 0.45)
  await page.keyboard.press('Control+End')
  await page.keyboard.type(text, { delay: 15 })
}

// save presses Ctrl+S once the editor is not sending changes.
async function save(page: Page, ed: Frame) {
  await expect(ed.getByText('All changes saved')).toBeVisible({ timeout: 30_000 }).catch(() => {})
  await page.waitForTimeout(1000)
  await page.keyboard.press('Control+s')
}

function docXML(b: Buffer): string {
  try {
    return docText(b)
  } catch {
    return ''
  }
}

test.describe('desktop', () => {
  test.skip(({ isMobile }) => isMobile, 'the toolbar tabs are the desktop editors\'')

  test('Speech input closes at once with ✕ and Escape, idle, listening, waiting for words and refused', async ({ page, baseURL, browserName }, info) => {
    test.skip(!gateway, 'Speech input needs a model gateway (E2E_COPILOT_STANDIN=1)')
    await page.addInitScript(microphone)
    // Recognition: held back until the test lets it answer, so a close
    // while words are pending can be tried; every piece answers LATE.
    const held: Array<() => Promise<void>> = []
    let asked = 0
    await page.route('**/api/v1/dictate/transcribe', async (route) => {
      asked++
      await new Promise<void>((resolve) => held.push(async () => {
        await route.fulfill({ json: { text: 'LATE' } }).catch(() => {})
        resolve()
      }))
    })
    const { who, api, doc } = await newDoc(baseURL!, info, 'ocl', 'Spoken')
    await signIn(page, who, password)
    await signedIn(page)
    const ed = await openDoc(page, doc.id)
    await typeInDoc(page, 'Start.')
    await tab(ed, 'Home')
    const speech = toolbarButton(ed, 'Speech input')

    // Headless Firefox on a server has no sound device, so its audio
    // never starts: there the close is tried while Dictate is starting,
    // and the start ends in a message instead of waiting for ever.
    if (browserName === 'firefox') {
      await speech.click()
      let p = await panelOf(page, 'hearth-speech')
      await expect(p.getByText('Starting the microphone')).toBeVisible({ timeout: 30_000 })
      await expect.poll(() => liveTracks(page)).toBeGreaterThan(0)
      await closeX(ed, 'hearth-speech')
      await gone(page, ed, 'hearth-speech')
      await expect.poll(() => liveTracks(page), { timeout: 2_000 }).toBe(0)
      await speech.click()
      p = await panelOf(page, 'hearth-speech')
      await expect(p.getByText(/did not start recording/)).toBeVisible({ timeout: 15_000 })
      expect(await liveTracks(page)).toBe(0)
      await shot(page, info, 'office-close-speech-no-audio')
      await escapeIn(p)
      await gone(page, ed, 'hearth-speech')
      await page.evaluate(() => { window.__mic.refuse = true })
      await speech.click()
      p = await panelOf(page, 'hearth-speech')
      await expect(p.getByText(/Microphone access was refused/)).toBeVisible({ timeout: 30_000 })
      await closeX(ed, 'hearth-speech')
      await gone(page, ed, 'hearth-speech')
      await typeInDoc(page, ' Typed after closing.')
      await save(page, ed)
      expect(await until(async () => docXML(await api.bytes('/Spoken.docx')).includes('Typed after closing.'))).toBe(true)
      return
    }

    // 1. Listening, closed with ✕: the panel goes, the microphone stops.
    await speech.click()
    let p = await panelOf(page, 'hearth-speech')
    await expect(p.getByText('Listening')).toBeVisible({ timeout: 30_000 })
    await expect.poll(() => liveTracks(page)).toBeGreaterThan(0)
    await shot(page, info, 'office-close-speech-listening')
    await closeX(ed, 'hearth-speech')
    await gone(page, ed, 'hearth-speech')
    await expect.poll(() => liveTracks(page), { timeout: 2_000 }).toBe(0)
    await expect(toolbarButton(ed, 'Speech input')).toBeVisible({ timeout: 5_000 })

    // 2. Opened again, while words are pending (Stop pressed, the last
    // piece still being recognised), closed with ✕: closed at once, and
    // the words that come back later are not typed.
    await speech.click()
    p = await panelOf(page, 'hearth-speech')
    await expect(p.getByText('Listening')).toBeVisible({ timeout: 30_000 })
    await expect.poll(() => asked, { timeout: 30_000 }).toBeGreaterThan(0)
    // A piece is being heard or waits for its words (the grey mark), so
    // Stop has words to wait for.
    await expect(p.locator('#interim')).toContainText('…', { timeout: 30_000 })
    await p.getByRole('button', { name: 'Stop' }).click()
    await expect(p.getByText('Finishing')).toBeVisible({ timeout: 5_000 })
    await expect.poll(() => liveTracks(page), { timeout: 2_000 }).toBe(0)
    await closeX(ed, 'hearth-speech')
    await gone(page, ed, 'hearth-speech')
    for (const answer of held.splice(0)) await answer()

    // 3. Idle (refused before it could listen), closed with Escape in the
    // panel.
    await page.evaluate(() => { window.__mic.refuse = true })
    await speech.click()
    p = await panelOf(page, 'hearth-speech')
    await expect(p.getByText(/Microphone access was refused/)).toBeVisible({ timeout: 30_000 })
    await shot(page, info, 'office-close-speech-refused')
    await escapeIn(p)
    await gone(page, ed, 'hearth-speech')
    await page.evaluate(() => { window.__mic.refuse = false })

    // 4. Listening, closed with Escape.
    await speech.click()
    p = await panelOf(page, 'hearth-speech')
    await expect(p.getByText('Listening')).toBeVisible({ timeout: 30_000 })
    await escapeIn(p)
    await gone(page, ed, 'hearth-speech')
    await expect.poll(() => liveTracks(page), { timeout: 2_000 }).toBe(0)
    for (const answer of held.splice(0)) await answer()

    // The document takes typing, and nothing recognised after a close
    // was typed into it.
    await typeInDoc(page, ' Typed after closing.')
    await save(page, ed)
    expect(await until(async () => docXML(await api.bytes('/Spoken.docx')).includes('Typed after closing.'))).toBe(true)
    const text = docXML(await api.bytes('/Spoken.docx'))
    expect(text).not.toContain('LATE')
    expect(await liveTracks(page)).toBe(0)
    await shot(page, info, 'office-close-speech-after')
  })

  test('the other panels close with ✕ and Escape', async ({ page, baseURL }, info) => {
    if (gateway) await assistantOn(baseURL!)
    const { who, doc } = await newDoc(baseURL!, info, 'ocp', 'Panels')
    await signIn(page, who, password)
    await signedIn(page)
    const ed = await openDoc(page, doc.id)
    await typeInDoc(page, 'A plain sentence to look up.')
    // Each panel: opened from its tab's button, closed with ✕, opened
    // again and closed with Escape inside it.
    // The AI Tools need a model gateway, Spelling and grammar a
    // LanguageTool (E2E_LANGUAGETOOL_URL); without one, that panel is
    // left out and the run says so.
    const panels: Array<{ plugin: string; tab: string; button: string; needs?: string }> = [
      { plugin: 'hearth-ai', tab: 'AI Tools', button: 'Chat', needs: gateway ? '' : 'a model gateway' },
      { plugin: 'hearth-references', tab: 'Citations', button: 'Insert citation' },
      { plugin: 'hearth-proofing', tab: 'Collaboration', button: 'Spelling and grammar', needs: process.env.E2E_LANGUAGETOOL_URL ? '' : 'E2E_LANGUAGETOOL_URL' },
      { plugin: 'hearth-thesaurus', tab: 'Collaboration', button: 'Thesaurus' },
    ].filter((x) => {
      if (x.needs) info.annotations.push({ type: 'skipped panel', description: `${x.plugin}: needs ${x.needs}` })
      return !x.needs
    })
    for (const x of panels) {
      await tab(ed, x.tab)
      await toolbarButton(ed, x.button).click()
      await panelOf(page, x.plugin)
      await closeX(ed, x.plugin)
      await gone(page, ed, x.plugin)
      await toolbarButton(ed, x.button).click()
      const p = await panelOf(page, x.plugin)
      await expect(panelBox(ed, x.plugin)).toBeVisible()
      await escapeIn(p)
      await gone(page, ed, x.plugin)
    }
    await typeInDoc(page, ' Still typing.')
    await shot(page, info, 'office-close-panels-after')
  })

  test('the Photo Editor closes with its ✕ and with Cancel', async ({ page, baseURL }, info) => {
    const who = unique(info, 'ocf')
    await makeUser(baseURL!, who)
    const api = await session(baseURL!, who)
    const put = await api.put('/Picture.docx', readFileSync(fileURLToPath(new URL('./fixtures/office/picture.docx', import.meta.url))))
    await signIn(page, who, password)
    await signedIn(page)
    const ed = await openDoc(page, put.id)
    const box = (await page.locator('.office-frame').boundingBox())!
    const editorFrame = () => page.frames().find((x) => x.url().includes('/photoeditor/index.html'))
    // Upstream's, a modal window with its own buttons: its ✕ is the
    // window's header button. (Escape inside it is not handled by
    // upstream's plugin; its ✕ and Cancel are the ways out.)
    for (const how of ['x', 'Cancel'] as const) {
      await tab(ed, 'Plugins')
      await page.mouse.click(box.x + box.width * 0.35, box.y + box.height * 0.42)
      await ed.locator('.btn-slot:visible').filter({ hasText: /Photo/ }).first().click()
      await ed.getByRole('menuitem', { name: 'Start' }).or(ed.locator('li a', { hasText: /^\s*Start\s*$/ })).first().click()
      await expect.poll(() => !!editorFrame(), { timeout: 30_000 }).toBe(true)
      await expect(editorFrame()!.locator('#tui-image-editor-container canvas').first()).toBeVisible({ timeout: 30_000 })
      if (how === 'x') {
        await shot(page, info, 'office-close-photoeditor')
        await ed.locator('.asc-window:visible .tool.close, .asc-window:visible .header .close').first().click()
      } else {
        await ed.locator('.asc-window:visible button, .asc-window:visible .dlg-btn', { hasText: /^\s*Cancel\s*$/ }).first().click()
      }
      await expect.poll(() => !!editorFrame(), { timeout: 5_000 }).toBe(false)
    }
    await typeInDoc(page, ' After the picture.')
  })
})

test('the phone editor offers no add-in panel to be left open', async ({ page, baseURL, isMobile }, info) => {
  test.skip(!isMobile, 'the phone editor')
  const { who, doc } = await newDoc(baseURL!, info, 'ocm', 'Phone')
  await signIn(page, who, password)
  await signedIn(page)
  const ed = await openDoc(page, doc.id)
  await page.waitForTimeout(3000)
  await shot(page, info, 'office-close-phone')
  expect(await ed.getByText(/Speech input/).count()).toBe(0)
  expect(panelFrame(page, 'hearth-speech')).toBeUndefined()
})
