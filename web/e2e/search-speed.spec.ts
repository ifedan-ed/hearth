// The header's search, measured in the browser from made-up answers with
// fixed waits (searchmock.ts), so what differs between two builds is the
// app's own work: from the last key to the first result on screen and to
// the last, the requests of one search, and how many results already on
// screen moved while the rest arrived. Run alone (its name says speed).
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, password, signIn, signedIn, unique } from './helpers'
import { mockSearch, usual } from './searchmock'

const TERMS = ['budg', 'budge', 'budget', 'budget ', 'budge', 'budg', 'budget', 'budge', 'budget', 'budg', 'budge', 'budget']

test('the first result, the last, the requests and what moves', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const who = unique(info, 'spd')
  await makeUser(baseURL!, who)
  await signIn(page, who, password)
  await signedIn(page)
  await mockSearch(page)
  await page.goto('/files')
  if (isPhone(info)) await page.getByRole('button', { name: 'Search', exact: true }).click()
  const box = page.getByRole('combobox', { name: 'Search' })
  await box.focus()
  await page.waitForTimeout(500)
  const runs: { first: number; last: number; asked: number; moved: number }[] = []
  for (const term of TERMS) {
    // Each search starts from an empty box, so the first result is its own.
    await box.fill('')
    await page.waitForTimeout(100)
    runs.push(await page.evaluate(async (term) => {
      const w = window as unknown as { searchAsked: string[] }
      w.searchAsked.length = 0
      const input = document.querySelector<HTMLInputElement>('input[role=combobox]')!
      const start = performance.now()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, term)
      input.dispatchEvent(new Event('input', { bubbles: true }))
      let first = 0, last = 0, moved = 0, count = 0
      const at = new Map<string, number>()
      const list = () => document.getElementById('search-results')
      while (performance.now() - start < 1600) {
        await new Promise((r) => requestAnimationFrame(r))
        const top = list()?.getBoundingClientRect().top ?? 0
        const rows = [...(list()?.querySelectorAll<HTMLElement>('[role=option]') ?? [])].filter((o) => o.querySelector('svg, .avatar') && /budg/i.test(o.textContent ?? ''))
        if (rows.length && !first) first = performance.now() - start
        if (rows.length !== count) last = performance.now() - start
        count = rows.length
        for (const o of rows) {
          const key = o.textContent!, y = Math.round(o.getBoundingClientRect().top - top + (list()?.scrollTop ?? 0))
          if (at.has(key) && Math.abs(at.get(key)! - y) > 2) moved++
          at.set(key, y)
        }
      }
      return { first, last, asked: w.searchAsked.length, moved }
    }, term))
  }
  const mid = (xs: number[]) => Math.round([...xs].sort((a, b) => a - b)[Math.floor(xs.length / 2)])
  const said = { first: mid(runs.map((r) => r.first)), last: mid(runs.map((r) => r.last)), asked: mid(runs.map((r) => r.asked)), moved: mid(runs.map((r) => r.moved)) }
  console.log(`search speed, ${info.project.name}: first result ${said.first} ms, last ${said.last} ms, ${said.asked} requests a search, ${said.moved} rows moved`)
  // The pause in typing is 150 ms and the quickest answer takes 15.
  expect(said.first).toBeLessThan(150 + usual.search + 150)
})
