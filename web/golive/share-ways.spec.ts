// Ways of sending a shared screen, compared on a running Hearth over the
// real line: when the other sees anything, and when it is as wide as it
// was shared (its words readable). The app as it is, and the same with its
// call script changed on the way to the sharer's test browser only (way).
// Run as calls-speed.spec.ts is. The screen is a page of words, 1920 by
// 1080, with a line changing.
import { chromium, expect, test } from '@playwright/test'
import { chromeArgs, openTalk, startWith } from '../e2e/calls'
import { clear, note, P, probe, report, voice } from '../e2e/calls-probe'
import { signIn, signedIn } from '../e2e/helpers'

const WAYS = {
  'as it is': '',
  'one size': ',simulcast:false',
  'sharp low': ',screenShareSimulcastLayers:[{width:3840,height:2160,resolution:{width:3840,height:2160,frameRate:5},encoding:{maxBitrate:500000,maxFramerate:5}}]',
}

function page1080() {
  navigator.mediaDevices.getDisplayMedia = async () => {
    const canvas = document.createElement('canvas')
    canvas.width = 1920; canvas.height = 1080
    const g = canvas.getContext('2d')!
    const words = 'the quick brown fox jumps over the lazy dog while seven wizards box quietly '.repeat(4)
    g.fillStyle = '#fff'; g.fillRect(0, 0, 1920, 1080)
    g.fillStyle = '#222'; g.font = '16px sans-serif'
    for (let y = 0; y < 48; y++) g.fillText(words.slice((y * 7) % 70), 20, 30 + y * 22)
    let n = 0
    const draw = () => {
      g.fillStyle = '#fff'; g.fillRect(0, 500, 1920, 24)
      g.fillStyle = '#a00'; g.fillText(`${n++} ${words}`, 20, 518)
    }
    draw()
    const stream = canvas.captureStream(25)
    const t = setInterval(() => (stream.getVideoTracks()[0].readyState === 'live' ? draw() : clearInterval(t)), 40)
    return stream
  }
}

test('ways of sending a shared screen, live', async ({ browserName }) => {
  test.skip(browserName !== 'chromium', 'the desktop project only')
  test.setTimeout(600_000)
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
  const person = async (login: string) => {
    const ctx = await chrome.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1440, height: 900 }, permissions: ['camera', 'microphone'] })
    const page = await ctx.newPage()
    await signIn(page, login, process.env.GOLIVE_PASSWORD!)
    await signedIn(page)
    await ctx.addInitScript(() => { (window as unknown as { traced: boolean }).traced = true })
    await ctx.addInitScript(probe)
    await ctx.addInitScript(page1080)
    await openTalk(page)
    return { ctx, page }
  }
  const ben = await person(process.env.GOLIVE_B!)
  const { page } = await person(process.env.GOLIVE_A!)
  await startWith(page, process.env.GOLIVE_B!, 'Callq Ben')
  let way = '', changed = 0
  await page.context().route('**/assets/live-*.js', async (route) => {
    const res = await route.fetch()
    const body = (await res.text()).replace(/\{(source:[\w$.]+\.ScreenShare)\}/g, (_, src: string) => { changed++; return `{${src}${way}}` })
    await route.fulfill({ response: res, body })
  })
  const chat = page.url()
  const bar = page.locator('.call-full')
  try {
    for (const name of ['as it is', 'one size', 'sharp low', 'sharp low', 'one size', 'as it is'] as const) {
      way = WAYS[name]
      changed = 0
      await page.goto(chat)
      await page.getByRole('button', { name: 'Video call', exact: true }).click()
      await ben.page.getByRole('alertdialog').getByRole('button', { name: 'Answer' }).click()
      for (const p of [page, ben.page]) await expect.poll(async () => { const m = await P(p); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
      expect(changed).toBe(1)
      await page.waitForTimeout(3000)
      for (let i = 0; i < 5; i++) {
        for (const p of [page, ben.page]) await clear(p)
        await bar.getByRole('button', { name: 'Share screen', exact: true }).click()
        const full = await expect.poll(async () => !!(await P(ben.page))['their screen 1920 wide'], { timeout: 15_000 }).toBe(true).then(() => true, () => false)
        const at = (await P(page))['press Share screen'], m = await P(ben.page)
        note(`${name}: seen`, m['their screen'] - at)
        note(`${name}: ${full ? 'full size' : 'NOT full size in 15 s'}`, full ? m['their screen 1920 wide'] - at : 15_000)
        if (i === 4) {
          const got = async () => ben.page.evaluate(async () => {
            const l = (window as unknown as { links: RTCPeerConnection[] }).links.filter((x) => x.connectionState !== 'closed')
            const out: { w: number; n: number; b: number; f: number; t: number }[] = []
            for (const pc of l) (await pc.getStats()).forEach((x) => { if (x.type === 'inbound-rtp' && x.kind === 'video' && x.frameWidth > 1280) out.push({ w: x.frameWidth, n: x.framesDecoded, b: x.bytesReceived, f: x.freezeCount, t: x.timestamp }) })
            return out[0]
          })
          const a = await got()
          await page.waitForTimeout(5000)
          const b = await got()
          const layers = await page.evaluate(() => (window as unknown as { links: RTCPeerConnection[] }).links.filter((x) => x.connectionState !== 'closed').flatMap((l) => l.getSenders()).filter((s) => s.track?.kind === 'video' && s.track.readyState === 'live').map((s) => s.getParameters().encodings.map((e) => `${e.rid ?? '-'} /${e.scaleResolutionDownBy} ${e.maxBitrate} ${e.maxFramerate} ${e.active}`)))
          console.log('STEADY', name, a && b ? `${b.w} wide, ${Math.round((b.n - a.n) / (b.t - a.t) * 1000)} pictures/s, ${Math.round((b.b - a.b) * 8 / (b.t - a.t))} kbit/s` : 'none', JSON.stringify(layers))
        }
        await bar.getByRole('button', { name: 'Stop sharing', exact: true }).click()
        await page.waitForTimeout(1500)
      }
      await bar.getByRole('button', { name: 'Leave', exact: true }).click()
      for (const p of [page, ben.page]) await expect(p.locator('.call-full')).toHaveCount(0)
      await page.waitForTimeout(1500)
    }
  } finally {
    report('live')
    await chrome.close()
  }
})
