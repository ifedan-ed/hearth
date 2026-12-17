// Hearth's calendar on a fixed set of events
// (scripts/bench/calendar-ics.py): the week and the month
// of 2026-12-07, cold (empty cache) and warm, at desktop and phone width.
// Env: HEARTH_URL, HEARTH_USER, HEARTH_PASS,
// HEARTH_SIGNIN_URL (optional), BENCH_OUT (a JSON file the results are
// appended to).
import { appendFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { measure, type Result, type Usable } from './measure'

test.use({ timezoneId: 'Europe/Berlin', locale: 'en-GB' })

const record = (who: string, project: string, view: string, kind: string, r: Result) => {
  const line = JSON.stringify({ who, project, view, kind, ...r })
  console.log(line)
  if (process.env.BENCH_OUT) appendFileSync(process.env.BENCH_OUT, line + '\n')
}

// Usable: the view shows at least this many events.
const views: { view: string; hearth: string; hearthReady: Usable }[] = [
  { view: 'week', hearth: '/calendar/week/2026-12-07', hearthReady: { selector: '.ev', min: 15 } },
  { view: 'month', hearth: '/calendar/month/2026-12-07', hearthReady: { selector: '.ev', min: 40 } },
]

test('Hearth Calendar', async ({ page }, info) => {
  const base = process.env.HEARTH_URL!
  // Signing in may go straight to Hearth (its address must match the
  // Origin); cookies do not care about the port, so the measured pages
  // can come through the compressing proxy at HEARTH_URL.
  await page.goto((process.env.HEARTH_SIGNIN_URL ?? base) + '/')
  await page.getByLabel('Username or email').fill(process.env.HEARTH_USER!)
  await page.getByLabel('Password', { exact: true }).fill(process.env.HEARTH_PASS!)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  // Signed in: the dashboard's heading (its greeting).
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  for (const v of views) {
    await measure(page, base + v.hearth, v.hearthReady)
    const ctx = await page.context().browser()!.newContext({ ...info.project.use, storageState: await page.context().storageState() })
    const cold = await ctx.newPage()
    record('hearth', info.project.name, v.view, 'cold', await measure(cold, base + v.hearth, v.hearthReady))
    record('hearth', info.project.name, v.view, 'warm', await measure(cold, base + v.hearth, v.hearthReady))
    await ctx.close()
  }
})
