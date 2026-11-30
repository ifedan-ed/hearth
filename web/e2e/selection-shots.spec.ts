// Scratch (not committed): before and after pictures of every list the
// selection work touches, into the orchestrator's shots folder.
// SEL_SHOTS=before|after.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { password, signIn, signedIn } from './helpers'
import { filesPerson, mailPerson, notesPerson, photosPerson, spacesPerson } from './selection-setup'

const mode = process.env.SEL_SHOTS ?? ''
test.skip(!mode, 'SEL_SHOTS not set')
const dir = `/srv/hearth-wt/orchestrator/shots/selection/${mode}`

async function snap(page: Page, info: TestInfo, name: string) {
  mkdirSync(dir, { recursive: true })
  await page.waitForLoadState('networkidle', { timeout: 5_000 }).catch(() => {})
  await page.waitForTimeout(300)
  await page.screenshot({ path: `${dir}/${info.project.name}-${name}.png` })
}

async function login(page: Page, name: string) {
  await signIn(page, name, password)
  await signedIn(page)
}

test('files', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = await filesPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/files/all/Work')
  await expect(page.getByText('report-01.txt')).toBeVisible()
  await snap(page, info, 'files-list')
  await page.getByRole('button', { name: 'Grid', exact: true }).click()
  await snap(page, info, 'files-grid')
  await page.getByRole('button', { name: 'List', exact: true }).click()
  await page.goto('/files/trash')
  await snap(page, info, 'files-trash')
})

test('photos', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const { name } = await photosPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/photos')
  await expect.poll(() => page.locator('.ph-tile').count(), { timeout: 60_000 }).toBeGreaterThan(4)
  await snap(page, info, 'photos')
})

test('mail', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { name, tag } = await mailPerson(baseURL!, info)
  await login(page, name)
  await page.goto('/mail')
  await expect(page.getByRole('option').filter({ hasText: `Selection ${tag} 8` })).toBeVisible({ timeout: 30_000 })
  await snap(page, info, 'mail')
})

test('notes', async ({ page, baseURL }, info) => {
  const { name, section } = await notesPerson(baseURL!, info)
  await login(page, name)
  await page.goto(`/notes/s/${section}`)
  await expect(page.getByText('Page 6').first()).toBeVisible()
  await snap(page, info, 'notes')
})

test('spaces', async ({ page, baseURL }, info) => {
  const s = await spacesPerson(baseURL!, info)
  await login(page, s.name)
  await page.goto(s.library)
  await expect(page.getByText('minutes-1.txt').locator('visible=true').first()).toBeVisible()
  await snap(page, info, 'spaces-library')
  await page.goto(s.list)
  await expect(page.getByText('Job 1').locator('visible=true').first()).toBeVisible()
  await snap(page, info, 'spaces-list')
})
