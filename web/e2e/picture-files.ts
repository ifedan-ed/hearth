// What the picture specs share: generated photos, the engine's sample
// files, and a new person signed in with them in Files.
import { expect, type Page, type TestInfo } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { makeUser, password, signIn, signedIn, unique } from './helpers'

export const testdata = (name: string) => readFileSync(join(import.meta.dirname, '..', '..', 'internal', 'imageops', 'testdata', name))

// photo draws a photo-like picture in the browser (colour fields, a
// horizon, grain) and returns it as JPEG bytes.
export async function photo(page: Page, w: number, h: number, seed: number, grain = true): Promise<Buffer> {
  const b64 = await page.evaluate(async ([w, h, seed, grain]) => {
    const c = document.createElement('canvas')
    c.width = w
    c.height = h
    const g = c.getContext('2d')!
    const sky = g.createLinearGradient(0, 0, 0, h * 0.6)
    sky.addColorStop(0, `hsl(${200 + seed * 7} 70% 55%)`)
    sky.addColorStop(1, `hsl(${30 + seed * 11} 80% 80%)`)
    g.fillStyle = sky
    g.fillRect(0, 0, w, h)
    g.fillStyle = `hsl(${100 + seed * 13} 45% 35%)`
    g.beginPath()
    g.moveTo(0, h * 0.6)
    for (let x = 0; x <= w; x += w / 20) g.lineTo(x, h * (0.55 + 0.08 * Math.sin(x / w * 9 + seed)))
    g.lineTo(w, h)
    g.lineTo(0, h)
    g.fill()
    g.fillStyle = '#fff6'
    g.beginPath()
    g.arc(w * 0.7, h * 0.25, h * 0.08, 0, Math.PI * 2)
    g.fill()
    // Grain, as a camera's sensor gives: it makes the JPEG as large as a
    // phone photo's (a 12 MP one is several megabytes).
    const img = g.getImageData(0, 0, w, grain ? h : 1)
    let r = seed * 9301 + 49297
    for (let i = 0; i < img.data.length; i += 4) {
      r = (r * 1103515245 + 12345) & 0x7fffffff
      const n = (r % 41) - 20
      img.data[i] += n
      img.data[i + 1] += n
      img.data[i + 2] += n
    }
    g.putImageData(img, 0, 0)
    const blob: Blob = await new Promise((r) => c.toBlob((b) => r(b!), 'image/jpeg', 0.9))
    const bytes = new Uint8Array(await blob.arrayBuffer())
    let s = ''
    for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000))
    return btoa(s)
  }, [w, h, seed, grain ? 1 : 0])
  return Buffer.from(b64, 'base64')
}

// Signs a new person in, opens Files and puts the pictures in a folder.
export async function setup(page: Page, baseURL: string, info: TestInfo, files: Record<string, Buffer | string>) {
  const name = unique(info, 'pic')
  await makeUser(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
  const ctx = await page.context().request
  const me = await ctx.get('/api/v1/auth/me')
  const csrf = (await me.json()).csrf as string
  for (const [path, data] of Object.entries(files)) {
    const res = await ctx.put('/api/v1/files/content?path=' + encodeURIComponent('/' + path), { data, headers: { 'X-CSRF-Token': csrf, Origin: baseURL } })
    expect(res.status(), await res.text()).toBeLessThan(300)
  }
  await page.goto('/files')
  return name
}

export const open = async (page: Page, name: string) => {
  await page.getByRole('link', { name, exact: true }).click()
  const v = page.getByRole('dialog', { name })
  await expect(v.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  return v
}

// plain is a picture of one colour, as PNG bytes: where it ends up in
// something made of it can be read back.
export async function plain(page: Page, w: number, h: number, colour: string): Promise<Buffer> {
  const url = await page.evaluate(([w, h, colour]) => {
    const c = document.createElement('canvas')
    c.width = w as number
    c.height = h as number
    const g = c.getContext('2d')!
    g.fillStyle = colour as string
    g.fillRect(0, 0, c.width, c.height)
    return c.toDataURL('image/png')
  }, [w, h, colour])
  return Buffer.from(url.slice(url.indexOf(',') + 1), 'base64')
}
