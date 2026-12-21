// Opt-in with a disposable user and generated data only. Keep the
// uploaded form, test signature and site addresses out of reports.
import { randomUUID } from 'node:crypto'
import { expect, test as base } from '@playwright/test'
import { editMultiline, editTextBox, multilinePdf, signaturePNG } from '../e2e/pdf-input'
import { canvasOf, open, tool } from '../e2e/pdfpage'
import { makePdf } from '../e2e/pdfgen'
import { account, liveOrigin, privateStep } from './account'

type Client = Awaited<ReturnType<typeof account>>
const test = base.extend<{ pdf: { put: (data: Buffer) => Promise<number>; call: Client['call'] } }>({
  pdf: [async ({ page, baseURL }, use) => {
    const { call } = await account(page, liveOrigin(baseURL), process.env.GOLIVE_A!)
    const path = '/check-' + randomUUID() + '.pdf'
    const address = '?path=' + encodeURIComponent(path)
    let id = 0
    try {
      await use({
        call,
        put: async (bytes) => {
          const file = await call('PUT', '/files/content' + address, bytes)
          if (!Number.isSafeInteger(file?.id) || file.id <= 0) throw new Error('Temporary PDF not created')
          id = file.id
          return id
        },
      })
    } finally {
      if (id && (await call('GET', '/files/by-id/' + id))?.path === path) await call('DELETE', '/files' + address)
    }
  }, { timeout: 60_000 }],
})

test.skip(process.env.GOLIVE_PDF !== '1', 'requires GOLIVE_PDF=1 with disposable accounts')
test.use({ trace: 'off', screenshot: 'off', video: 'off', locale: 'en-US' })

test('edit and reopen a multiline field after drawing', async ({ page, pdf }) => {
  const id = await pdf.put(multilinePdf())
  await privateStep('Open the temporary form', () => open(page, id))
  await privateStep('Delete characters, save and reopen the multiline field', () => editMultiline(page))
})

test('edit a text box and tick a flat page', async ({ page, pdf }) => {
  const id = await pdf.put(makePdf([{ w: 595, h: 842, lines: ['[ ] Send a copy'] }]))
  await privateStep('Open the temporary page', () => open(page, id))
  await privateStep('Edit text and use the visible delete icon', () => editTextBox(page))
  await privateStep('Save a tick as page content', async () => {
    await tool(page, 'Tick or cross')
    await page.getByRole('button', { name: 'Add a tick' }).click()
    await page.getByRole('toolbar', { name: 'Fill & Sign' }).getByRole('button', { name: 'Done' }).click()
    await expect.poll(async () => (await pdf.call('GET', `/pdf/${id}/images?page=1`)).images?.length).toBe(1)
    await open(page, id)
    await expect(page.locator('.pdf-overlay .pdf-shape.placed')).toHaveCount(0)
  })
})

test('sign and read the saved second page', async ({ page, pdf }) => {
  const id = await pdf.put(makePdf([{ w: 595, h: 842, lines: ['Signature on page two'] }, { w: 595, h: 842, lines: [] }]))
  const { marks } = await pdf.call('GET', '/signing/marks')
  if (marks?.length) throw new Error('Use a new account without signatures')
  const mark = await pdf.call('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
  if (!Number.isSafeInteger(mark?.id) || mark.id <= 0) throw new Error('Could not create temporary signature')
  try {
    await privateStep('Place the test signature on page two', async () => {
      await open(page, id)
      const phone = page.viewportSize()!.width < 1024
      if (phone) await tool(page, 'Sign')
      else await page.getByRole('link', { name: 'Sign', exact: true }).click()
      const second = page.getByTestId('page-2')
      if (phone) await second.tap()
      else await second.click()
      const saved = page.waitForResponse('**/api/v1/signing/sign')
      await page.getByRole('button', { name: 'Sign', exact: true }).click()
      const result = await (await saved).json()
      expect(result.fileId === id && result.level === 'picture').toBe(true)
    })
    await privateStep('Read the saved signature without leaving the PDF', async () => {
      await expect(page).toHaveURL(new RegExp(`/pdf/${id}\\?page=2$`))
      const signed = page.locator(canvasOf(2)).first()
      await expect(signed).toBeInViewport()
      await expect.poll(() => signed.evaluate((el: HTMLCanvasElement) => {
        if (!el.width || !el.height) return false
        const data = el.getContext('2d')!.getImageData(0, 0, el.width, el.height).data
        for (let i = 0; i < data.length; i += 4) {
          if (data[i + 3] > 200 && data[i] < 100 && data[i + 1] < 110 && data[i + 2] < 150) return true
        }
        return false
      })).toBe(true)
    })
  } finally {
    await pdf.call('DELETE', '/signing/marks/' + mark.id)
  }
})
