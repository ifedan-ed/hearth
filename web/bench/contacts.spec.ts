// The reference server's contacts and Hearth's Contacts on the same 1000 cards
// (scripts/bench/contacts.py): time to a usable list, cold and warm, and
// how long a search takes to narrow the list to one person.
// Env as compare.spec.ts (REF_URL, REF_USER, REF_PASS, HEARTH_URL,
// HEARTH_USER, HEARTH_PASS, BENCH_OUT).
import { appendFileSync } from 'node:fs'
import { expect, test, type Page } from '@playwright/test'
import { measure, type Result } from './measure'

const record = (who: string, project: string, kind: string, r: Partial<Result> & Record<string, number>) => {
  const line = JSON.stringify({ who, project, what: 'contacts', kind, ...r })
  console.log(line)
  if (process.env.BENCH_OUT) appendFileSync(process.env.BENCH_OUT, line + '\n')
}

// searchMs types a query and times until the list is narrowed to a few
// rows with the person sought among them (other cards may share the
// number in a phone or address).
async function searchMs(page: Page, box: string, row: string, q: string): Promise<number> {
  await page.locator(box).first().click()
  const start = await page.evaluate(() => performance.now())
  await page.locator(box).first().fill(q)
  const end = await page.waitForFunction(({ r, q }: { r: string; q: string }) => {
    const rows = [...document.querySelectorAll(r)]
    return rows.length > 0 && rows.length <= 5 && rows.some((x) => x.textContent?.includes(q)) && performance.now()
  }, { r: row, q },
    { timeout: 30_000, polling: 16 }).then((h) => h.jsonValue() as Promise<number>)
  return Math.round(end - start)
}

const query = 'Dijkstra 642'

test('Reference contacts', async ({ page }, info) => {
  const base = process.env.REF_URL!
  await page.goto(base + '/login')
  await page.locator('#user').fill(process.env.REF_USER!)
  await page.locator('#password').fill(process.env.REF_PASS!)
  await page.locator('button[type=submit]').click()
  await page.waitForURL(/apps\//, { timeout: 60_000 })
  const url = base + '/apps/contacts'
  const ready = { selector: '.contacts-list__item-wrapper', min: 10 }
  await measure(page, url, ready)
  const ctx = await page.context().browser()!.newContext({ ...info.project.use, storageState: await page.context().storageState() })
  const p = await ctx.newPage()
  record('reference', info.project.name, 'cold', { ...(await measure(p, url, ready)) })
  record('reference', info.project.name, 'warm', { ...(await measure(p, url, ready)) })
  record('reference', info.project.name, 'search', { searchMs: await searchMs(p, 'input[placeholder^="Search contacts"]:visible', '.contacts-list__item-wrapper', query) })
  await ctx.close()
  expect(true).toBe(true)
})

test('Hearth Contacts', async ({ page }, info) => {
  const base = process.env.HEARTH_URL!
  await page.goto(base + '/')
  await page.getByLabel('Username or email').fill(process.env.HEARTH_USER!)
  await page.getByLabel('Password', { exact: true }).fill(process.env.HEARTH_PASS!)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  // Signed in: the dashboard's heading (its greeting).
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  const url = base + '/contacts'
  const ready = { selector: '.crow', min: 10 }
  await measure(page, url, ready)
  const ctx = await page.context().browser()!.newContext({ ...info.project.use, storageState: await page.context().storageState() })
  const p = await ctx.newPage()
  record('hearth', info.project.name, 'cold', { ...(await measure(p, url, ready)) })
  record('hearth', info.project.name, 'warm', { ...(await measure(p, url, ready)) })
  record('hearth', info.project.name, 'search', { searchMs: await searchMs(p, 'input[aria-label="Search contacts"]', '.crow', query) })
  await ctx.close()
})
