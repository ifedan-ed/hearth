// Opt-in with a disposable user and generated data only.
import { randomUUID } from 'node:crypto'
import { expect, test } from '@playwright/test'
import { account, liveOrigin, privateStep } from './account'

test.skip(process.env.GOLIVE_FILES !== '1', 'requires temporary accounts')
test.use({ trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US' })

test('Replace a file name, keep the extension and find a misspelling', async ({ page, baseURL }) => {
  const { call } = await account(page, liveOrigin(baseURL), process.env.GOLIVE_A!)
  const nonce = randomUUID()
  const file = 'Quarterly.' + nonce + '.txt'
  const renamed = 'Winter-' + nonce
  const send = await call('PUT', '/files/content?path=' + encodeURIComponent('/' + file), Buffer.from('memo'))
  if (!Number.isSafeInteger(send?.id) || send.id < 1) throw new Error('Temporary file not created')
  const current = async () => (await call('GET', '/files/by-id/' + send.id))?.path
  try {
    await privateStep('Find partial, transposed and missing letters', async () => {
      for (const term of ['quArTeR', 'quatrerly', 'quaterly']) {
        const rows = await call('GET', '/files/search?q=' + term)
        expect(rows.items.some((it: { id: number }) => it.id === send.id)).toBe(true)
      }
    })
    await privateStep('Open the row menu', async () => {
      await page.goto('/files/all')
      await page.getByRole('button', { name: 'Actions for ' + file, exact: true }).click()
      await page.getByRole('menuitem', { name: 'Rename', exact: true }).click()
    })
    await privateStep('Type over the selected stem and confirm the stored name', async () => {
      const dialog = page.getByRole('dialog', { name: 'Rename', exact: true })
      const box = dialog.getByLabel('Name', { exact: true })
      await expect(box).toBeFocused()
      await expect(box).toHaveValue(file)
      await page.keyboard.type(renamed)
      await expect(box).toHaveValue(renamed + '.txt')
      await dialog.getByRole('button', { name: 'Rename' }).click()
      await expect.poll(current).toBe('/' + renamed + '.txt')
    })
  } finally {
    const path = await current()
    if (path === '/' + file || path === '/' + renamed + '.txt') {
      await call('DELETE', '/files?path=' + encodeURIComponent(path))
    }
  }
})
