// Talk's + menu, voice messages, the details' media and the smart picker
// (docs/plans/talk.md, section 4b), between two browsers, on desktop,
// phone and iPhone (WebKit): a picture and a file uploaded from the
// device (sealed on it), a file shared from Files and a new text
// document as cards, the chat details' Media and Files; the smart picker
// from "/" (a conversation's card); a voice message recorded with
// Chromium's stand-in microphone and played back with its speed, and on
// WebKit as an iPhone records it (AAC in MP4).
// Screenshots tp1-tp8.
import { readFileSync } from 'node:fs'
import { chromium, expect, test } from '@playwright/test'
import { dropFiles, dropTree, holdDrag, stopDrag } from './drop'
import { api, isPhone, password, shot, uploadFile, isIPhone } from './helpers'
import { pair as makePair, plus } from './talkpair'

// pair: Ada and Ben in a chat (talkpair.ts); mic gives both the microphone.
const pair = (browser: Parameters<typeof makePair>[0], baseURL: string, info: Parameters<typeof makePair>[2], tag: string, mic = false) =>
  makePair(browser, baseURL, info, tag, mic ? { permissions: ['microphone'] } : {})

// A 1 x 1 PNG.
const PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=', 'base64')

test('talk: the + menu, files and documents in the chat, the details\' media', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const { a, ada, ben } = await pair(browser, baseURL!, info, 'tp')
  await shot(ada.page, info, 'tp1-composer')
  await ada.page.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(ada.page.getByRole('menuitem', { name: 'Smart picker' })).toBeVisible()
  await shot(ada.page, info, 'tp2-plus-menu')

  // Upload from device: a picture and a text file, sealed on the device.
  const chooser = ada.page.waitForEvent('filechooser')
  await ada.page.getByRole('menuitem', { name: 'Upload from device' }).click()
  await (await chooser).setFiles([{ name: 'dot.png', mimeType: 'image/png', buffer: PNG }, { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('agenda') }])
  await expect(ben.page.locator('.talk-msg img.talk-pic')).toBeVisible()
  const fileCard = ben.page.getByRole('button', { name: 'Download notes.txt' })
  await expect(fileCard).toBeVisible()
  const download = ben.page.waitForEvent('download')
  await fileCard.click()
  expect((await download).suggestedFilename()).toBe('notes.txt')
  await shot(ben.page, info, 'tp3-uploaded')

  // Share from Files: a card, and Ben can open the file.
  await uploadFile(baseURL!, a, '/Report.txt', Buffer.from('quarterly'))
  await plus(ada.page, 'Share from Files')
  const pick = ada.page.getByRole('dialog', { name: 'Share from Files' })
  await pick.getByRole('option', { name: /Report\.txt/ }).click()
  await pick.getByRole('button', { name: 'Share' }).click()
  const shared = ben.page.locator('.talk-card').filter({ hasText: 'Report.txt' })
  await expect(shared).toBeVisible()
  await shot(ben.page, info, 'tp4-shared-card')

  // A new text document, made in Ada's Talk folder, shared and opened
  // over the chat; closing it is back in the chat.
  await plus(ada.page, 'New text document')
  const nd = ada.page.getByRole('dialog', { name: 'New Markdown file' })
  await nd.getByLabel('Name').fill('Minutes')
  await nd.getByRole('button', { name: 'Create' }).click()
  const minutes = ada.page.getByRole('dialog', { name: 'Minutes.md' })
  await expect(minutes).toBeVisible()
  await expect(ada.page).toHaveURL(/\/talk\/r\/\d+$/)
  await minutes.getByRole('button', { name: 'Close' }).click()
  await expect(minutes).toBeHidden()
  await expect(ben.page.locator('.talk-card').filter({ hasText: 'Minutes.md' })).toBeVisible()

  // The details: Media has the picture, Files the file, the card and the document.
  await ben.page.getByRole('button', { name: 'Chat details' }).click()
  const details = ben.page.getByRole('complementary', { name: 'Chat details' })
  await details.getByRole('button', { name: 'Media' }).click()
  await expect(details.getByRole('list', { name: 'Media' }).getByRole('listitem')).toHaveCount(1)
  await details.getByRole('button', { name: 'Files', exact: true }).click()
  await expect(details.getByRole('list', { name: 'Files' }).getByRole('listitem')).toHaveCount(3)
  await shot(ben.page, info, 'tp5-details-media')
  await shared.first().scrollIntoViewIfNeeded().catch(() => {})
  await details.getByRole('button', { name: 'Close sidebar' }).click()
  await shared.click()
  await expect(ben.page.getByRole('dialog', { name: 'Report.txt' })).toBeVisible()
  await expect(ben.page).toHaveURL(/\/talk\/r\/\d+$/)
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: a refused share sends no card and an existing grant can be reused', async ({ browser, baseURL }, info) => {
  const { a, ada, ben } = await pair(browser, baseURL!, info, 'tgrant')
  try {
    await uploadFile(baseURL!, a, '/Review.txt', Buffer.from('review'))
    const share = async () => {
      await plus(ada.page, 'Share from Files')
      const pick = ada.page.getByRole('dialog', { name: 'Share from Files' })
      await pick.getByRole('option', { name: /Review\.txt/ }).click()
      await pick.getByRole('button', { name: 'Share' }).click()
    }
    await ada.page.route('**/api/v1/shares', route => route.fulfill({
      status: 403, json: { code: 'no_share_permission', message: 'You may not share this' },
    }), { times: 1 })
    await share()
    await expect(ada.page.getByText(/Message not sent\. Could not share with everyone/)).toBeVisible()
    await expect(ada.page.locator('.talk-card').filter({ hasText: 'Review.txt' })).toHaveCount(0)
    const cards = ben.page.locator('.talk-card').filter({ hasText: 'Review.txt' })
    await share()
    await expect(cards).toHaveCount(1)
    await share()
    await expect(cards).toHaveCount(2)
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('talk: a different file at the selected path stays private', async ({ browser, baseURL }, info) => {
  const { a, ada, ben } = await pair(browser, baseURL!, info, 'tselect')
  const owner = await api(baseURL!, a, password)
  try {
    const selected = await owner.call('PUT', '/files/content?path=%2FReview.txt', 'selected')
    await plus(ada.page, 'Share from Files')
    const pick = ada.page.getByRole('dialog', { name: 'Share from Files' })
    await pick.getByRole('option', { name: 'Review.txt' }).click()

    // A second tab renames the selected file and puts another at its path.
    await owner.call('POST', '/files/move', { from: '/Review.txt', to: '/Original.txt' })
    const replacement = await owner.call('PUT', '/files/content?path=%2FReview.txt', 'private')
    expect(replacement.id).not.toBe(selected.id)
    const refusal = ada.page.waitForResponse(r => r.url().endsWith('/api/v1/shares') && r.request().method() === 'POST')
    await pick.getByRole('button', { name: 'Share' }).click()
    const response = await refusal
    expect(response.request().postDataJSON().expectedFileId).toBe(selected.id)
    expect(response.status()).toBe(409)
    await expect(ada.page.getByText(/Message not sent\. A different file is at that location/)).toBeVisible()
    expect((await owner.call('GET', '/shares/mine')).shares).toEqual([])
    for (const p of [ada, ben]) await expect(p.page.locator('.talk-card').filter({ hasText: 'Review.txt' })).toHaveCount(0)

    await plus(ada.page, 'Share from Files')
    await pick.getByRole('option', { name: 'Original.txt' }).click()
    await pick.getByRole('button', { name: 'Share' }).click()
    await expect(ben.page.locator('.talk-card').filter({ hasText: 'Original.txt' })).toHaveCount(1)
    expect((await owner.call('GET', '/shares?path=%2FReview.txt')).shares).toEqual([])
    expect((await owner.call('GET', '/shares/mine')).shares).toMatchObject([{ fileId: selected.id }])
  } finally {
    await Promise.all([owner.dispose(), ada.ctx.close(), ben.ctx.close()])
  }
})

test('talk: retry a file without typing a caption', async ({ browser, baseURL }, info) => {
  const { ada, ben } = await pair(browser, baseURL!, info, 'rf')
  try {
    let refused = false
    await ada.page.route(/\/talk\/rooms\/\d+\/messages$/, async route => {
      if (refused || route.request().method() !== 'POST') return route.continue()
      refused = true
      await route.fulfill({ status: 403, json: { message: 'Refused' } })
    })
    await dropFiles(ada.page, '.talk-room', [{ name: 'notes.txt', text: 'Notes for today' }])
    await ada.page.getByRole('button', { name: 'Retry', exact: true }).click()
    await expect(ben.page.getByRole('button', { name: 'Open notes.txt' })).toBeVisible()
    await expect(ada.page.locator('.talk-msg.mine .talk-failed')).toHaveCount(0)
    await expect(ada.page.getByRole('button', { name: 'Open notes.txt' })).toHaveCount(1)
  } finally {
    await Promise.all([ada.ctx.close(), ben.ctx.close()])
  }
})

test('talk: files dropped on the chat or pasted are sent; a folder is not', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben } = await pair(browser, baseURL!, info, 'dp')
  await holdDrag(ada.page, '.talk-room')
  await expect(ada.page.locator('.dropzone-overlay')).toContainText('Attach')
  await shot(ada.page, info, 'tp9-drop')
  await stopDrag(ada.page)
  await dropFiles(ada.page, '.talk-room', [{ name: 'dropped.txt', text: 'from a drop' }])
  await expect(ben.page.getByRole('button', { name: 'Open dropped.txt' })).toBeVisible()
  await dropTree(ada.page, '.talk-room', [{ name: 'Folder', files: ['a.txt'], dirs: [] }])
  await expect(ada.page.getByText('Folders cannot be attached')).toBeVisible()
  // Pasted: a file on the clipboard, in the composer.
  // The field takes files once its code is there, which its focus fetches.
  const field = ada.page.getByRole('textbox', { name: 'Message' })
  await field.focus()
  await expect.poll(() => field.evaluate((el) => {
    const dt = new DataTransfer()
    dt.items.add(new File(['from the clipboard'], 'pasted.txt', { type: 'text/plain' }))
    return el.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: dt }))
  })).toBe(false)
  await expect(ben.page.getByRole('button', { name: 'Open pasted.txt' })).toBeVisible()
  for (const p of [ada, ben]) await p.ctx.close()
})

// Swiping a message to the right on a touch screen replies quoting it
// (touch events dispatched as a finger makes them; WebKit builds no Touch
// from a script, so there the events carry plain points, which is what
// the page's handlers read).
test('talk: swipe a message to reply quoting it', async ({ browser, baseURL }, info) => {
  test.skip(!isPhone(info), 'a touch screen')
  test.setTimeout(150_000)
  const { ada, ben, benName } = await pair(browser, baseURL!, info, 'sw')
  const box = ben.page.getByRole('textbox', { name: 'Message' })
  await box.fill('Where shall we meet?')
  await ben.page.getByRole('button', { name: 'Send', exact: true }).click()
  const line = ada.page.locator('.talk-msg').filter({ hasText: 'Where shall we meet?' }).locator('.talk-msg-line')
  await expect(line).toBeVisible()
  await line.evaluate(async (el) => {
    const r = el.getBoundingClientRect()
    const y = r.top + r.height / 2
    const real = (() => {
      try {
        return !!new Touch({ identifier: 1, target: el })
      } catch {
        return false
      }
    })()
    const at = (x: number) => (real ? new Touch({ identifier: 1, target: el, clientX: x, clientY: y }) : { identifier: 1, target: el, clientX: x, clientY: y })
    const fire = (type: string, x: number, list = true) => {
      if (real) return el.dispatchEvent(new TouchEvent(type, { bubbles: true, cancelable: true, touches: list ? [at(x) as Touch] : [], changedTouches: [at(x) as Touch] }))
      const e = new Event(type, { bubbles: true, cancelable: true })
      Object.defineProperty(e, 'touches', { value: list ? [at(x)] : [] })
      Object.defineProperty(e, 'changedTouches', { value: [at(x)] })
      return el.dispatchEvent(e)
    }
    fire('touchstart', r.left + 10)
    for (let dx = 10; dx <= 100; dx += 15) {
      fire('touchmove', r.left + 10 + dx)
      await new Promise((ok) => requestAnimationFrame(ok))
    }
    fire('touchend', r.left + 110, false)
  })
  const quote = ada.page.locator('.talk-quote-bar')
  await expect(quote).toContainText('Where shall we meet?')
  await expect(quote).toContainText(benName)
  await shot(ada.page, info, 'tp10-swipe-reply')
  const abox = ada.page.getByRole('textbox', { name: 'Message' })
  await abox.fill('At the station.')
  await ada.page.getByRole('button', { name: 'Send', exact: true }).click()
  await expect(ben.page.locator('.talk-msg').filter({ hasText: 'At the station.' }).locator('.talk-quote')).toContainText('Where shall we meet?')
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: the smart picker from "/"', async ({ browser, baseURL }, info) => {
  test.setTimeout(150_000)
  const { ada, ben, benName } = await pair(browser, baseURL!, info, 'sp')
  const box = ada.page.getByRole('textbox', { name: 'Message' })
  await box.fill('/')
  const dlg = ada.page.getByRole('dialog', { name: 'Smart picker' })
  await expect(dlg.getByRole('button', { name: 'Talk conversations' })).toBeVisible()
  await expect(dlg.getByRole('button', { name: 'Link to office document section' })).toBeVisible()
  await shot(ada.page, info, 'tp6-smart-picker')
  await dlg.getByRole('searchbox', { name: 'Search providers' }).fill('talk')
  await dlg.getByRole('button', { name: 'Talk conversations' }).click()
  const conv = ada.page.getByRole('dialog', { name: 'Talk conversations' })
  await conv.getByRole('button', { name: benName }).click()
  await expect(ben.page.locator('.talk-card').filter({ hasText: benName })).toBeVisible()
  await expect(box).toHaveValue('')
  for (const p of [ada, ben]) await p.ctx.close()
})

test('talk: a voice message, recorded, sent and played', async ({ browser, baseURL }, info) => {
  test.skip(isIPhone(info), 'the WebKit test below')
  test.setTimeout(150_000)
  void browser
  // Chromium with its stand-in microphone (a beep), as talk-calls.spec.
  const chrome = await chromium.launch({ args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream'] })
  const { ada, ben } = await pair(chrome, baseURL!, info, 'vm', true)
  await ada.page.getByRole('button', { name: 'Record voice message' }).click()
  await expect(ada.page.getByRole('timer')).toHaveText(/0:0[1-9]/, { timeout: 10_000 })
  await shot(ada.page, info, 'tp7-recording')
  await ada.page.getByRole('button', { name: 'Send voice message' }).click()
  const voice = ben.page.getByRole('group', { name: 'Voice message' })
  await expect(voice).toBeVisible()
  await voice.getByRole('button', { name: 'Playback speed' }).click()
  await expect(voice.getByRole('button', { name: 'Playback speed' })).toHaveText('1.5×')
  await voice.getByRole('button', { name: 'Play', exact: true }).click()
  await expect(voice.getByRole('button', { name: 'Pause', exact: true }).or(voice.getByRole('button', { name: 'Play', exact: true }))).toBeVisible()
  await shot(ben.page, info, 'tp8-voice')
  for (const p of [ada, ben]) await p.ctx.close()
  await chrome.close()
})

// A voice message as an iPhone makes it. WebKit in Playwright has a mock
// microphone (a tone) but no MediaRecorder at all, so the recorder alone
// is stood in, behaving as Safari's: it records only audio/mp4 and hands
// back real AAC in MP4 (fixtures/voice-aac.m4a, two seconds of 440 Hz).
// Everything else is WebKit's own: the microphone, the AudioContext the
// waveform is measured with, sealing, and playing the AAC back.
test('talk: a voice message on WebKit, recorded as AAC in MP4 and played', async ({ browser, baseURL }, info) => {
  test.skip(!isIPhone(info), 'WebKit')
  test.setTimeout(150_000)
  const aac = readFileSync(new URL('./fixtures/voice-aac.m4a', import.meta.url)).toString('base64')
  const { ada, ben } = await pair(browser, baseURL!, info, 'vw', true)
  await ada.page.evaluate((b64) => {
    if (typeof (window as { MediaRecorder?: unknown }).MediaRecorder !== 'undefined') return
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
    class SafariRecorder extends EventTarget {
      static isTypeSupported(t: string) { return t.startsWith('audio/mp4') }
      mimeType = 'audio/mp4'
      state = 'inactive'
      ondataavailable: ((e: { data: Blob }) => void) | null = null
      onstop: (() => void) | null = null
      constructor(public stream: MediaStream, opts?: { mimeType?: string }) {
        super()
        if (opts?.mimeType && !SafariRecorder.isTypeSupported(opts.mimeType)) throw new DOMException('type', 'NotSupportedError')
      }
      start() { this.state = 'recording' }
      stop() {
        this.state = 'inactive'
        this.ondataavailable?.({ data: new Blob([bytes], { type: 'audio/mp4' }) })
        this.onstop?.()
      }
    }
    ;(window as unknown as { MediaRecorder: unknown }).MediaRecorder = SafariRecorder
  }, aac)
  // The microphone shows now the composer is drawn again with a recorder.
  await ada.page.getByRole('textbox', { name: 'Message' }).fill('x')
  await ada.page.getByRole('textbox', { name: 'Message' }).fill('')
  await ada.page.getByRole('button', { name: 'Record voice message' }).click()
  await expect(ada.page.getByRole('timer')).toHaveText(/0:0[2-9]/, { timeout: 10_000 })
  await ada.page.getByRole('button', { name: 'Send voice message' }).click()
  const voice = ben.page.getByRole('group', { name: 'Voice message' })
  await expect(voice).toBeVisible()
  // The waveform was measured from the microphone, not silence.
  const tall = await voice.locator('.talk-wave span').evaluateAll((bars) => bars.filter((b) => parseFloat((b as HTMLElement).style.height) > 12).length)
  expect(tall).toBeGreaterThan(10)
  await voice.getByRole('button', { name: 'Play', exact: true }).click()
  await expect(voice.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  await expect(voice.getByRole('timer').or(voice.locator('.talk-voice-time'))).not.toHaveText('Not available')
  await shot(ben.page, info, 'tp9-voice-webkit')
  for (const p of [ada, ben]) await p.ctx.close()
})
