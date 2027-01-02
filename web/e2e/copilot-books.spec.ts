// The Copilot on one long book: asked from beside a 400-page PDF open in
// the reader, "in this book" goes to that file, finds the words on page
// 377 (past the 200 pages read by meaning and by read_file), and cites
// the page, linked to the reader at that page. Runs with the stand-in
// model (E2E_COPILOT_STANDIN=1); skipped without it. Screenshots b1-b2.
import { expect, request, test, type Page } from '@playwright/test'
import { closeSteps, makeUser, openSources, openSteps, password, sendChat, shot, signIn, signedIn, unique } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model answers by rules (E2E_COPILOT_STANDIN)')

// bookPDF is a PDF of n pages of plain text; page p says so, and words[p]
// is added to it.
function bookPDF(n: number, words: Record<number, string>): Buffer {
  const objs: string[] = []
  const pageObj = (p: number) => 4 + (p - 1) * 2
  const kids = Array.from({ length: n }, (_, i) => `${pageObj(i + 1)} 0 R`)
  objs.push('<< /Type /Catalog /Pages 2 0 R >>', `<< /Type /Pages /Kids [${kids.join(' ')}] /Count ${n} >>`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>')
  for (let p = 1; p <= n; p++) {
    const lines = [`This is page ${p} of the long book.`, 'Scheduling shared laboratory instruments by hand leaves many idle.']
    if (words[p]) lines.push(words[p])
    const body = lines.map((l, j) => `BT /F1 11 Tf 50 ${780 - j * 14} Td (${l}) Tj ET`).join('\n')
    objs.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents ${pageObj(p) + 1} 0 R >>`,
      `<< /Length ${body.length} >>\nstream\n${body}\nendstream`)
  }
  let out = '%PDF-1.7\n'
  const offs: number[] = []
  objs.forEach((o, i) => { offs.push(out.length); out += `${i + 1} 0 obj\n${o}\nendobj\n` })
  const x = out.length
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => String(o).padStart(10, '0') + ' 00000 n \n').join('')
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${x}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

// person makes an account, uploads the book and signs in; the book's id.
async function person(page: Page, baseURL: string, name: string, book: Buffer) {
  await makeUser(baseURL, name, { displayName: 'Bea Books' })
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const csrf = (await (await ctx.post('/api/v1/auth/signin', { data: { login: name, password } })).json()).csrf as string
  const res = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent('/Long book.pdf')}`, { data: book, headers: { 'X-CSRF-Token': csrf } })
  expect(res.status(), await res.text()).toBe(200)
  const id = (await res.json()).id as number
  await ctx.dispose()
  await signIn(page, name, password)
  await signedIn(page)
  return id
}

test('copilot: a book open in the reader, searched on every page and cited by page', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const name = unique(info, 'bk')
  const id = await person(page, baseURL!, name, bookPDF(400, { 377: 'The zebrafish swims past the old lighthouse.' }))

  await page.goto(`/reader/${id}`)
  await page.getByRole('button', { name: 'Copilot', exact: true }).click()
  const panel = page.getByRole('complementary', { name: 'Copilot' })
  await panel.getByRole('textbox', { name: 'Ask the Copilot' }).fill("In this book, what about 'zebrafish'?")
  await sendChat(page, panel.locator('.cp-composer'))
  const log = panel.getByRole('log')
  const cite = log.getByRole('link', { name: /^Source \d+: Page 377 · Long book\.pdf$/ }).first()
  await expect(cite).toBeVisible({ timeout: 60_000 })
  await expect(cite).toHaveAttribute('href', `/reader/${id}?page=377`)
  const sheet = await openSteps(log)
  await expect(sheet.locator('.cp-step-done', { hasText: 'Searching the book for zebrafish' })).toBeVisible()
  await closeSteps(sheet)
  // Its row in the numbered list under the answer names it a page.
  await openSources(log)
  // The row's own link (Show, the folder icon after it, goes to the
  // book's file in Files).
  const source = log.getByRole('list', { name: 'Sources' }).locator('.cp-src', { hasText: /Page 377 · Long book\.pdf/ })
  await expect(log.getByRole('link', { name: 'Show Page 377 · Long book.pdf in Files' })).toHaveAttribute('href', `/files/id/${id}`)
  await expect(source).toBeVisible()
  await expect(source).toContainText(/Page\b.*·/)
  await shot(page, info, 'b1-book-answer')
  // The number opens the book at the page.
  await cite.click()
  await expect(page).toHaveURL(new RegExp(`/reader/${id}\\?page=377$`))
  await expect(page.locator('.reader-where')).toContainText('Page 377 of 400')
  await expect(page.locator('.rpdf-page[data-page="377"]')).toBeInViewport()
  await shot(page, info, 'b2-book-page')
})
