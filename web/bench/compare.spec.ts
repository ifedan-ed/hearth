// Hearth's Files on the same folders, cold and warm.
// Env: HEARTH_URL, HEARTH_USER, HEARTH_PASS,
// BENCH_OUT (a JSON file the results are appended to).
import { appendFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { measure, type Result } from './measure'

const folders = ['/Photos', '/Documents']
const record = (who: string, project: string, folder: string, kind: string, r: Result) => {
  const line = JSON.stringify({ who, project, folder, kind, ...r })
  console.log(line)
  if (process.env.BENCH_OUT) appendFileSync(process.env.BENCH_OUT, line + '\n')
}

test('Hearth Files', async ({ page }, info) => {
  const base = process.env.HEARTH_URL!
  await page.goto(base + '/')
  await page.getByLabel('Username or email').fill(process.env.HEARTH_USER!)
  await page.getByLabel('Password', { exact: true }).fill(process.env.HEARTH_PASS!)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  // Signed in: the dashboard's heading (its greeting).
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  for (const folder of folders) {
    const url = `${base}/files/all${folder}`
    const ready = { selector: process.env.HEARTH_ROW ?? '[data-file-row]', min: 10 }
    await measure(page, url, ready)
    const ctx = await page.context().browser()!.newContext({ ...info.project.use, storageState: await page.context().storageState() })
    const cold = await ctx.newPage()
    record('hearth', info.project.name, folder, 'cold', await measure(cold, url, ready))
    record('hearth', info.project.name, folder, 'warm', await measure(cold, url, ready))
    await ctx.close()
  }
})
