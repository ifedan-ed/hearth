// Two builds of Hearth side by side (scripts/bench/builds.sh): the
// dashboard and folders of 200 and 5000 files, opened in each build in
// turn, several rounds, the order swapped every round so neither build
// always goes first. Each round is a new browser profile (an empty cache),
// signed in, then: the dashboard, the folder of 200, the folder of 5000,
// as a person goes. Usable is the app's own "hearth-usable" mark from
// navigation start; requests and bytes are counted once the page settles.
// Medians are printed per build; every run goes to BENCH_OUT (JSONL).
//
//   eval "$(scripts/bench/builds.sh up f8ddf49 .)"
//   cd web && npx playwright test -c bench/playwright.config.ts bench/builds.spec.ts
import { test, type BrowserContext, type Page } from '@playwright/test'
import { appendFileSync, readFileSync } from 'node:fs'

const builds = { A: process.env.BENCH_A!, B: process.env.BENCH_B! }
const user = process.env.BENCH_USER ?? 'bench'
const rounds = Number(process.env.BENCH_ROUNDS ?? 7)

type Run = { usableMs: number; doneMs: number; requests: number; bytes: number; jsBytes: number; cssBytes: number }

// open loads a path and reads, once the network has settled, when it was
// usable and when its last request ended (the dashboard's widgets come
// after it is usable), and what it fetched.
async function open(page: Page, path: string): Promise<Run> {
  await page.goto(path, { waitUntil: 'load' })
  await page.waitForFunction(() => performance.getEntriesByName('hearth-usable').length > 0, null, { timeout: 60_000 })
  await page.waitForLoadState('networkidle').catch(() => {})
  return page.evaluate(() => {
    const res = performance.getEntriesByType('resource') as PerformanceResourceTiming[]
    const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming
    const sum = (rs: PerformanceResourceTiming[]) => rs.reduce((n, r) => n + r.encodedBodySize, 0)
    return {
      usableMs: Math.round(performance.getEntriesByName('hearth-usable')[0].startTime),
      doneMs: Math.round(Math.max(nav.responseEnd, ...res.map((r) => r.responseEnd))),
      requests: res.length + 1,
      bytes: nav.encodedBodySize + sum(res),
      jsBytes: sum(res.filter((r) => r.name.endsWith('.js'))),
      cssBytes: sum(res.filter((r) => r.name.endsWith('.css'))),
    }
  })
}

async function signIn(ctx: BrowserContext, base: string) {
  const r = await ctx.request.post(base + '/api/v1/auth/signin', {
    data: { login: user, password: readFileSync(process.env.BENCH_PASS_FILE!, 'utf8') }, headers: { Origin: base },
  })
  if (r.status() !== 200) throw new Error(`sign-in at ${base}: ${r.status()}`)
}

const median = (xs: number[]) => [...xs].sort((a, b) => a - b)[Math.floor(xs.length / 2)]

test('the two builds, side by side', async ({ browser }, info) => {
  test.setTimeout(rounds * 120_000)
  const runs: Record<string, Record<string, Run[]>> = { A: {}, B: {} }
  for (let r = 0; r < rounds; r++) {
    for (const side of (r % 2 ? ['B', 'A'] : ['A', 'B']) as ('A' | 'B')[]) {
      const base = builds[side]
      const ctx = await browser.newContext({ ...info.project.use, baseURL: base })
      await signIn(ctx, base)
      for (const [name, path] of [['dashboard', '/'], ['folder 200', '/files/all/Big200'], ['folder 5000', '/files/all/Big5000']]) {
        const page = await ctx.newPage()
        const run = await open(page, path)
        await page.close()
        ;(runs[side][name] ??= []).push(run)
        if (process.env.BENCH_OUT) appendFileSync(process.env.BENCH_OUT, JSON.stringify({ project: info.project.name, build: side, url: base, round: r, screen: name, ...run }) + '\n')
      }
      await ctx.close()
    }
  }
  for (const name of Object.keys(runs.A)) {
    const line = (side: 'A' | 'B') => {
      const rs = runs[side][name]
      const m = (k: keyof Run) => median(rs.map((x) => x[k]))
      return `${side}: usable ${m('usableMs')} ms (runs ${rs.map((x) => x.usableMs).join(' ')}), done ${m('doneMs')} ms, ${m('requests')} requests, ${m('bytes')} B (js ${m('jsBytes')}, css ${m('cssBytes')})`
    }
    console.log(`[${info.project.name}] ${name}\n  ${line('A')}\n  ${line('B')}`)
  }
})
