// Where the time goes from the press on Share screen to the other seeing it,
// on a running Hearth over the real line: eight shares in one call between
// the two temporary accounts of calls-speed.spec.ts, run the same way. The
// picker answers at once (calls-probe.ts). One TRACE line a side and share.
import { chromium, expect, test } from '@playwright/test'
import { chromeArgs, openTalk, startWith } from '../e2e/calls'
import { clear, note, P, probe, report, voice, watchVideo, when } from '../e2e/calls-probe'
import { signIn, signedIn } from '../e2e/helpers'

test('sharing a screen, step by step, live', async ({ browserName }) => {
  test.skip(browserName !== 'chromium', 'the desktop project only')
  test.setTimeout(300_000)
  const chrome = await chromium.launch({ args: [...chromeArgs, `--use-file-for-fake-audio-capture=${voice()}`] })
  const person = async (login: string) => {
    const ctx = await chrome.newContext({ baseURL: process.env.E2E_BASE_URL, viewport: { width: 1440, height: 900 }, permissions: ['camera', 'microphone'] })
    const page = await ctx.newPage()
    await signIn(page, login, process.env.GOLIVE_PASSWORD!)
    await signedIn(page)
    await ctx.addInitScript(() => { (window as unknown as { traced: boolean }).traced = true })
    await ctx.addInitScript(probe)
    await openTalk(page)
    return { ctx, page }
  }
  const ben = await person(process.env.GOLIVE_B!)
  const { page } = await person(process.env.GOLIVE_A!)
  await startWith(page, process.env.GOLIVE_B!, 'Callq Ben')
  const bar = page.locator('.call-full')
  try {
    await page.getByRole('button', { name: 'Video call', exact: true }).click()
    await ben.page.getByRole('alertdialog').getByRole('button', { name: 'Answer' }).click()
    for (const p of [page, ben.page]) await expect.poll(async () => { const m = await P(p); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
    await page.waitForTimeout(3000)
    for (let i = 0; i < 8; i++) {
      for (const p of [page, ben.page]) { await clear(p); if (i % 2 === 0) await watchVideo(p) }
      await bar.getByRole('button', { name: 'Share screen', exact: true }).click()
      await expect.poll(async () => !!(await P(ben.page))['their screen'], { timeout: 20_000 }).toBe(true)
      await expect.poll(async () => !!(await P(ben.page))['their screen 1280 wide'], { timeout: 15_000 }).toBe(true)
      const a = await P(page), at = a['press Share screen']
      // How busy each page is, and what of earlier shares it still holds.
      for (const [who, p] of [['sharer', page], ['other', ben.page]] as const) {
        const held = await p.evaluate(async () => {
          let late = 0
          for (let n = 0; n < 50; n++) { const t = performance.now(); await new Promise((d) => setTimeout(d, 10)); late = Math.max(late, performance.now() - t - 10) }
          const links = (window as unknown as { links: RTCPeerConnection[] }).links.filter((l) => l.connectionState !== 'closed')
          return { late: Math.round(late), links: links.length, transceivers: links.map((l) => l.getTransceivers().length), sending: links.map((l) => l.getSenders().filter((x) => x.track?.readyState === 'live').length), sdp: links.map((l) => l.localDescription?.sdp.length) }
        })
        console.log('HELD', i, i % 2 ? 'unwatched' : 'watched', who, JSON.stringify(held))
      }
      for (const [who, m] of [['sharer', a], ['other', await P(ben.page)]] as const) {
        const steps = Object.entries(m).filter(([k]) => !/^press|^sound|^controls|^call shown|picture$/.test(k)).map(([k, t]) => [k, Math.round(t - at)] as const).sort((x, y) => x[1] - y[1])
        console.log('TRACE', i, who, steps.map(([k, t]) => `${k} ${t}`).join(' | '))
        if (i) for (const [k, t] of steps) note(`${who}, ${k}`, t)
      }
      await when(page, 'button', 'Stop sharing')
      await bar.getByRole('button', { name: 'Stop sharing', exact: true }).click()
      await page.waitForTimeout(4500)
    }
    await bar.getByRole('button', { name: 'Leave', exact: true }).click()
  } finally {
    report('live')
    await chrome.close()
  }
})
