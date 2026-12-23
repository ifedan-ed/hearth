// Dictate, voice typing, with Chromium's fake microphone playing a
// recorded sentence (fixtures/dictate.wav: "Dear Doctor Adams comma the
// patient is stable full stop new paragraph Is the echo booked question
// mark") through the real LiteLLM. Needs E2E_LITELLM_KEY_FILE (the server
// then has a model proxy); without it the speech tests skip. The errors
// (microphone refused, a model failing) need no model.
//
// Each dictation's delay, from the end of speech to its final words, is
// read from the button (data-delay-ms) and printed. Screenshots d0-dx.
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type LaunchOptions, type Locator, type Page, type TestInfo } from '@playwright/test'
import { api, makeUser, openApp, password, shot, section, signIn, signedIn, unique, watchPolicy } from './helpers'
import { boxes, connect, openMail, putFile } from './mail'

const withModel = !!process.env.E2E_LITELLM_KEY_FILE

// The recording with an inaudible random hiss (one or two steps of the
// 16-bit samples), new for each browser: LiteLLM caches answers by the
// audio's bytes, and a cached answer would make the delays measured here
// look far shorter than real speech, which never repeats, gets.
// Only in the worker that runs the tests: the runner itself loads this
// file too, to list the tests, and launches no browser.
const fixture = fileURLToPath(new URL('fixtures/dictate.wav', import.meta.url))
const dir = process.env.TEST_WORKER_INDEX === undefined ? '' : mkdtempSync(join(tmpdir(), 'hearth-dictate-'))
const speech = dir ? join(dir, 'speech.wav') : fixture
if (dir) {
  const wav = readFileSync(fixture)
  for (let at = wav.indexOf('data') + 8; at + 1 < wav.length; at += 2) {
    const v = wav.readInt16LE(at) + Math.round((Math.random() - 0.5) * 4)
    wav.writeInt16LE(Math.max(-32768, Math.min(32767, v)), at)
  }
  writeFileSync(speech, wav)
}
test.afterAll(() => { if (dir) rmSync(dir, { recursive: true, force: true }) })

// The microphone without a prompt. Chromium's launch switches play the
// recording as the microphone; they are Chromium's own, and WebKit
// refuses to start with them ("browserType.launch: Target page, context
// or browser has been closed"), so only Chromium gets them. Playwright's
// WebKit has no way to play a file as the microphone: there the errors
// test feeds a tone as speech (spokenTone below), and the tests that need
// the words recognised run in Chromium only (spoken).
type Use<T> = (v: T) => Promise<void>
test.use({
  permissions: ['microphone'],
  launchOptions: [async ({ browserName }: { browserName: string }, use: Use<LaunchOptions>) => use(browserName === 'chromium'
    ? { args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', `--use-file-for-fake-audio-capture=${speech}`] }
    : {}), { scope: 'worker' }],
} as never)

// spoken skips a test that needs the recorded sentence heard: only
// Chromium can play a file as the microphone (WebKit and Firefox have no
// such switch in Playwright), and the words need the real model.
function spoken(browserName: string) {
  test.skip(!withModel, 'E2E_LITELLM_KEY_FILE not set')
  test.skip(browserName !== 'chromium', 'only Chromium can play a recording as the microphone (--use-file-for-fake-audio-capture)')
}

/** dictate starts the microphone with the button, waits for grey words
 * (screenshot `greyShot`), then for `final` (the whole sentence in), stops,
 * and returns the delay the button measured. */
async function dictate(page: Page, info: TestInfo, mic: Locator, greyShot: string, final: () => Promise<void>) {
  await mic.click()
  await expect(mic).toHaveAttribute('data-state', 'listening')
  // Grey words: something heard, not yet final (more than the "…" mark).
  const grey = page.locator('.dictate-interim').filter({ hasText: /\w{3}/ })
  await expect(grey.first()).toBeVisible({ timeout: 15_000 })
  await shot(page, info, greyShot)
  // The whole sentence is final once the question mark is in.
  await expect(mic).toHaveAttribute('data-delay-ms', /\d+/, { timeout: 20_000 })
  await final()
  // The delay of the piece that ended the sentence (stopping may send one
  // more, cut short).
  const ms = Number(await mic.getAttribute('data-delay-ms'))
  await mic.click()
  await expect(mic).toHaveAttribute('data-state', 'idle')
  await expect(page.locator('.dictate-interim')).toHaveCount(0)
  info.annotations.push({ type: 'dictate-delay-ms', description: String(ms) })
  console.log(`[${info.project.name}] ${greyShot}: end of speech to final text ${ms} ms`)
  return ms
}

test('dictate into a new mail: grey words, then final text with the commands applied', async ({ page, baseURL, browserName }, info) => {
  spoken(browserName)
  const [one] = boxes()
  const policy = watchPolicy(page)
  const who = unique(info, 'dic')
  await makeUser(baseURL!, who, { displayName: 'Dee Dictate' })
  await connect(baseURL!, who, password, [one])
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  const body = compose.getByRole('textbox', { name: 'Message' })
  await body.click()
  await shot(page, info, 'd0-compose')
  const mic = compose.locator('.dictate-btn')
  await expect(mic).toHaveAccessibleName('Dictate (English)')
  await dictate(page, info, mic, 'd1-mail-grey', () => expect(body).toContainText(/booked\?/, { timeout: 20_000 }))
  // "comma", "full stop", "new paragraph", "question mark" became marks;
  // the paragraph is a line break pair and the next sentence capitalised.
  const text = await body.innerText()
  expect(text).toMatch(/Adams,? the patient is stable\.\s*\n\s*\n?\s*Is the echo booked\?/i)
  expect(text).not.toMatch(/full stop|new paragraph|question mark/i)
  await expect(compose.locator('.mail-editor-area br')).not.toHaveCount(0)
  await shot(page, info, 'd2-mail-final')
  await compose.getByRole('button', { name: 'Discard' }).click()
  expect(policy).toEqual([])
})

test('dictate into a task note, an event description and a comment; the settings', async ({ page, baseURL, browserName }, info) => {
  spoken(browserName)
  const policy = watchPolicy(page)
  const who = unique(info, 'dit')
  await makeUser(baseURL!, who, { displayName: 'Tad Dictate' })
  await signIn(page, who, password)
  await signedIn(page)

  // Settings: the language and the model, the default named.
  await page.goto('/settings/dictate')
  const lang = page.getByRole('combobox', { name: 'Language' })
  await expect(lang).toHaveValue('en')
  await expect(page.getByRole('combobox', { name: 'Speech model' })).toContainText('Default (')
  await expect(page.getByRole('combobox', { name: 'Speech model' }).locator('option', { hasText: 'deepgram-nova-3-medical' })).toHaveCount(1)
  await shot(page, info, 'd3-settings')

  // A task's note: a textarea, the grey words drawn over it; the note is
  // saved when dictation ends.
  await openApp(page, 'Tasks')
  const add = page.getByRole('textbox', { name: 'Add a task' })
  await add.fill('Call the clinic')
  await add.press('Enter')
  await page.getByRole('list', { name: 'Tasks' }).getByRole('listitem').filter({ hasText: 'Call the clinic' }).click()
  const panel = page.getByRole('article', { name: 'Task Call the clinic' })
  const notes = panel.getByLabel('Notes')
  await dictate(page, info, panel.locator('.dictate-btn'), 'd4-task-grey',
    () => expect(notes).toHaveValue(/booked\?/, { timeout: 20_000 }))
  await expect(notes).toHaveValue(/stable\.\n\nIs the echo booked\?/)
  await shot(page, info, 'd5-task-final')
  // Saved: the task's address opens it again after a reload.
  await page.reload()
  await expect(page.getByRole('article', { name: 'Task Call the clinic' }).getByLabel('Notes')).toHaveValue(/Is the echo booked\?/)

  // An event's description.
  await openApp(page, 'Calendar')
  await expect(page.getByRole('button', { name: 'New event' }).first()).toBeAttached()
  // "c" makes a new event, on a phone as on a desktop.
  await page.keyboard.press('c')
  const editor = page.getByRole('dialog', { name: 'New event' })
  const desc = editor.getByLabel('Description')
  await dictate(page, info, editor.locator('.dictate-btn'), 'd6-event-grey',
    () => expect(desc).toHaveValue(/Is the echo booked\?/, { timeout: 20_000 }))
  await shot(page, info, 'd7-event-final')
  await editor.getByRole('button', { name: 'Cancel' }).click()

  // A comment on a file.
  await putFile(baseURL!, who, password, '/scan.txt', 'Echo report.')
  await openApp(page, 'Files')
  await page.getByRole('button', { name: 'Actions for scan.txt' }).click()
  await page.getByRole('menuitem', { name: 'Details' }).click()
  const details = page.getByRole('complementary', { name: 'Details' })
  await section(details, 'Comments')
  const comment = details.getByLabel('New comment')
  // The microphone is in the row that shows while one writes.
  await comment.click()
  await dictate(page, info, details.locator('.dictate-btn'), 'd10-comment-grey',
    () => expect(comment).toHaveValue(/Is the echo booked\?/, { timeout: 20_000 }))
  await details.getByRole('button', { name: 'Post' }).click()
  await expect(details.getByText(/Is the echo booked\?/)).toBeVisible()
  await shot(page, info, 'd11-comment-posted')
  expect(policy).toEqual([])
})

// spokenTone stands in for speech where no recording can be played as
// the microphone (WebKit, see the launch options above): getUserMedia
// answers with a tone that starts after a second of quiet and stops
// after one and a half (speech to Dictate's loudness detection), then
// quiet again, so a piece is cut and sent to the model as speech would
// be. Built on the first call, inside the person's click, so the
// engine lets its audio run.
async function spokenTone(page: Page) {
  await page.addInitScript(() => {
    // On the prototype: WebKit keeps its own getUserMedia when the
    // instance's is replaced this early (checked 2026-12-05).
    MediaDevices.prototype.getUserMedia = async () => {
      const ctx = new AudioContext()
      const tone = ctx.createOscillator()
      const gain = ctx.createGain()
      const out = ctx.createMediaStreamDestination()
      tone.frequency.value = 220
      gain.gain.setValueAtTime(0, ctx.currentTime)
      gain.gain.setValueAtTime(0.5, ctx.currentTime + 1)
      gain.gain.setValueAtTime(0, ctx.currentTime + 2.5)
      tone.connect(gain).connect(out)
      tone.start()
      await ctx.resume()
      return out.stream
    }
  })
}

test('dictate errors: the microphone refused, a model failing', async ({ page, baseURL, browserName }, info) => {
  if (browserName !== 'chromium') await spokenTone(page)
  const who = unique(info, 'die')
  await makeUser(baseURL!, who, { displayName: 'Eve Errors' })
  const me = await api(baseURL!, who, password)
  const enabled = (await me.call('GET', '/me/dictate')).enabled as boolean
  await me.dispose()
  test.skip(!enabled, 'no model proxy: the button is not shown')
  await signIn(page, who, password)
  await signedIn(page)
  await openApp(page, 'Tasks')
  const add = page.getByRole('textbox', { name: 'Add a task' })
  await add.fill('Errors')
  await add.press('Enter')
  await page.getByRole('list', { name: 'Tasks' }).getByRole('listitem').filter({ hasText: 'Errors' }).click()
  const panel = page.getByRole('article', { name: 'Task Errors' })
  const mic = panel.locator('.dictate-btn')

  // A model that fails: its reason shows, and listening stops.
  await page.route('**/api/v1/dictate/transcribe', (r) => r.fulfill({ status: 502, contentType: 'application/problem+json',
    body: JSON.stringify({ status: 502, code: 'model_failed', message: 'The speech model deepgram-nova-3 failed: Project does not have enough credits.' }) }))
  await mic.click()
  const alert = panel.getByRole('alert')
  await expect(alert).toContainText('deepgram-nova-3 failed: Project does not have enough credits.', { timeout: 15_000 })
  await expect(mic).toHaveAttribute('data-state', 'idle')
  await shot(page, info, 'd8-model-failed')
  await alert.getByRole('button', { name: 'Close' }).click()
  await page.unroute('**/api/v1/dictate/transcribe')

  // The microphone refused (as when the person says no to the browser).
  await page.evaluate(() => {
    MediaDevices.prototype.getUserMedia = () => Promise.reject(new DOMException('Permission denied', 'NotAllowedError'))
  })
  await mic.click()
  await expect(panel.getByRole('alert')).toContainText('Microphone access was refused')
  await expect(mic).toHaveAttribute('data-state', 'idle')
  await shot(page, info, 'd9-mic-refused')
})

test('dictate into a Notes page: grey words in the page, final text saved in its Markdown', async ({ page, baseURL, browserName }, info) => {
  spoken(browserName)
  const policy = watchPolicy(page)
  const who = unique(info, 'din')
  await makeUser(baseURL!, who, { displayName: 'Nell Dictate' })
  const a = await api(baseURL!, who, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Clinic' })
  const p = await a.call('POST', `/notes/sections/${nb.sections[0].id}/pages`, { title: 'Letter' })
  await a.dispose()
  await signIn(page, who, password)
  await signedIn(page)
  await page.goto(`/notes/p/${p.id}`)
  const body = page.getByRole('textbox', { name: 'Page text' })
  await body.click()
  const mic = page.getByRole('toolbar', { name: 'Formatting' }).locator('.dictate-btn')
  await dictate(page, info, mic, 'd9-notes-grey', () => expect(body).toContainText(/booked\?/, { timeout: 20_000 }))
  await expect(body).toContainText(/stable\./)
  await expect(body.locator('p')).not.toHaveCount(1)
  await shot(page, info, 'd10-notes-final')
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 10_000 })
  const md = await page.evaluate(async () => (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/Notebooks/Clinic/General/Letter.md'))).text())
  expect(md).toMatch(/Is the echo booked\?/)
  expect(md).not.toMatch(/full stop|question mark/i)
  expect(policy).toEqual([])
})
