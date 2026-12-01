// A highlight tapped in Library's Highlights opens its book or PDF at
// that place, and the highlight is seen at once (docs/performance.md,
// "The readers": the time from the tap to the highlight on screen). A
// 300-page PDF with the highlight on page 250, and the sample book with
// one in its last chapter; the place one was reading before is the first
// page, so a reader that opens there and then jumps would be seen.
import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { tapToSeen } from './jump'
import { bookPages, makePdf } from './pdfgen'

const fx = (n: string) => readFileSync(new URL(`./fixtures/${n}`, import.meta.url))

test('a highlight tapped in Highlights is on screen at once', async ({ page, baseURL }, info) => {
  test.setTimeout(240_000)
  const name = unique(info, 'rj')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/long.pdf', makePdf(bookPages(300)))
  const book = await uploadFile(baseURL!, name, '/book.epub', fx('book.epub'))
  const me = await api(baseURL!, name, password)
  await me.call('POST', `/reader/${pdf}/open`)
  await me.call('POST', `/reader/${book}/open`)
  const pm = await me.call('POST', `/reader/${pdf}/marks`, { anchor: { page: 250, rects: [[0.08, 0.4, 0.7, 0.415]] }, quote: 'Far in the PDF', color: 'green' }) as { id: number }
  const bm = await me.call('POST', `/reader/${book}/marks`, { anchor: { chapter: 2, start: 400, end: 440 }, quote: 'In the book', color: 'blue' }) as { id: number }
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)

  const out: Record<string, unknown> = {}
  for (const [label, quote, sel] of [['pdf', 'Far in the PDF', `.rpdf-mark[data-mark="${pm.id}"]`], ['epub', 'In the book', `mark[data-mark="${bm.id}"]`]] as const) {
    for (const run of [1, 2]) {
      await page.goto('/files/library/highlights')
      await expect(page.locator('.reader-hub li', { hasText: quote })).toBeVisible()
      // A person reads the list before tapping: the reader is readied
      // meanwhile, when the browser is idle (warm.ts).
      await page.waitForTimeout(1500)
      out[`${label}${run}`] = await tapToSeen(page, quote, sel)
      // Seen flashing: the highlight is marked as the one opened.
      if (run === 1) await shot(page, info, `reader-jump-${label}`)
    }
  }
  console.log(`highlight jump (${info.project.name}${isPhone(info) ? ', phone' : ''}):`, JSON.stringify(out))
})
