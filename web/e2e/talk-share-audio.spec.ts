// A shared screen's sound in a Talk call, through a real LiveKit
// (E2E_CALLS=1). The browser's screen picker is stood in for by a page
// script (fakeShare): a moving picture, and a tone when the page asks for
// sound, so what Hearth asks for is what arrives. Chromium asks for the
// sound as it is (no echo cancelling, noise suppression or gain control,
// the system's sound offered); the other person receives it as the
// share's sound track and hears it, the sharer never hears it back, the
// share shows a speaker mark on both sides, and stopping the share (from
// Hearth or the browser's own bar) takes the picture and the sound away
// together. Firefox and Safari's engine are not asked for sound (their
// supported constraints), and a share without sound is marked with
// nothing. Desktop only (phones cannot share a screen).
// Screenshots sa0-sa2.
import { chromium, expect, firefox, test, webkit, type Browser, type BrowserContext, type Page } from '@playwright/test'
import { chromeArgs, openTalk, person, soundLevel, startWith } from './calls'
import { isPhone, makeUser, shot, unique } from './helpers'

test.skip(!process.env.E2E_CALLS_PORT, 'E2E_CALLS=1 runs the calls (a real LiveKit)')

let chrome: Browser
test.beforeAll(async () => {
  chrome = await chromium.launch({ args: chromeArgs })
})
test.afterAll(async () => {
  await chrome?.close()
})

// fakeShare replaces the page's getDisplayMedia: it records what it was
// asked (__shareAsked) and gives a moving picture, with a 440 Hz tone when
// sound was asked for; the tracks it gave are kept (__shareTracks).
async function fakeShare(ctx: BrowserContext) {
  await ctx.addInitScript(() => {
    const md = navigator.mediaDevices
    if (!md) return
    const w = window as unknown as { __shareAsked: unknown[]; __shareTracks: MediaStreamTrack[] }
    w.__shareAsked = []
    w.__shareTracks = []
    md.getDisplayMedia = async (c?: DisplayMediaStreamOptions) => {
      w.__shareAsked.push(JSON.parse(JSON.stringify(c ?? {})))
      const canvas = document.createElement('canvas')
      canvas.width = 640
      canvas.height = 360
      const g = canvas.getContext('2d')!
      let n = 0
      const draw = () => {
        g.fillStyle = `hsl(${(n += 7) % 360} 60% 50%)`
        g.fillRect(0, 0, 640, 360)
      }
      draw()
      setInterval(draw, 66)
      const stream = canvas.captureStream(15)
      if (c?.audio) {
        const ac = new AudioContext()
        await ac.resume()
        const osc = ac.createOscillator()
        osc.frequency.value = 440
        const dest = ac.createMediaStreamDestination()
        osc.connect(dest)
        osc.start()
        stream.addTrack(dest.stream.getAudioTracks()[0])
      }
      w.__shareTracks.push(...stream.getTracks())
      return stream
    }
  })
}

// asked is what the page last asked the screen picker for.
const asked = (page: Page) => page.evaluate(() => {
  const a = (window as unknown as { __shareAsked: Array<{ audio?: unknown; systemAudio?: string }> }).__shareAsked
  return a[a.length - 1]
})

// shareTracks: the states of the tracks the picker gave, by kind.
const shareTracks = (page: Page) => page.evaluate(() =>
  (window as unknown as { __shareTracks: MediaStreamTrack[] }).__shareTracks.map((t) => `${t.kind} ${t.readyState}`))
const sorted = (l: string[]) => [...l].sort()

// remoteSources lists the sources a page receives from the others
// (through the call's diagnostic handle), with a track subscribed.
const remoteSources = (page: Page) => page.evaluate(() => {
  type Pub = { source: string; track?: unknown }
  const r = (globalThis as unknown as { hearthCall?: { remoteParticipants: Map<string, { trackPublications: Map<string, Pub> }> } }).hearthCall
  if (!r) return []
  return [...r.remoteParticipants.values()].flatMap((p) => [...p.trackPublications.values()].filter((x) => x.track).map((x) => x.source)).sort()
})

// endShare ends the shared picture as the browser's own Stop sharing does.
const endShare = (page: Page) => page.evaluate(() => {
  const t = (window as unknown as { __shareTracks: MediaStreamTrack[] }).__shareTracks.filter((x) => x.kind === 'video' && x.readyState === 'live')
  for (const x of t) {
    x.stop()
    x.dispatchEvent(new Event('ended'))
  }
})

test('calls: a shared screen carries its sound in Chromium', async ({ baseURL }, info) => {
  test.skip(isPhone(info), 'phones cannot share a screen')
  test.setTimeout(240_000)
  const a = unique(info, 'sa')
  const b = unique(info, 'sb')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  await openTalk(ben.page)
  const ada = await person(chrome, baseURL!, a, use)
  await fakeShare(ada.ctx)
  await ada.page.reload()
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()

  await ada.page.getByRole('button', { name: 'Video call' }).click()
  const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
  await expect(ring).toBeVisible({ timeout: 20_000 })
  await ring.getByRole('button', { name: 'Answer' }).click()
  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  const benCall = ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
  await expect(adaCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })
  await expect.poll(() => soundLevel(ben.page), { timeout: 15_000 }).toBeGreaterThan(0.01)

  // Ada shares: the picker is asked for the sound as it is.
  await adaCall.getByRole('button', { name: 'Share screen' }).click()
  await expect(adaCall.getByRole('button', { name: 'Stop sharing' })).toBeVisible({ timeout: 15_000 })
  expect(await asked(ada.page)).toMatchObject({
    audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false }, systemAudio: 'include',
  })
  // Ben receives the screen and its sound, and hears it.
  await expect.poll(() => remoteSources(ben.page), { timeout: 15_000 }).toEqual(['camera', 'microphone', 'screen_share', 'screen_share_audio'])
  await expect.poll(() => soundLevel(ben.page, 'screen_share_audio'), { timeout: 15_000 }).toBeGreaterThan(0.1)
  const benScreen = benCall.locator(`.call-tile[data-identity="${ada0.id}"][data-screen]`)
  await expect(benScreen.getByRole('img', { name: 'With sound' })).toBeVisible()
  await expect(adaCall.locator(`.call-tile[data-identity="${ada0.id}"][data-screen]`).getByRole('img', { name: 'With sound' })).toBeVisible()
  // Ada never plays her own share's sound.
  await expect(ada.page.locator('audio[data-call-audio="screen_share_audio"]')).toHaveCount(0)
  await shot(ben.page, info, 'sa0-screen-with-sound')
  await shot(ada.page, info, 'sa1-sharing-with-sound')

  // Stop sharing takes the picture and the sound away together.
  await adaCall.getByRole('button', { name: 'Stop sharing' }).click()
  await expect.poll(() => remoteSources(ben.page), { timeout: 15_000 }).toEqual(['camera', 'microphone'])
  await expect(benScreen).toHaveCount(0)
  await expect(ben.page.locator('audio[data-call-audio="screen_share_audio"]')).toHaveCount(0)
  expect(sorted(await shareTracks(ada.page))).toEqual(['audio ended', 'video ended'])

  // Shared again and stopped from the browser's own bar (the picture
  // ends): the sound goes with it.
  await adaCall.getByRole('button', { name: 'Share screen' }).click()
  await expect.poll(() => remoteSources(ben.page), { timeout: 15_000 }).toEqual(['camera', 'microphone', 'screen_share', 'screen_share_audio'])
  await endShare(ada.page)
  await expect(adaCall.getByRole('button', { name: 'Share screen' })).toBeVisible({ timeout: 10_000 })
  await expect.poll(() => remoteSources(ben.page), { timeout: 15_000 }).toEqual(['camera', 'microphone'])
  await expect.poll(async () => sorted((await shareTracks(ada.page)).slice(2))).toEqual(['audio ended', 'video ended'])

  await adaCall.getByRole('button', { name: 'Leave' }).click()
  await expect(benCall).toHaveCount(0, { timeout: 10_000 })
  await ada.ctx.close()
  await ben.ctx.close()
})

// Which browsers are asked for sound: those whose supported constraints
// name suppressLocalAudioPlayback (live.ts, withSound). Chromium does;
// Firefox and Safari's engine do not, so they take the picture-only way
// tested below.
test('calls: only Chromium is asked for a screen\'s sound', async ({ baseURL }, info) => {
  test.skip(isPhone(info), 'phones cannot share a screen')
  const knows = async (b: Browser) => {
    const ctx = await b.newContext({ baseURL })
    const page = await ctx.newPage()
    await page.goto('/')
    const v = await page.evaluate(() => !!(navigator.mediaDevices?.getSupportedConstraints() as Record<string, boolean>).suppressLocalAudioPlayback)
    await ctx.close()
    return v
  }
  expect(await knows(chrome)).toBe(true)
  for (const launch of [() => firefox.launch(), () => webkit.launch()]) {
    const b = await launch()
    try {
      expect(await knows(b)).toBe(false)
    } finally {
      await b.close()
    }
  }
})

// A browser that gives no screen sound (Firefox, Safari) shares the
// picture alone: not asked for sound, nothing marked. Played in Chromium
// with suppressLocalAudioPlayback taken out of its supported constraints,
// as Firefox and Safari's engine have them: a call between Chromium and
// those engines does not connect on the test machine (docs/todo.md).
test('calls: a browser without screen sound shares the picture only', async ({ baseURL }, info) => {
  test.skip(isPhone(info), 'phones cannot share a screen')
  test.setTimeout(180_000)
  const a = unique(info, 'sw')
  const b = unique(info, 'sx')
  const adaName = `Ada ${a}`
  const benName = `Ben ${b}`
  const ada0 = await makeUser(baseURL!, a, { displayName: adaName })
  await makeUser(baseURL!, b, { displayName: benName })
  const use = { ...info.project.use, permissions: ['camera', 'microphone'] }
  const ben = await person(chrome, baseURL!, b, use)
  await openTalk(ben.page)
  const ada = await person(chrome, baseURL!, a, use)
  await fakeShare(ada.ctx)
  await ada.ctx.addInitScript(() => {
    const md = navigator.mediaDevices
    const real = md.getSupportedConstraints.bind(md)
    md.getSupportedConstraints = () => {
      const c = { ...real() } as Record<string, boolean>
      delete c.suppressLocalAudioPlayback
      return c as MediaTrackSupportedConstraints
    }
  })
  await ada.page.reload()
  await openTalk(ada.page)
  await startWith(ada.page, b, benName)
  await ben.page.getByRole('listitem').filter({ hasText: adaName }).click()
  await ada.page.getByRole('button', { name: 'Video call' }).click()
  const ring = ben.page.getByRole('alertdialog', { name: `Video call from ${adaName}` })
  await expect(ring).toBeVisible({ timeout: 20_000 })
  await ring.getByRole('button', { name: 'Answer' }).click()
  const adaCall = ada.page.getByRole('dialog', { name: `Call: ${benName}` })
  const benCall = ben.page.getByRole('dialog', { name: `Call: ${adaName}` })
  await expect(adaCall.getByLabel('Encrypted end to end')).toBeVisible({ timeout: 20_000 })

  await adaCall.getByRole('button', { name: 'Share screen' }).click()
  await expect(adaCall.getByRole('button', { name: 'Stop sharing' })).toBeVisible({ timeout: 15_000 })
  expect((await asked(ada.page)).audio ?? false).toBe(false)
  await expect.poll(() => remoteSources(ben.page), { timeout: 15_000 }).toEqual(['camera', 'microphone', 'screen_share'])
  const screen = benCall.locator(`.call-tile[data-identity="${ada0.id}"][data-screen]`)
  await expect(screen.locator('video')).toBeVisible()
  await expect(screen.getByRole('img', { name: 'With sound' })).toHaveCount(0)
  await shot(ben.page, info, 'sa2-screen-without-sound')

  await adaCall.getByRole('button', { name: 'Stop sharing' }).click()
  await expect(screen).toHaveCount(0, { timeout: 15_000 })
  expect(await shareTracks(ada.page)).toEqual(['video ended'])
  await adaCall.getByRole('button', { name: 'Leave' }).click()
  await expect(benCall).toHaveCount(0, { timeout: 10_000 })
  await ada.ctx.close()
  await ben.ctx.close()
})
