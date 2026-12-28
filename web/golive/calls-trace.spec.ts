// Where a call's connection spends its time on a running Hearth, over the
// real line (its sound and pictures travel it too, unlike the test
// machine's calls): each step of the signalling, ICE and DTLS from the
// press on Answer, in eight calls between the two temporary accounts of
// calls-speed.spec.ts, run the same way. One TRACE line a call.
import { chromium, expect, test } from '@playwright/test'
import { chromeArgs, openTalk, startWith } from '../e2e/calls'
import { clear, note, P, probe, report, voice, when } from '../e2e/calls-probe'
import { signIn, signedIn } from '../e2e/helpers'

test('the connection of a call, step by step, live', async ({ browserName }) => {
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
try {
    for (let i = 0; i < 8; i++) {
      await clear(page)
      await clear(ben.page)
      await page.getByRole('button', { name: 'Video call', exact: true }).click()
      const ring = ben.page.getByRole('alertdialog')
      await expect(ring).toBeVisible()
      await when(page, 'button', 'Mute')
      await page.waitForTimeout(1000)
      await ring.getByRole('button', { name: 'Answer' }).click()
      for (const p of [page, ben.page]) await expect.poll(async () => { const m = await P(p); return !!m.sound && !!m['their picture'] }, { timeout: 30_000 }).toBe(true)
      for (const [who, p, press] of [['caller', page, 'press Video call'], ['answerer', ben.page, 'press Answer']] as const) {
        const m = await P(p), at = m[press]
        const steps = Object.entries(m).filter(([k]) => !/^press/.test(k)).map(([k, t]) => [k.replace(/link \d/, 'link'), Math.round(t - at)] as const).sort((a, b) => a[1] - b[1])
        console.log('TRACE', i, who, steps.map(([k, t]) => `${k} ${t}`).join(' | '))
        if (i) for (const [k, t] of steps) note(`${who}, ${k}`, t)
      }
      await page.locator('.call-full').getByRole('button', { name: 'Leave', exact: true }).click()
      for (const p of [page, ben.page]) await expect(p.locator('.call-full')).toHaveCount(0)
      await page.waitForTimeout(1500)
    }
  } finally {
    report('live')
    await chrome.close()
  }
})
