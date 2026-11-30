// The reader's Look up (Lookup.tsx; docs/design.md, "The reader's Look
// up"), in a PDF and a book, at desktop, phone and iPhone (WebKit): a
// selected word's definitions with their part of speech and an example,
// its words in Spanish or French from the dictionaries, the language
// kept for the person; a phrase translated by the translation server,
// streamed under a spinner; a popover by the selection on a computer and
// a sheet from the bottom on a phone, inside the window with 44 px
// targets on touch; its code fetched only when Look up is pointed at or
// pressed. The test server has made-up dictionaries
// (internal/dict/testdata) and a LibreTranslate stand-in that tags each
// text with its target (scripts/standin-translate).
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique, uploadFile } from './helpers'
import { bookPages, makePdf } from './pdfgen'

const fx = (n: string) => fileURLToPath(new URL(`fixtures/${n}`, import.meta.url))

// selectWords selects words in the first text that holds them, brought
// to the middle of the screen first, as a drag would.
async function selectWords(page: Page, root: string, words: string) {
  await page.evaluate(([sel, w]) => {
    const walk = document.createTreeWalker(document.querySelector(sel)!, NodeFilter.SHOW_TEXT)
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      const at = (n as Text).data.indexOf(w)
      if (at < 0) continue
      const r = document.createRange()
      r.setStart(n, at)
      r.setEnd(n, at + w.length)
      const box = r.getBoundingClientRect()
      if (box.top >= 120 && box.bottom <= innerHeight - 60) return
      // The scrolling column it is in.
      let el: HTMLElement | null = n.parentElement
      while (el && !(el.scrollHeight > el.clientHeight && /auto|scroll/.test(getComputedStyle(el).overflowY))) el = el.parentElement
      ;(el ?? document.scrollingElement!).scrollBy(0, box.top - innerHeight / 2)
      return
    }
  }, [root, words] as const)
  await page.waitForTimeout(300)
  await page.evaluate(([sel, w]) => {
    const walk = document.createTreeWalker(document.querySelector(sel)!, NodeFilter.SHOW_TEXT)
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      const t = n as Text
      const at = t.data.indexOf(w)
      if (at < 0) continue
      const r = document.createRange()
      r.setStart(t, at)
      r.setEnd(t, at + w.length)
      getSelection()!.removeAllRanges()
      getSelection()!.addRange(r)
      return
    }
    throw new Error(`"${w}" is not on screen`)
  }, [root, words] as const)
}

test('Look up: a word, its translation kept, a phrase streamed', async ({ page, baseURL, browserName }, info) => {
  const name = unique(info, 'lk')
  await makeUser(baseURL!, name)
  const pdf = await uploadFile(baseURL!, name, '/plain.pdf', makePdf(bookPages(2)))
  const book = await uploadFile(baseURL!, name, '/book.epub', readFileSync(fx('book.epub')))
  if (browserName === 'chromium') await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  await signIn(page, name, password)
  await signedIn(page)
  const phone = isPhone(info)
  const touch = await page.evaluate(() => matchMedia('(pointer: coarse)').matches)
  const chunk: string[] = []
  page.on('request', (r) => { if (/\/Lookup-[^/]*\.js$/.test(r.url())) chunk.push(r.url()) })

  await page.goto(`/reader/${pdf}`)
  const layer = '.rpdf-page[data-page="1"] .textLayer'
  await expect(page.locator(`${layer} span`).first()).toBeVisible()
  await selectWords(page, layer, 'dog')
  const bar = page.getByRole('toolbar', { name: 'Highlight' })
  await expect(bar.getByRole('button', { name: 'Look up' })).toBeVisible()
  // Nothing of Look up is fetched with the reader or a selection.
  expect(chunk).toEqual([])
  await bar.getByRole('button', { name: 'Look up' }).click()
  const look = page.getByRole('dialog', { name: 'Look up' })
  await expect(look).toBeVisible()
  expect(chunk.length).toBe(1)
  await expect(bar).toBeHidden()

  // The word, its senses by part of speech with an example, then its
  // words in Spanish (the first choice) by sense.
  await expect(look.locator('.reader-lookup-word')).toHaveText('dog')
  await expect(look.getByRole('region', { name: 'noun' }).locator('li').first()).toContainText('a domesticated animal of the wolf family')
  await expect(look.getByRole('region', { name: 'noun' }).locator('q').first()).toHaveText('the dog barked at the gate')
  await expect(look.getByRole('region', { name: 'verb' })).toBeVisible()
  const into = look.getByRole('radiogroup', { name: 'Translate into' })
  await expect(into.getByRole('radio', { name: 'Spanish' })).toHaveAttribute('aria-checked', 'true')
  await expect(look.locator('.reader-lookup-words li').first()).toContainText('perro, can')
  await expect(look.locator('.reader-lookup-words li').first()).toContainText('noun · animal')
  await expect(look.locator('.reader-lookup-source')).toHaveText('Open English WordNet · Wiktionary')

  // Where it is: inside the window; a sheet from the bottom on a phone,
  // by the selection on a computer; 44 px targets on touch.
  const vp = page.viewportSize()!
  const box = (await look.boundingBox())!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(vp.width + 1)
  expect(box.y).toBeGreaterThanOrEqual(0)
  if (phone) {
    expect(Math.round(box.y + box.height)).toBe(vp.height)
    expect(box.width).toBe(vp.width)
  } else {
    expect(box.y + box.height).toBeLessThanOrEqual(vp.height)
    expect(box.width).toBeLessThanOrEqual(360)
  }
  if (touch) for (const b of await look.getByRole('button').all()) expect((await b.boundingBox())!.height, await b.getAttribute('aria-label') ?? await b.textContent() ?? '').toBeGreaterThanOrEqual(44)
  await shot(page, info, 'reader-lookup-1-word')

  // French: the words change at once, and the choice is kept for the
  // person, on every device.
  await into.getByRole('radio', { name: 'French' }).click()
  await expect(look.locator('.reader-lookup-words li').first()).toContainText('chien')
  await expect(into.getByRole('radio', { name: 'French' })).toHaveAttribute('aria-checked', 'true')
  const me = await api(baseURL!, name, password)
  await expect.poll(async () => (await me.call('GET', '/me/reader')).translateTo).toBe('fr')
  await look.getByRole('button', { name: 'Copy translation' }).click()
  await expect(page.locator('.toast').last()).toHaveText(/Copied|Not copied/)
  if (browserName === 'chromium') expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('chien')
  await shot(page, info, 'reader-lookup-2-french')
  await look.getByRole('button', { name: 'Close' }).click()
  await expect(look).toBeHidden()

  // A phrase: no definitions; the translation server's answer, streamed
  // (the stand-in answers a quarter second late) under a spinner.
  await selectWords(page, layer, 'the quick brown fox jumps over the lazy dog.')
  await bar.getByRole('button', { name: 'Look up' }).click()
  await expect(look.getByRole('status', { name: 'Loading' })).toBeVisible()
  await expect(look.locator('.reader-lookup-machine p')).toHaveText('[fr<auto] the quick brown fox jumps over the lazy dog.')
  await expect(look.getByRole('status', { name: 'Loading' })).toHaveCount(0)
  await expect(look.locator('.reader-lookup-senses')).toHaveCount(0)
  await expect(look.locator('.reader-lookup-source')).toHaveText('LibreTranslate')
  await shot(page, info, 'reader-lookup-3-phrase')
  if (!touch) {
    await page.keyboard.press('Escape')
    await expect(look).toBeHidden()
  } else {
    await look.getByRole('button', { name: 'Close' }).click()
  }

  // A book: an inflected word finds its headword; English is not
  // offered for an English book; French is still the choice.
  await page.goto(`/reader/${book}?chapter=2`)
  await expect(page.locator('.reader-page.epub p').first()).toBeVisible()
  await selectWords(page, '.reader-page.epub', 'difficulties')
  await bar.getByRole('button', { name: 'Look up' }).click()
  await expect(look.locator('.reader-lookup-word')).toHaveText('difficulty')
  await expect(look.getByRole('region', { name: 'noun' })).toContainText('something hard to do')
  await expect(into.getByRole('radio')).toHaveText(['Spanish', 'French'])
  await expect(into.getByRole('radio', { name: 'French' })).toHaveAttribute('aria-checked', 'true')
  // No dictionary translation: the translation server's, for the word,
  // from the book's language.
  await expect(look.locator('.reader-lookup-machine p')).toHaveText('[fr<en] difficulties')
  await shot(page, info, 'reader-lookup-4-book')
  // A press outside closes it.
  await page.locator('.reader-title').click()
  await expect(look).toBeHidden()
  await me.dispose()
})
