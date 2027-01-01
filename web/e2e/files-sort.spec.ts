// Sorting by the column heads: a folder, Favourites and a tag, each kept
// through a reload; on a phone the heads stand over the list too.
import { expect, test } from '@playwright/test'
import { api, makeUser, password, shot, signedIn, signIn, unique } from './helpers'

test.setTimeout(120_000)

test('folders, favourites and tagged files sort by name, size and date', async ({ page, baseURL }, info) => {
  const who = unique(info, 'fsort')
  await makeUser(baseURL!, who)
  const a = await api(baseURL!, who, password)
  for (const p of ['/Zebra', '/Apple', '/Mango']) await a.call('POST', '/files/folder', { path: p })
  // The folders' sizes, and the order of adding, differ from the names'.
  for (const [p, n] of [['/Zebra/in.txt', 10], ['/Apple/in.txt', 3000], ['/Mango/in.txt', 200], ['/small.txt', 5], ['/big.txt', 4000]] as const) {
    await a.raw('PUT', `/files/content?path=${encodeURIComponent(p)}`, Buffer.alloc(n, 'x'), 'text/plain')
  }
  const mine = ['/Zebra', '/big.txt', '/Apple', '/small.txt', '/Mango']
  for (const p of mine) {
    await a.call('PUT', '/files/favourite', { path: p, on: true })
    await a.call('PUT', '/files/tags', { path: p, tag: 'trip', on: true })
  }
  const tag = (await a.call('GET', '/tags')).tags[0].id
  await signIn(page, who, password)
  await signedIn(page)

  const names = () => page.locator('.files-main .flist [data-sel-index] .fname > a').allTextContents()
  const order = (want: string[]) => expect.poll(async () => (await names()).filter((n) => want.includes(n))).toEqual(want)
  for (const at of ['/files', '/files/favourites', `/files/tags/${tag}`]) {
    await page.goto(at)
    await order(['Apple', 'Mango', 'Zebra', 'big.txt', 'small.txt'])
    await page.getByRole('button', { name: 'Sort by name' }).click()
    await order(['Zebra', 'Mango', 'Apple', 'small.txt', 'big.txt'])
    await page.getByRole('button', { name: 'Sort by size' }).click()
    await order(['Zebra', 'Mango', 'Apple', 'small.txt', 'big.txt'])
    await page.getByRole('button', { name: 'Sort by size' }).click()
    await order(['Apple', 'Mango', 'Zebra', 'big.txt', 'small.txt'])
    await shot(page, info, `files-sort-${at.split('/')[2] ?? 'folder'}`)
    await page.reload()
    await expect(page.getByRole('button', { name: 'Sort by size' })).toContainText('↓')
    await order(['Apple', 'Mango', 'Zebra', 'big.txt', 'small.txt'])
    await page.getByRole('button', { name: 'Sort by date' }).click()
    await expect(page.getByRole('button', { name: 'Sort by date' })).toContainText('↑')
  }
  await a.dispose()
})
