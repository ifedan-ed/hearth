// An opt-in check against the actual image engine with a disposable user.
// Read back the saved pixels. A centre crop can have the right dimensions.
import { randomUUID } from 'node:crypto'
import { expect, test } from '@playwright/test'
import { cornerPhoto, savedCorners } from '../e2e/picture-colours'
import { account, liveOrigin, privateStep } from './account'

test.skip(process.env.GOLIVE_FILES !== '1', 'requires GOLIVE_FILES=1 with disposable users')
test.use({ trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US' })

for (const fit of [false, true]) {
  test('save all four corners when resizing ' + (fit ? 'to a portrait box' : 'by width'), async ({ page, baseURL }) => {
    const { call } = await account(page, liveOrigin(baseURL), process.env.GOLIVE_A!)
    const name = 'corners-' + randomUUID() + '.jpg'
    const address = '?path=' + encodeURIComponent('/' + name)
    const file = await call('PUT', '/files/content' + address, await cornerPhoto(page))
    if (!Number.isSafeInteger(file?.id) || file.id <= 0) throw new Error('Temporary picture was not created')
    try {
      await privateStep('Open the generated picture', async () => {
        await page.goto('/files/all')
        await page.getByRole('link', { name, exact: true }).click()
        const viewer = page.getByRole('dialog', { name })
        await expect(viewer.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
        await viewer.getByRole('button', { name: 'Edit' }).click()
      })
      const height = fit ? 800 : 450
      await privateStep('Resize the whole picture and save', async () => {
        const editor = page.getByRole('dialog', { name: 'Edit ' + name })
        await expect(editor.getByRole('tab', { name: 'Resize' })).toHaveAttribute('aria-selected', 'true')
        await editor.getByLabel('Width (px)', { exact: true }).fill('600')
        await expect(editor.getByLabel('Height (px)', { exact: true })).toHaveValue('450')
        if (fit) {
          await editor.getByRole('checkbox', { name: 'Keep proportions' }).uncheck()
          await editor.getByLabel('Height (px)', { exact: true }).fill('800')
          await expect(editor.getByRole('radio', { name: 'Fit', exact: true })).toBeChecked()
        }
        await expect(editor.getByLabel('Result size')).toHaveText('600 × ' + height + ' px')
        await editor.getByRole('button', { name: 'Save', exact: true }).click()
        await page.getByRole('dialog', { name: 'Save', exact: true }).getByRole('button', { name: 'Replace' }).click()
        await expect(editor).toHaveCount(0, { timeout: 30_000 })
      })
      await privateStep('Read the saved dimensions and edge pixels', async () => {
        expect(await savedCorners(page, name, fit ? 175 : 0)).toEqual({
          width: 600, height, corners: ['100', '010', '001', '101'], padding: fit ? ['111', '111'] : [],
        })
      })
    } finally {
      if ((await call('GET', '/files/by-id/' + file.id))?.path === '/' + name) await call('DELETE', '/files' + address)
    }
  })
}
