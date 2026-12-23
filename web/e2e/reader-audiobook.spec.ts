// Audiobooks in the Library, at desktop, phone and on an iPhone (WebKit):
// an .m4b opened from Files plays with its cover, author, narrator and
// chapters, seeks by ranges without fetching the whole file, skips,
// changes speed with the pitch kept, jumps by chapter and fills in the
// system's player; the sleep timer stops it after its minutes and at a
// chapter's end; a folder of MP3s added from Files is one book that
// plays across its files; the place is picked up in a second browser,
// and the first goes there when it plays again; bookmarks keep a time
// with a note; the small player stays while one moves around Hearth.
//
// The books are made in the run (audiobooks.ts: tones and silence, no
// one's book). The audio really plays: the element is asked where it is.
import { expect, test, type Page } from '@playwright/test'
import { audiobooks, CHAPTERS } from './audiobooks'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile, watchPolicy } from './helpers'

// el reads the player's audio element.
const el = (page: Page) => page.evaluate(() => {
  const a = document.querySelector<HTMLAudioElement>('#audiobook-audio')
  if (!a) return null
  // Read once: Safari's engine gives new ranges at each read, and they can
  // be fewer by the second (the next file loading).
  const b = a.buffered
  const pitch = (a as unknown as Record<string, boolean | undefined>)
  return { at: a.currentTime, paused: a.paused, ready: a.readyState, network: a.networkState, seeking: a.seeking, buffered: Array.from({ length: b.length }, (_, i) => [b.start(i), b.end(i)]), rate: a.playbackRate, src: a.currentSrc, volume: a.volume, muted: a.muted, pitch: pitch.preservesPitch ?? pitch.webkitPreservesPitch }
})

// playing waits until the audio is moving: not paused, and its clock
// past where it was.
async function playing(page: Page) {
  const from = (await el(page))?.at ?? 0
  let last: Awaited<ReturnType<typeof el>> = null
  await expect.poll(async () => { const a = (last = await el(page)); return !!a && !a.paused && a.at > from }, { timeout: 20_000, message: `the audio moves on from ${from}` }).toBe(true)
    .catch((e: Error) => { throw new Error(`${e.message}\nthe element: ${JSON.stringify(last)}`) })
}

// at waits for the audio to be at about a moment of its file.
const at = (page: Page, seconds: number, within = 3) =>
  expect.poll(async () => Math.abs(((await el(page))?.at ?? -99) - seconds) <= within, { timeout: 15_000 }).toBe(true)

const now = (page: Page) => page.getByRole('region', { name: 'Now playing' })

// slide sets one of the player's sliders (Position, Volume) to a value,
// as letting go of its thumb there does: the value through the
// element's own setter, then the input event the page listens for. (A
// drag lands within a few seconds of a moment; the tests need the
// moment.)
const slide = (page: Page, label: string, value: number) => now(page).getByLabel(label).evaluate((input, v) => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, String(v))
  input.dispatchEvent(new Event('input', { bubbles: true }))
}, value)

// more opens the book's More menu.
const more = (page: Page) => page.locator('.reader-bar').getByRole('button', { name: 'More' }).click()

async function book(baseURL: string, info: Parameters<typeof unique>[0], base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  const data = audiobooks().m4b
  const id = await uploadFile(baseURL, name, '/lighthouse.m4b', data)
  return { name, id, size: data.length }
}

test('an .m4b plays, seeks by ranges, skips, changes speed and chapters', async ({ page, baseURL }, info) => {
  const { name, id, size } = await book(baseURL!, info, 'ab')
  const policy = watchPolicy(page)
  // The audiobook's code is asked for only when a book is opened, and
  // its audio comes in ranges.
  const code: string[] = []
  const ranges: { from: number; status: number }[] = []
  page.on('request', (r) => { if (/\/assets\/Audiobook-[^/]*\.(js|css)$/.test(new URL(r.url()).pathname)) code.push(r.url()) })
  page.on('response', (r) => {
    if (!r.url().includes(`/reader/${id}/audio/`)) return
    const m = /bytes (\d+)-(\d+)\//.exec(r.headers()['content-range'] ?? '')
    ranges.push({ from: m ? Number(m[1]) : 0, status: r.status() })
  })
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files')
  await expect(page.getByRole('link', { name: 'lighthouse.m4b', exact: true })).toBeVisible()
  await page.waitForLoadState('networkidle').catch(() => {})
  expect(code, 'no audiobook code before a book is opened').toEqual([])

  // Opened from Files: the book's own screen.
  await page.getByRole('link', { name: 'lighthouse.m4b', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/reader/${id}$`))
  const np = now(page)
  await expect(np.getByRole('heading', { name: 'The Lighthouse' })).toBeVisible()
  await expect(np).toContainText('Ada Example')
  await expect(np).toContainText('Read by Noor Reader')
  await expect(np.getByTestId('ab-chapter')).toHaveText('Opening')
  await expect(np.locator('.ab-cover img')).toBeVisible()
  await expect.poll(() => np.locator('.ab-cover img').evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth)).toBe(600)
  const chapters = page.getByRole('list', { name: 'Chapters' })
  await expect(chapters.getByRole('button')).toHaveText(CHAPTERS.map((c, i) => new RegExp(`^${c}\\s*${i}:00$`)))
  await expect(chapters.locator('[aria-current="true"]')).toContainText('Opening')
  expect(code.length, 'the audiobook code came with the book').toBeGreaterThan(0)
  await shot(page, info, 'audiobook')

  // Play: the audio moves, in the browser's own time.
  await np.getByRole('button', { name: 'Play', exact: true }).click()
  await playing(page)
  await expect(np.getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  // Speed, with the pitch kept.
  await np.getByLabel('Speed').selectOption('1.5')
  await expect.poll(async () => (await el(page))?.rate).toBe(1.5)
  expect((await el(page))?.pitch).not.toBe(false)
  // Forward 30 and back 15.
  const before = (await el(page))!.at
  await np.getByRole('button', { name: 'Forward 30 seconds' }).click()
  await expect.poll(async () => (await el(page))!.at - before).toBeGreaterThan(25)
  await np.getByRole('button', { name: 'Back 15 seconds' }).click()
  await expect.poll(async () => (await el(page))!.at - before).toBeLessThan(25)

  // A chapter from the list, far into the file: the audio goes there by
  // a range request for that part, not by reading up to it.
  await chapters.getByRole('button', { name: /^Morning/ }).click()
  await at(page, 240)
  await playing(page)
  await expect(np.getByTestId('ab-chapter')).toHaveText('Morning')
  await expect(chapters.locator('[aria-current="true"]')).toContainText('Morning')
  expect(ranges.some((r) => r.status === 206 && r.from > size / 2), 'a range from far into the file: ' + JSON.stringify(ranges)).toBe(true)
  // Previous chapter, well into a chapter, goes to its start; Next goes
  // forward.
  await slide(page, 'Position', 262)
  await at(page, 262)
  await np.getByRole('button', { name: 'Previous chapter' }).click()
  await at(page, 240)
  await slide(page, 'Position', 130)
  await at(page, 130)
  await expect(np.getByTestId('ab-chapter')).toHaveText('The Lamp Room')
  await np.getByRole('button', { name: 'Next chapter' }).click()
  await at(page, 180)
  await expect(np.getByTestId('ab-chapter')).toHaveText('Storm')
  // The system's player has the book, its author, cover and chapter.
  const session = await page.evaluate(() => {
    const m = navigator.mediaSession?.metadata
    return m ? { title: m.title, artist: m.artist, album: m.album, art: m.artwork.map((a) => a.src), state: navigator.mediaSession.playbackState } : null
  })
  if (session) {
    expect(session).toMatchObject({ title: 'Storm', artist: 'Ada Example', album: 'The Lighthouse', state: 'playing' })
    expect(session.art[0]).toContain(`/reader/${id}/cover`)
  }
  // Volume and mute.
  // A press on the line itself seeks too: its middle is the book's.
  // (Brought into the window first: on a phone the page has scrolled
  // down to the volume.)
  await np.getByLabel('Position').scrollIntoViewIfNeeded()
  const line = (await np.getByLabel('Position').boundingBox())!
  await page.mouse.click(line.x + line.width / 2, line.y + line.height / 2)
  await at(page, 150, 15)
  await expect(np.getByTestId('ab-chapter')).toHaveText('The Lamp Room')
  await slide(page, 'Position', 185)
  await at(page, 185)
  await slide(page, 'Volume', 0.3)
  await expect.poll(async () => (await el(page))?.volume).toBeCloseTo(0.3, 2)
  await np.getByRole('button', { name: 'Mute' }).click()
  await expect.poll(async () => (await el(page))?.muted).toBe(true)
  await np.getByRole('button', { name: 'Unmute' }).click()

  // Pause saves the place, with the speed.
  const saved = page.waitForRequest((r) => r.url().endsWith(`/reader/${id}/progress`) && r.method() === 'PUT')
  await np.getByRole('button', { name: 'Pause', exact: true }).click()
  const body = (await saved).postDataJSON() as { position: { t: number; speed: number }; percent: number }
  expect(body.position.t).toBeGreaterThan(179)
  expect(body.position.speed).toBe(1.5)
  expect((await el(page))?.paused).toBe(true)
  await shot(page, info, 'audiobook-playing')
  expect(policy).toEqual([])
})

test('the sleep timer stops the book after its minutes and at the end of a chapter', async ({ page, baseURL }, info) => {
  const { name, id } = await book(baseURL!, info, 'as')
  await signIn(page, name, password)
  await signedIn(page)
  await page.clock.install()
  await page.goto(`/reader/${id}`)
  const np = now(page)
  await expect(np.getByTestId('ab-chapter')).toHaveText('Opening')
  const sleep = np.getByLabel('Sleep timer')

  // Minutes: it counts down, and stops the book when they are over.
  await np.getByRole('button', { name: 'Play', exact: true }).click()
  await playing(page)
  await sleep.selectOption('5')
  await expect(np.getByRole('status')).toContainText(/^[45]:\d\d left$/)
  await page.clock.fastForward('04:00')
  await expect(np.getByRole('status')).toContainText(/^[01]:\d\d left$/)
  expect((await el(page))?.paused).toBe(false)
  await page.clock.fastForward('01:05')
  await expect.poll(async () => (await el(page))?.paused).toBe(true)
  await expect(sleep).toHaveValue('off')
  await expect(np.getByRole('status')).toHaveCount(0)
  await expect(np.getByRole('button', { name: 'Play', exact: true })).toBeVisible()

  // End of chapter: a few seconds before the second chapter ends, it
  // plays to the end of it and stops there, the third ready.
  await slide(page, 'Position', 116)
  await at(page, 116)
  await sleep.selectOption('chapter')
  await np.getByRole('button', { name: 'Play', exact: true }).click()
  await playing(page)
  await expect(np.getByRole('button', { name: 'Play', exact: true })).toBeVisible({ timeout: 20_000 })
  await at(page, 120, 1)
  expect((await el(page))?.paused).toBe(true)
  await expect(sleep).toHaveValue('off')
  await expect(np.getByTestId('ab-chapter')).toHaveText('The Lamp Room')
})

test('a folder of MP3s added from Files is one book that plays across its files', async ({ page, baseURL }, info) => {
  const name = unique(info, 'af')
  await makeUser(baseURL!, name)
  const a = await api(baseURL!, name, password)
  await a.call('POST', '/files/folder', { path: '/Tides' })
  await a.dispose()
  // Uploaded out of order: the names decide.
  for (const f of ['Part 10.mp3', 'Part 1.mp3', 'cover.png', 'Part 2.mp3']) await uploadFile(baseURL!, name, `/Tides/${f}`, audiobooks().tides[f])
  const policy = watchPolicy(page)
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto('/files')
  await page.getByRole('button', { name: 'Actions for Tides' }).click()
  await page.getByRole('menuitem', { name: 'Add to Library' }).click()
  await expect(page).toHaveURL(/\/reader\/\d+$/)
  const id = Number(page.url().split('/').pop())
  const np = now(page)
  await expect(np.getByRole('heading', { name: 'Tides' })).toBeVisible()
  await expect(np).toContainText('Read by Noor Reader')
  await expect(np.locator('.ab-cover img')).toBeVisible()
  const chapters = page.getByRole('list', { name: 'Chapters' })
  await expect(chapters.getByRole('button')).toHaveText([/^Tide 1\s*0:00$/, /^Tide 2\s*1:00$/, /^Tide 10\s*2:00$/])

  // Near the first file's end it plays on into the second by itself.
  await slide(page, 'Position', 57)
  await np.getByRole('button', { name: 'Play', exact: true }).click()
  await expect.poll(async () => (await el(page))?.src ?? '', { timeout: 20_000 }).toContain(`/reader/${id}/audio/1`)
  await playing(page)
  await expect(np.getByTestId('ab-chapter')).toHaveText('Tide 2')
  await expect(np.getByTestId('ab-elapsed')).toHaveText(/^1:0\d$/)
  // The third file, from the chapters.
  await chapters.getByRole('button', { name: /^Tide 10/ }).click()
  await expect.poll(async () => (await el(page))?.src ?? '').toContain(`/reader/${id}/audio/2`)
  await playing(page)
  await expect(np.getByTestId('ab-elapsed')).toHaveText(/^2:0\d$/)
  await np.getByRole('button', { name: 'Pause', exact: true }).click()
  await shot(page, info, 'audiobook-folder')

  // In the Library, among the audiobooks, with its length.
  await more(page)
  await page.getByRole('menuitem', { name: 'Library' }).click()
  await expect(page).toHaveURL(/\/files\/library$/)
  await page.getByRole('tab', { name: 'Audiobooks' }).click()
  const row = page.getByRole('button', { name: 'Listen to Tides' })
  await expect(row).toContainText('Ada Example · read by Noor Reader')
  await expect(row).toContainText(/Audiobook · 3 min · \d+%/)
  await expect(row.locator('img')).toBeVisible()
  await page.getByRole('tab', { name: 'Books', exact: true }).click()
  await expect(row).toHaveCount(0)
  await page.getByRole('tab', { name: 'All' }).click()
  await shot(page, info, 'audiobook-library')
  expect(policy).toEqual([])
})

test('the place follows to a second browser, bookmarks keep a time, and the small player stays', async ({ page, baseURL, browser }, info) => {
  const { name, id } = await book(baseURL!, info, 'ar')
  await signIn(page, name, password)
  await signedIn(page)
  await page.goto(`/reader/${id}`)
  const np = now(page)
  // Listened to on this device, up to 3:20.
  await slide(page, 'Position', 200)
  await np.getByRole('button', { name: 'Play', exact: true }).click()
  await playing(page)
  const saved = page.waitForResponse((r) => r.url().endsWith(`/reader/${id}/progress`) && r.request().method() === 'PUT' && r.ok())
  await np.getByRole('button', { name: 'Pause', exact: true }).click()
  await saved

  // A bookmark at this time, with a note.
  await np.getByRole('button', { name: 'Bookmark' }).click()
  const dialog = page.getByRole('dialog', { name: 'Bookmark' })
  await expect(dialog).toContainText(/3:2\d · Storm/)
  await dialog.getByLabel('Note').fill('The lamp goes out')
  await dialog.getByRole('button', { name: 'Save' }).click()
  const marks = page.getByRole('list', { name: 'Bookmarks' })
  await expect(marks.getByRole('button', { name: /The lamp goes out/ })).toContainText(/3:2\d/)

  // A second device: the book opens where the first left it, with the
  // bookmark, and goes on from there.
  const { viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use
  const other = await browser.newContext({ baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch })
  const second = await other.newPage()
  await signIn(second, name, password)
  await signedIn(second)
  await second.goto(`/reader/${id}`)
  const np2 = now(second)
  await expect(np2.getByTestId('ab-elapsed')).toHaveText(/^3:2\d$/, { timeout: 5_000 })
  await expect(np2.getByTestId('ab-chapter')).toHaveText('Storm')
  await second.getByRole('tab', { name: /^Bookmarks/ }).click()
  await expect(second.getByRole('list', { name: 'Bookmarks' })).toContainText('The lamp goes out')
  await slide(second, 'Position', 260)
  await np2.getByRole('button', { name: 'Play', exact: true }).click()
  await playing(second)
  const saved2 = second.waitForResponse((r) => r.url().endsWith(`/reader/${id}/progress`) && r.request().method() === 'PUT' && r.ok())
  await np2.getByRole('button', { name: 'Pause', exact: true }).click()
  await saved2
  await other.close()

  // Back on the first: playing again goes to where the second got to.
  await page.waitForTimeout(5_100) // the player asks the server only after a real pause
  await np.getByRole('button', { name: 'Play', exact: true }).click()
  await at(page, 260, 6)
  await playing(page)
  await expect(np.getByTestId('ab-chapter')).toHaveText('Morning')

  // The bookmark goes back to its time.
  await marks.getByRole('button', { name: /The lamp goes out/ }).click()
  await at(page, 200, 4)

  // Leaving the book's screen leaves it playing, with the small player,
  // in the Library and in another app.
  await more(page)
  await page.getByRole('menuitem', { name: 'Library' }).click()
  await expect(page).toHaveURL(/\/files\/library$/)
  const mini = page.getByRole('region', { name: 'Audiobook' })
  await expect(mini).toContainText('The Lighthouse')
  await expect(mini).toContainText('Storm')
  await playing(page)
  await shot(page, info, 'audiobook-mini')
  // Nothing of the small player sticks out of the window.
  const box = (await mini.boundingBox())!
  const view = page.viewportSize()!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(view.width)
  expect(box.y + box.height).toBeLessThanOrEqual(view.height)
  // The list's last row scrolls out from under it: the page ends above.
  const last = page.locator('.library-item').last()
  // (Only what a person can scroll: a box that scrolls, and the page.)
  await last.evaluate((e) => {
    for (let p = e.parentElement; p; p = p.parentElement) {
      if (/(auto|scroll)/.test(getComputedStyle(p).overflowY)) p.scrollTop = p.scrollHeight
    }
    window.scrollTo(0, document.documentElement.scrollHeight)
  })
  const row = (await last.boundingBox())!
  expect(row.y + row.height).toBeLessThanOrEqual((await mini.boundingBox())!.y)
  await shot(page, info, 'audiobook-mini-end')
  await mini.getByRole('button', { name: 'Pause', exact: true }).click()
  await expect.poll(async () => (await el(page))?.paused).toBe(true)
  await mini.getByRole('button', { name: 'Play', exact: true }).click()
  await playing(page)
  if (!isPhone(info)) {
    const before = (await el(page))!.at
    await mini.getByRole('button', { name: 'Forward 30 seconds' }).click()
    await expect.poll(async () => (await el(page))!.at - before).toBeGreaterThan(25)
  }
  await page.locator('.library-shelves-end').getByRole('button', { name: 'Highlights' }).click()
  await expect(page).toHaveURL(/\/files\/library\/highlights$/)
  await expect(mini).toBeVisible()
  await playing(page)
  // Its title leads back to the book, where it is not shown.
  await mini.getByRole('button', { name: 'Open The Lighthouse' }).click()
  await expect(page).toHaveURL(new RegExp(`/reader/${id}$`))
  await expect(mini).toHaveCount(0)
  await expect(now(page).getByRole('button', { name: 'Pause', exact: true })).toBeVisible()
  // Close ends it.
  await more(page)
  await page.getByRole('menuitem', { name: 'Library' }).click()
  await mini.getByRole('button', { name: 'Close the audiobook' }).click()
  await expect(mini).toHaveCount(0)
  expect((await el(page))?.paused).toBe(true)
})
