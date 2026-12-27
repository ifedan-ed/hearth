// Save as a copy in the PDF editor (Maintainer, 2026-12-27): what is on screen
// and not saved goes into "name (copy).pdf" next to the PDF, which stays as
// it was with its versions, and the work goes on in the copy. Beside Save
// on a desktop, under More on a phone. Pictures go to
// screenshots/pdf-save-copy.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { makeUser, unique } from './helpers'
import { open, person, session, tool } from './pdfpage'

test.setTimeout(180_000)

const wide = (page: Page) => page.viewportSize()!.width >= 1024
const input = (page: Page, name: string) => page.locator(`.annotationLayer [name="${name}"]`)
const look = (page: Page, info: TestInfo, name: string) => page.screenshot({ path: `screenshots/pdf-save-copy/${info.project.name}-${name}.png` })

type Files = Awaited<ReturnType<typeof session>>

// form makes a PDF of two text fields, First and Second.
async function form(s: Files, folder: string) {
  const made = await s.json('POST', '/pdf/new', { folder, name: 'Form', from: 'text', text: 'Two answers' })
  const { etag } = await s.json('GET', `/pdf/${made.id}`)
  const field = (n: string, y: number) => ({ op: 'add_field', page: 1, type: 'text', name: n, rect: [72, y, 272, y + 24] })
  await s.json('POST', `/pdf/${made.id}/edit`, { etag, ops: [field('First', 140), field('Second', 200)] })
  return made.id as number
}

const values = async (s: Files, id: number) => Object.fromEntries(((await s.json('GET', `/pdf/${id}/fields`)).fields as { name: string; value: unknown }[]).map((f) => [f.name, f.value]))

// saveCopy chooses Save as a copy and answers the copy, once it is open.
async function saveCopy(page: Page, from: number, name: string) {
  if (wide(page)) {
    await page.getByRole('button', { name: 'Save options' }).click()
    await page.getByRole('menuitem', { name: 'Save as a copy' }).click()
  } else await tool(page, 'Save as a copy')
  await expect(page.getByText(`Saved as ${name}`, { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(page).toHaveURL(new RegExp(`/pdf/(?!${from}$)\\d+$`))
  return Number(new URL(page.url()).pathname.split('/')[2])
}

test('answers and a mark not saved go into a copy, and the work goes on there', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfsavecopy')
  await s.json('POST', '/files/folder', { path: '/Forms' })
  const id = await form(s, '/Forms')
  const before = await s.raw('/Forms/Form.pdf')
  const had = await s.versions('/Forms/Form.pdf')
  await page.goto('/files/all/Forms')
  await page.getByRole('link', { name: 'Form.pdf', exact: true }).click()
  await expect(input(page, 'First')).toBeVisible({ timeout: 30_000 })
  await input(page, 'First').fill('one')
  await tool(page, 'Tick or cross')
  await page.getByRole('button', { name: 'Add a tick' }).click()
  await expect(page.locator('.pdf-overlay .pdf-shape.placed')).toHaveCount(1)
  // Where it is offered, light and dark.
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    if (wide(page)) await page.getByRole('button', { name: 'Save options' }).click()
    else await page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'More', exact: true }).click()
    const item = page.getByRole(wide(page) ? 'menuitem' : 'button', { name: 'Save as a copy' })
    await expect(item).toBeVisible()
    if (!wide(page)) expect((await item.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    await look(page, info, `menu-${scheme}`)
    await page.keyboard.press('Escape')
    await expect(item).toBeHidden()
  }
  await page.emulateMedia({ colorScheme: 'light' })

  const copy = await saveCopy(page, id, 'Form (copy).pdf')
  await look(page, info, 'saved')
  await expect(page.getByText('Saved', { exact: true })).toHaveCount(0)
  await expect(input(page, 'First')).toHaveValue('one', { timeout: 30_000 })
  await expect(page.locator('.pdf-overlay .pdf-shape.placed')).toHaveCount(0)
  expect(await values(s, copy)).toMatchObject({ First: 'one' })
  expect((await s.raw('/Forms/Form.pdf')).equals(before), 'the original is untouched').toBe(true)
  expect(await s.versions('/Forms/Form.pdf')).toBe(had)

  // On in the copy: another answer, held by the question on leaving.
  await input(page, 'Second').fill('two')
  await page.goBack()
  const ask = page.getByRole('dialog')
  await expect(ask).toBeVisible()
  await ask.getByRole('button', { name: 'Cancel' }).click()
  await expect(page).toHaveURL(new RegExp(`/pdf/${copy}$`))
  await expect(input(page, 'Second')).toHaveValue('two')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect.poll(() => values(s, copy), { timeout: 30_000 }).toMatchObject({ First: 'one', Second: 'two' })
  expect((await s.raw('/Forms/Form.pdf')).equals(before)).toBe(true)
  // Back is where the original was opened from.
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled({ timeout: 30_000 })
  await page.goBack()
  await expect(page).toHaveURL(/\/files\/all\/Forms$/)
})

test('a copy with nothing waiting, then a second one', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfplaincopy')
  const id = await form(s, '/')
  const before = await s.raw('/Form.pdf')
  await open(page, id)
  await saveCopy(page, id, 'Form (copy).pdf')
  expect((await s.raw('/Form (copy).pdf')).equals(before)).toBe(true)
  await open(page, id)
  await input(page, 'First').fill('again')
  const second = await saveCopy(page, id, 'Form (copy) (2).pdf')
  expect(await values(s, second)).toMatchObject({ First: 'again' })
  expect((await s.raw('/Form.pdf')).equals(before)).toBe(true)
})

test('a form one may only read is filled in to a copy, where one can be made', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'pdfreadcopy')
  const { user } = await s.json('GET', '/auth/me')
  const name = unique(info, 'pdfreadowner')
  await makeUser(baseURL!, name)
  const owner = await session(baseURL!, name)
  const id = await form(owner, '/')
  const before = await owner.raw('/Form.pdf')
  // The one file to read, added to one's own Files: the copy goes there.
  const share = await owner.json('POST', '/shares', { path: '/Form.pdf', type: 'user', withId: user.id, permissions: 1 })
  await s.json('POST', `/shares/${share.id}/place`)
  await open(page, id)
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0)
  await input(page, 'First').fill('mine')
  if (wide(page)) await page.getByRole('button', { name: 'Save as a copy', exact: true }).click()
  else await tool(page, 'Save as a copy')
  await expect(page.getByText('Saved as Form (copy).pdf', { exact: true })).toBeVisible({ timeout: 30_000 })
  const copy = Number(new URL(page.url()).pathname.split('/')[2])
  expect(await values(s, copy)).toMatchObject({ First: 'mine' })
  expect((await owner.raw('/Form.pdf')).equals(before)).toBe(true)

  // In a folder one may add to and not change: not offered.
  await owner.json('POST', '/files/folder', { path: '/Forms' })
  const other = await form(owner, '/Forms')
  const folder = await owner.json('POST', '/shares', { path: '/Forms', type: 'user', withId: user.id, permissions: 5 })
  await s.json('POST', `/shares/${folder.id}/place`)
  await open(page, other)
  if (wide(page)) await expect(page.getByRole('button', { name: /^Save/ })).toHaveCount(0)
  else {
    await page.getByRole('toolbar', { name: 'PDF tools' }).getByRole('button', { name: 'More', exact: true }).click()
    await expect(page.getByRole('group', { name: 'More' }).getByRole('button', { name: 'Search', exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Save as a copy' })).toHaveCount(0)
  }
})
