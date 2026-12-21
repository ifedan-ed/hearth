import type { Page } from '@playwright/test'

// The corner marks distinguish a resize from a crop even if the resulting
// file has the right dimensions. Check the bytes saved on the server.
export async function cornerPhoto(page: Page) {
  const jpeg = await page.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 1200
    canvas.height = 900
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = '#ddd'
    ctx.fillRect(0, 0, 1200, 900)
    for (const [i, colour] of ['#f00', '#0f0', '#00f', '#f0f'].entries()) {
      ctx.fillStyle = colour
      ctx.fillRect(i % 2 ? 1000 : 0, i < 2 ? 0 : 750, 200, 150)
    }
    return canvas.toDataURL('image/jpeg', 0.95).split(',')[1]
  })
  return Buffer.from(jpeg, 'base64')
}

export async function savedCorners(page: Page, name: string, inset: number) {
  return page.evaluate(async ({ name, inset }) => {
    const file = await fetch('/api/v1/files/content?path=' + encodeURIComponent('/' + name), { cache: 'no-store' })
    const bitmap = await createImageBitmap(await file.blob())
    const { width, height } = bitmap
    const canvas = document.createElement('canvas')
    canvas.width = width
    canvas.height = height
    const ctx = canvas.getContext('2d')!
    ctx.drawImage(bitmap, 0, 0)
    bitmap.close()
    // A JPEG can shift the colour by a few levels.
    const rgb = (x: number, y: number) => Array.from(ctx.getImageData(x, y, 1, 1).data.slice(0, 3))
      .map((v) => v > 220 ? 1 : v < 35 ? 0 : '?').join('')
    const y = inset + 12
    return {
      width, height, corners: [rgb(12, y), rgb(width - 13, y), rgb(12, height - 1 - y), rgb(width - 13, height - 1 - y)],
      padding: inset ? [rgb(12, inset - 12), rgb(12, height - inset + 12)] : [],
    }
  }, { name, inset })
}
