// Opt-in with a disposable user and two public reference identifiers.
// Measure browser work independently of the lookup, including while
// the navigation drawer is still closing. Keep account data out of logs.
import { expect, test } from '@playwright/test'
import { nav } from '../e2e/helpers'
import { account, liveOrigin, privateStep } from './account'

test.skip(process.env.GOLIVE_REFS !== '1', 'requires temporary accounts')
test.use({ trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US' })

test('References adds a sample list and reports a bad entry in the same paste', async ({ page, baseURL }, info) => {
  const { call } = await account(page, liveOrigin(baseURL), process.env.GOLIVE_A!)
  const library = await privateStep('Find the personal library', async () => {
    const data = await call('GET', '/references/libraries')
    const mine = data.libraries.find((l: { team?: number }) => !l.team)
    expect(mine.items).toBe(0)
    return Number(mine.id)
  })
  const d = page.getByRole('dialog', { name: 'Add references' })
  const field = d.locator('textarea').first()
  await privateStep('Open the reference form', async () => {
    await page.goto('/references/' + library)
    const trigger = (await nav(page, 'References')).getByRole('button', { name: 'Add reference', exact: true })
    await trigger.evaluate(el => el.addEventListener('click', () => {
      performance.mark('reference-click')
      function shown() {
        if (!document.querySelector('dialog[open] textarea')?.getClientRects().length) {
          requestAnimationFrame(shown)
          return
        }
        performance.measure('reference-open', 'reference-click')
      }
      requestAnimationFrame(shown)
    }, { once: true, capture: true }))
    await trigger.click()
    await expect(field).toBeVisible()
    await page.waitForFunction(() => performance.getEntriesByName('reference-open').length > 0)
  })
  const stats = await privateStep('Add two papers, identify one bad entry, read both records', async () => {
    await field.fill('31194879\n23193287\nnot-an-id')
    const pending = page.waitForResponse(r => r.url().endsWith('/identifiers') && r.request().method() === 'POST')
    const button = d.getByRole('button', { name: 'Add', exact: true })
    const start = Date.now()
    await button.click()
    const reply = await pending
    await reply.finished()
    const received = Date.now()
    expect(reply.ok()).toBe(true)
    const records = await reply.json()
    expect(records.added).toBe(2)
    expect(records.problems).toHaveLength(1)
    await expect(d.getByText(/not-an-id/)).toBeVisible()
    const painted = Date.now()
    const ids = records.ids as number[]
    expect(ids).toHaveLength(2)
    const saved: string[] = []
    for (const id of ids) {
      expect(Number.isSafeInteger(id) && id > 0).toBe(true)
      saved.push((await call('GET', '/references/items/' + id)).csl.PMID)
    }
    expect(saved.sort()).toEqual(['23193287', '31194879'])
    await d.getByRole('button', { name: 'Edit list' }).click()
    await expect(field).toHaveValue('not-an-id')
    await field.fill('')
    await d.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(d).toBeHidden()
    return { browser: info.project.name, clickToField: Math.round(await page.evaluate(() =>
      performance.getEntriesByName('reference-open')[0].duration)), submitToReply: received - start, replyToResult: painted - received }
  })
  console.log('References check ' + JSON.stringify(stats))
})
