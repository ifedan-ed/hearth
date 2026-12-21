// Shared by the isolated and live checks. Use only a newly created PDF.
import { expect, type Page } from '@playwright/test'
import { makeTickForm } from './pdfgen'
import { inView, pageBox, tool } from './pdfpage'

export function multilinePdf() {
  // Give one synthetic text widget the Multiline and Required flags. It
  // becomes the guide's first stop. Reuse its optional tooltip's bytes
  // so every object stays at the offset in the PDF's cross-reference.
  const tooltip = '/TU (Lease expires)'
  const form = makeTickForm().toString('latin1')
  expect(form.split(tooltip)).toHaveLength(2)
  return Buffer.from(form.replace(tooltip, '/Ff 4098'.padEnd(tooltip.length)), 'latin1')
}

export async function editMultiline(page: Page) {
  const field = page.locator('.annotationLayer textarea[name="Lease expires"]')
  await expect(field).toBeVisible({ timeout: 30_000 })
  const fill = page.getByRole('button', { name: 'Fill & Sign', exact: true })
  await expect(fill).toBeVisible({ timeout: 30_000 })
  await tool(page, 'Draw')
  await expect(page.locator('.page[data-page-number="1"] .annotationEditorLayer.inkEditing')).toBeAttached({ timeout: 10_000 })
  await fill.click()
  await expect(field).toBeFocused({ timeout: 10_000 })

  // Use the focused widget and real keys. A fill() bypasses the window
  // shortcuts that used to consume both deletion keys.
  await page.keyboard.type('First')
  await page.keyboard.press('Enter')
  await page.keyboard.type('SecondXY')
  await expect(field).toHaveValue('First\nSecondXY')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('Backspace')
  await expect(field).toHaveValue('First\nSecondY')
  await page.keyboard.press('Delete')
  await expect(field).toHaveValue('First\nSecond')
  await expect(field).toBeFocused()

  const guide = page.getByRole('toolbar', { name: 'Fill & Sign' })
  await guide.getByRole('button', { name: 'Done' }).click()
  await expect(guide).toBeHidden({ timeout: 60_000 })
  await page.reload()
  await expect(field).toHaveValue('First\nSecond', { timeout: 30_000 })
}

export async function editTextBox(page: Page, check?: () => Promise<void>) {
  await tool(page, 'Text box')
  const layer = page.locator('.page[data-page-number="1"] .annotationEditorLayer')
  await expect(layer).toHaveClass(/freetextEditing/)
  // Touch fires a second, compatibility mouse press after the editor
  // has taken focus. A mouse click alone missed this on phones.
  const touch = await page.evaluate(() => navigator.maxTouchPoints > 0)
  await inView(page, 1, 0.3, 0.3)
  const b = await pageBox(page, 1)
  const x = b.x + b.width * 0.3
  const y = b.y + b.height * 0.3
  if (touch) await page.touchscreen.tap(x, y)
  else await page.mouse.click(x, y)
  const box = layer.locator('.freeTextEditor')
  const text = box.locator('[contenteditable=true]')
  await expect(text).toBeFocused()
  await page.keyboard.type('Marchx')
  await expect(text).toHaveText('Marchx')
  await page.keyboard.press('Backspace')
  await expect(text).toHaveText('March', { timeout: 2000 })
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('Delete')
  await expect(text).toHaveText('Marc')
  await page.keyboard.type('h')
  await expect(text).toHaveText('March')
  await page.keyboard.press('Escape')
  await expect(box).toHaveCount(1)
  if (touch) await box.tap()
  else await box.click()
  const remove = box.locator('button.deleteButton')
  await expect(remove).toBeVisible()
  await expect(remove).toHaveAccessibleName('Delete text box')
  await expect(box.locator('input.basicColorPicker')).toHaveAccessibleName('Change colour')
  const rect = await remove.boundingBox()
  if (!rect) throw new Error('Missing delete button')
  if (!touch) await page.mouse.move(1, 1)
  // A clickable, visible button with an empty face still fails. Count
  // contrasting pixels inside its border on the rendered page.
  const shot = await page.screenshot({ clip: rect, scale: 'css' })
  const ink = await page.evaluate(async (data) => {
    const img = new Image()
    img.src = 'data:image/png;base64,' + data
    await img.decode()
    const c = document.createElement('canvas')
    c.width = img.width
    c.height = img.height
    const ctx = c.getContext('2d')!
    ctx.drawImage(img, 0, 0)
    const p = ctx.getImageData(3, 3, c.width - 6, c.height - 6).data
    let total = 0
    for (let i = 4; i < p.length; i += 4) {
      if (Math.abs(p[i] - p[0]) + Math.abs(p[i + 1] - p[1]) + Math.abs(p[i + 2] - p[2]) > 120) total++
    }
    return total
  }, shot.toString('base64'))
  expect(ink, 'trash icon is painted').toBeGreaterThan(12)
  if (check) await check()
  if (touch) await remove.tap()
  else await remove.click()
  await expect(box).toHaveCount(0)
}

// signaturePNG draws a signature in the page (a few strokes on a
// transparent canvas) and returns it as base64, as the API takes bytes.
export async function signaturePNG(page: Page): Promise<string> {
  return page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 300; c.height = 90
    const x = c.getContext('2d')!
    x.strokeStyle = '#1e2a5a'; x.lineWidth = 4
    x.beginPath(); x.moveTo(10, 60)
    for (let i = 1; i < 12; i++) x.lineTo(10 + i * 24, i % 2 ? 25 : 65)
    x.stroke()
    return c.toDataURL('image/png').split(',')[1]
  })
}
