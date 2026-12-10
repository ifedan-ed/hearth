// A form signed, then completed in the PDF workspace (Maintainer, 2026-12-10:
// after signing a journal's authors' form, can the other authors' names
// and degrees still be added?). A made-up form with fields for two
// authors and a signature field for the first, signed with Hearth's
// certificate; then, in the workspace, the second author's name typed
// into the form's own field and saved, and a third author written with
// the Text box tool (a comment) on a line that has no field and saved.
// After each the signature is still valid, the change one it permits by
// Hearth's own check (Acrobat's rules: form fill, then comments; pyHanko
// holds an approval signature to form filling: signing_after_test.go). Pictures go to
// screenshots/signing-after. Needs the PDF engine.
import { writeFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { watchPolicy } from './helpers'
import { clickAt, open, person, tool } from './pdfpage'

test.setTimeout(180_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

const shots = 'screenshots/signing-after'

test('a signed form completed in the workspace keeps its signature', async ({ page, baseURL }, info) => {
  test.skip(page.viewportSize()!.width < 1024, 'desktop editing')
  const s = await person(page, info, baseURL!, 'safter')
  // A drawn signature (a few strokes) and Hearth's certificate.
  const png = await page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 300; c.height = 90
    const x = c.getContext('2d')!
    x.strokeStyle = '#1e2a5a'; x.lineWidth = 4
    x.beginPath(); x.moveTo(10, 60)
    for (let i = 1; i < 12; i++) x.lineTo(10 + i * 24, i % 2 ? 25 : 65)
    x.stroke()
    return c.toDataURL('image/png').split(',')[1]
  })
  await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png })
  await s.json('POST', '/signing/certificates/hearth')
  await s.json('POST', '/files/folder', { path: '/Forms' })
  const made = await s.json('POST', '/pdf/new', { folder: '/Forms', name: 'Authors', from: 'text',
    text: "Authors' statement (made up)\n\nAuthor 1 name, degree, signature\n\nAuthor 2 name\n\nAuthor 3 name, degree" })
  const id = made.id as number
  const etag = (await s.json('GET', `/pdf/${id}`)).etag as string
  await s.json('POST', `/pdf/${id}/edit`, { etag, ops: [
    { op: 'add_field', page: 1, type: 'text', rect: [60, 150, 220, 170], name: 'Name1' },
    { op: 'add_field', page: 1, type: 'signature', rect: [330, 140, 520, 180], name: 'Signature1' },
    { op: 'add_field', page: 1, type: 'text', rect: [60, 210, 220, 230], name: 'Name2' },
  ] })
  await s.json('POST', '/signing/sign', { fileId: id, certificate: 'hearth', field: 'Signature1', box: { page: 1, x: 330, y: 140, w: 190, h: 40 } })
  const verdict = async () => {
    const v = await s.json('GET', `/signing/verify?file=${id}`)
    const sig = v.signatures.find((x: { field: string }) => x.field === 'Signature1')
    return `${sig.status} ${sig.modification} ${(sig.changes ?? []).join(',')}`
  }
  expect(await verdict()).toMatch(/^valid /)

  // 1. The second author's name in the form's own field, then Save.
  await open(page, id)
  const field = page.locator('.annotationLayer [name="Name2"]')
  await expect(field).toBeVisible({ timeout: 30_000 })
  await field.fill('Ada Example, MBBS')
  const save = page.getByRole('button', { name: 'Save', exact: true })
  await save.click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  const filled = await verdict()
  expect(filled, 'after filling a field').toMatch(/^valid allowed .*form fill/)
  await page.screenshot({ path: `${shots}/${info.project.name}-1-filled.png` })

  // 2. A third author with the Text box tool, on a line with no field.
  await open(page, id)
  await tool(page, 'Text box')
  await clickAt(page, 1, 0.1, 0.34)
  await page.keyboard.type('Ben Example, MD')
  await page.keyboard.press('Escape')
  await save.click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible({ timeout: 30_000 })
  const typed = await verdict()
  expect(typed, 'after a text box').toMatch(/^valid allowed .*comments/)
  await open(page, id)
  await page.screenshot({ path: `${shots}/${info.project.name}-2-text-box.png` })
  // The file, for pdfsig and pyHanko outside the test.
  writeFileSync(info.outputPath('authors-signed-completed.pdf'), await s.raw('/Forms/Authors.pdf'))
  info.annotations.push({ type: 'verdicts', description: `filled: ${filled}; text box: ${typed}` })
})
