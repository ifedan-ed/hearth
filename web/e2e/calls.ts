// What the call specs share (talk-calls.spec.ts, talk-call-recovery.spec.ts):
// browsers with stand-in camera and microphone, someone signed in in a
// context of their own, starting a direct chat, and reading what a call
// really carries from the page: decoded frames and sound levels.
import { expect, type Browser, type Page } from '@playwright/test'
import { password, signIn, signedIn } from './helpers'

// The browsers' stand-in devices: a moving test picture and a beep.
// The outsider's page is answered by a route (no address of its own), which
// Chromium's local network checks would count as public and keep from
// LiveKit on 127.0.0.1: off for these browsers.
export const chromeArgs = ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--autoplay-policy=no-user-gesture-required',
  '--disable-features=LocalNetworkAccessChecks,BlockInsecurePrivateNetworkRequests,PrivateNetworkAccessSendPreflights']
// Firefox leaves loopback addresses out of ICE unless told: the test LiveKit
// offers only 127.0.0.1, so without this the Firefox call failed ("ICE
// failed") on a GitHub runner, which has no other address LiveKit names.
export const firefoxPrefs = {
  'media.navigator.streams.fake': true, 'media.navigator.permission.disabled': true, 'media.autoplay.default': 0,
  'media.peerconnection.ice.loopback': true,
}

// person is someone signed in, in a context of a browser this spec
// launched (the stand-in devices), at the project's size. The runner
// gives every context the project's options (its user agent too), so a
// Firefox context is given Firefox's own.
export async function person(browser: Browser, baseURL: string, login: string, use: Record<string, unknown>) {
  const { defaultBrowserType: _, ...opts } = use as { defaultBrowserType?: string }
  const ctx = await browser.newContext({ ...opts, baseURL })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log(`[${login}] ${e.stack ?? e.message}`))
  page.on('console', (m) => m.type() === 'error' && console.log(`[${login}] ${m.text()}`))
  await signIn(page, login, password)
  await signedIn(page)
  return { ctx, page }
}

// inApp moves within the app as its links do (a page load would end the
// call).
export async function inApp(page: Page, path: string) {
  await page.evaluate((p) => {
    history.pushState(null, '', p)
    dispatchEvent(new PopStateEvent('popstate'))
  }, path)
}

export async function openTalk(page: Page) {
  await page.goto('/talk')
  await expect(page.getByRole('list', { name: 'Chats' }).or(page.getByText('No chats yet'))).toBeVisible()
}

export async function startWith(page: Page, login: string, name: string) {
  await page.getByRole('button', { name: 'New', exact: true }).first().click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  const dlg = page.getByRole('dialog', { name: 'New chat' })
  await dlg.getByLabel('Find people').fill(login)
  await dlg.getByRole('option').filter({ hasText: name }).getByRole('button').click()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
}

// framesOf counts the frames a tile's video draws in a second and gives
// its size: decoded pictures, not just bytes arriving.
export async function framesOf(page: Page, identity: string) {
  return page.evaluate(async (id) => {
    const v = document.querySelector<HTMLVideoElement>(`.call-tile[data-identity="${id}"]:not([data-screen]) video`)
    if (!v) return { frames: 0, width: 0 }
    let frames = 0
    const count = () => {
      frames++
      v.requestVideoFrameCallback(count)
    }
    v.requestVideoFrameCallback(count)
    await new Promise((r) => setTimeout(r, 1000))
    return { frames, width: v.videoWidth }
  }, identity)
}

// soundLevel is the loudest moment of the other people's sound over half
// a second (the fake microphone beeps), from the elements playing one
// source: their microphones, or a shared screen's sound
// ('screen_share_audio').
export async function soundLevel(page: Page, source = 'microphone') {
  return page.evaluate(async (source) => {
    const els = [...document.querySelectorAll<HTMLAudioElement>(`audio[data-call-audio="${source}"]`)]
    const el = els.find((e) => (e.srcObject as MediaStream | null)?.getAudioTracks().length)
    if (!el) return 0
    const ctx = new AudioContext()
    await ctx.resume()
    const an = ctx.createAnalyser()
    ctx.createMediaStreamSource(el.srcObject as MediaStream).connect(an)
    const buf = new Float32Array(an.fftSize)
    let peak = 0
    for (let i = 0; i < 25; i++) {
      an.getFloatTimeDomainData(buf)
      for (const x of buf) peak = Math.max(peak, Math.abs(x))
      await new Promise((r) => setTimeout(r, 20))
    }
    await ctx.close()
    return peak
  }, source)
}

