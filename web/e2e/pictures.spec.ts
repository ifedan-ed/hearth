// Pictures in Files: the viewer (tiers, zoom, pan, swipe, details), the
// editor (every tool, the live preview against the server's render,
// redaction, versions and copies), batch actions, and SVG (the code view,
// a hostile SVG that must run nothing and fetch nothing). Every sample
// picture is generated, here or in internal/imageops/testdata.
import { expect, test, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { isPhone, makeUser, password, shot, shotThemes, section, signIn, signedIn, unique, watchPolicy } from './helpers'
import { cornerPhoto, savedCorners } from './picture-colours'

const testdata = (name: string) => readFileSync(join(import.meta.dirname, '..', '..', 'internal', 'imageops', 'testdata', name))

// photo draws a photo-like picture in the browser (colour fields, a
// horizon, grain) and returns it as JPEG bytes.
async function photo(page: Page, w: number, h: number, seed: number, grain = true): Promise<Buffer> {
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
async function setup(page: Page, baseURL: string, info: Parameters<typeof unique>[0], files: Record<string, Buffer | string>) {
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

const open = async (page: Page, name: string) => {
  await page.getByRole('link', { name, exact: true }).click()
  const v = page.getByRole('dialog', { name })
  await expect(v.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  return v
}

test('the picture viewer', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  await page.goto('/')
  const big = await photo(page, 4000, 3000, 1)
  expect(big.length, 'the sample must be large enough to come in tiers').toBeGreaterThan(1_500_000)
  const small = await photo(page, 800, 600, 2)
  await setup(page, baseURL!, info, { 'a-big.jpg': big, 'b-camera.jpg': testdata('camera.jpg'), 'c-small.jpg': small, 'd-scene.heic': testdata('scene.heic'), 'e-anim.gif': testdata('animated.gif') })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server (scripts/build-image-engine.sh)')

  // Opening: the folder's thumbnail at once, then the 2048 copy; how long
  // until the picture is drawn.
  // The moment the copy replaces the thumbnail (its src changes), it must
  // already be fitted: measured in that commit, before any frame. Sized a
  // frame later, WebKit on a busy runner drew it at the thumbnail's 256 px
  // for about 300 ms, long enough for a measurement to catch.
  await page.evaluate(() => {
    const w = window as unknown as { fitAtSwap: number | null }
    w.fitAtSwap = null
    new MutationObserver((ms, mo) => {
      for (const m of ms) {
        const i = m.target as HTMLImageElement
        if (!i.matches('img.pic') || !i.getAttribute('src')?.includes('w=2048')) continue
        const a = i.closest('.pic-stage')!.getBoundingClientRect()
        const b = i.getBoundingClientRect()
        w.fitAtSwap = Math.max(b.width / a.width, b.height / a.height)
        mo.disconnect()
        return
      }
    }).observe(document.body, { subtree: true, attributes: true, attributeFilter: ['src'] })
  })
  const t0 = Date.now()
  const v = await open(page, 'a-big.jpg')
  const openMs = Date.now() - t0
  console.log('picture open ms', openMs)
  info.annotations.push({ type: 'speed', description: `picture shown ${openMs} ms after the click (12 MP, first copy)` })
  await expect(v.locator('.pic-stage')).toHaveAttribute('data-tier', '0')
  await expect.poll(() => v.locator('img.pic').evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(2048)
  // Fitted: the picture meets the stage's edges on one side.
  const fits = await v.locator('.pic-stage').evaluate((st) => {
    const a = st.getBoundingClientRect()
    const b = st.querySelector('img.pic')!.getBoundingClientRect()
    const im = st.querySelector('img.pic') as HTMLImageElement
    return { ratio: Math.max(b.width / a.width, b.height / a.height), style: im.style.cssText, natural: im.naturalWidth, stage: [a.width, a.height], img: [b.width, b.height] }
  })
  expect(fits.ratio, JSON.stringify(fits)).toBeGreaterThan(0.95)
  const atSwap = await page.evaluate(() => (window as unknown as { fitAtSwap: number | null }).fitAtSwap)
  expect(atSwap, 'fitted when the copy replaced the thumbnail').toBeGreaterThan(0.95)
  // Safari can fire the thumbnail's load after the copy replaced it, with
  // the element still at the thumbnail's 256 x 192: replayed here in every
  // engine, the picture stays fitted (it was drawn at 256 px before).
  // The viewer sizes on the next frame, so two frames are waited before
  // measuring.
  const afterLateLoad = await v.locator('.pic-stage').evaluate(async (st) => {
    const i = st.querySelector('img.pic') as HTMLImageElement
    Object.defineProperty(i, 'naturalWidth', { configurable: true, get: () => 256 })
    Object.defineProperty(i, 'naturalHeight', { configurable: true, get: () => 192 })
    i.dispatchEvent(new Event('load'))
    delete (i as { naturalWidth?: number }).naturalWidth
    delete (i as { naturalHeight?: number }).naturalHeight
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    const a = st.getBoundingClientRect()
    const b = i.getBoundingClientRect()
    return Math.max(b.width / a.width, b.height / a.height)
  })
  expect(afterLateLoad, 'fitted after a late thumbnail load').toBeGreaterThan(0.95)
  await shot(page, info, 'pictures-01-viewer')

  // Zoom in past the copy: the original arrives; pan; back to fitted.
  const stage = v.locator('.pic-stage')
  const box = (await stage.boundingBox())!
  await stage.dblclick({ position: { x: box.width / 2, y: box.height / 2 } })
  await expect(v.getByRole('button', { name: 'Fit' })).toBeVisible()
  await expect(stage).toHaveAttribute('data-tier', '1')
  await expect.poll(() => v.locator('img.pic').evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(4000)
  const before = await v.locator('img.pic').evaluate((i) => i.style.transform)
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width / 2 - 120, box.y + box.height / 2 - 60, { steps: 6 })
  await page.mouse.up()
  await expect.poll(() => v.locator('img.pic').evaluate((i) => i.style.transform)).not.toBe(before)
  await shot(page, info, 'pictures-02-zoomed')
  await v.getByRole('button', { name: 'Fit' }).click()
  await expect(v.getByRole('button', { name: 'Zoom in' })).toBeVisible()
  if (!isPhone(info)) {
    // Wheel zoom around the pointer.
    await page.mouse.move(box.x + 200, box.y + 200)
    await page.mouse.wheel(0, -400)
    await expect(v.getByRole('button', { name: 'Fit' })).toBeVisible()
    await page.keyboard.press('0')
  }

  // Swipe to the next picture (a drag on a fitted picture); the arrow key
  // and Previous go back.
  await page.mouse.move(box.x + box.width * 0.8, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width * 0.2, box.y + box.height / 2, { steps: 5 })
  await page.mouse.up()
  const cam = page.getByRole('dialog', { name: 'b-camera.jpg' })
  await expect(cam.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  await expect(cam.getByText('2 / 5')).toBeVisible({ visible: !isPhone(info) })
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowRight')
  // HEIC: shown from the server's copy, which every browser draws.
  const heic = page.getByRole('dialog', { name: 'd-scene.heic' })
  await expect(heic.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  await expect.poll(() => heic.locator('img.pic').evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(64)
  await shot(page, info, 'pictures-03-heic')
  await page.keyboard.press('ArrowRight')
  // An animated GIF plays from its own file; no Edit for it.
  const gif = page.getByRole('dialog', { name: 'e-anim.gif' })
  await expect(gif.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  await expect(gif.getByRole('button', { name: 'Edit' })).toHaveCount(0)
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('ArrowLeft')

  // The details: size, camera, date, place; removing the place. The
  // viewer gives way to the sidebar.
  await cam.getByRole('button', { name: 'Details' }).click()
  await expect(cam).toHaveCount(0)
  const side = page.getByRole('complementary', { name: 'Details' })
  const reopen = side.getByRole('button', { name: 'Open', exact: true })
  await reopen.click()
  await expect(cam.locator('.pic-stage')).toHaveAttribute('data-ready', 'true')
  if (isPhone(info)) await page.goBack()
  else await page.keyboard.press('Escape')
  await expect(cam).toHaveCount(0)
  await expect(reopen).toBeFocused()
  await section(side, 'Picture')
  await expect(side.getByText('64 × 48')).toBeVisible()
  await expect(side.getByText('Hearth Test Camera')).toBeVisible()
  await expect(side.getByText('1/250 s · f/2.8 · ISO 200')).toBeVisible()
  await expect(side.getByRole('link', { name: /6\.45000, 3\.38333/ })).toBeVisible()
  await shot(page, info, 'pictures-04-details')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(400) // the colours' transition
  await shot(page, info, 'pictures-05-details-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await side.getByRole('button', { name: 'Remove location' }).click()
  await page.getByRole('dialog', { name: 'Remove location' }).getByRole('button', { name: 'Remove location' }).click()
  await expect(side.getByRole('link', { name: /6\.45000/ })).toHaveCount(0)
})

test('the picture editor', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  await page.goto('/')
  const pic = await photo(page, 1600, 1200, 3)
  await setup(page, baseURL!, info, { 'edit.jpg': pic, 'mark.png': testdata('alpha.png') })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server (scripts/build-image-engine.sh)')
  const phone = isPhone(info)
  const v = await open(page, 'edit.jpg')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit edit.jpg' })
  await expect(ed.locator('canvas.ed-canvas')).toHaveAttribute('data-drawn', /\d+/)
  await expect(ed.getByRole('tab', { name: 'Export' })).toBeInViewport()
  await shot(page, info, 'pictures-10-editor')

  // Rotate: turned right, straightened a little, flipped; then a square crop.
  await ed.getByRole('tab', { name: 'Rotate' }).click()
  await ed.getByRole('button', { name: 'Turn right' }).click()
  if (phone) {
    await page.goBack()
    await page.getByRole('dialog', { name: 'Discard changes' }).getByRole('button', { name: 'Cancel' }).click()
    await expect(ed).toBeVisible()
  }
  await ed.getByRole('slider', { name: 'Angle', exact: true }).fill('4')
  await ed.getByRole('button', { name: 'Flip horizontally' }).click()
  await shot(page, info, 'pictures-11-rotate')
  await ed.getByRole('tab', { name: 'Crop' }).click()
  await ed.getByRole('radio', { name: 'Square' }).click()
  // Drag the frame's corner in.
  const corner = ed.locator('[data-handle=se]')
  const cb = (await corner.boundingBox())!
  await page.mouse.move(cb.x + cb.width / 2, cb.y + cb.height / 2)
  await page.mouse.down()
  await page.mouse.move(cb.x - 60, cb.y - 60, { steps: 4 })
  await page.mouse.up()
  await shot(page, info, 'pictures-11-crop')
  // Undo and redo the flip-and-drag.
  await ed.getByRole('button', { name: 'Undo' }).click()
  await ed.getByRole('button', { name: 'Redo' }).click()

  // Light and colour, then a filter.
  await ed.getByRole('tab', { name: 'Adjust' }).click()
  for (const [label, value] of [['Exposure', '30'], ['Contrast', '20'], ['Highlights', '-20'], ['Shadows', '25'], ['Saturation', '-40'], ['Warmth', '30']]) {
    await ed.getByRole('slider', { name: label, exact: true }).fill(value)
  }
  await shot(page, info, 'pictures-12-adjust')
  // The same in the dark theme.
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(400) // the colours' transition
  await shot(page, info, 'pictures-12-adjust-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  await ed.getByRole('tab', { name: 'Filters' }).click()
  await expect(ed.locator('.ed-filters img')).toHaveCount(9)
  await ed.getByRole('radio', { name: 'Warm' }).click()
  await shot(page, info, 'pictures-13-filters')

  // Hold Compare: the original shows.
  const cmp = ed.getByRole('button', { name: 'Compare with the original' })
  await cmp.dispatchEvent('pointerdown')
  await expect(ed.locator('canvas.ed-original')).toBeVisible()
  await cmp.dispatchEvent('pointerup')
  // A cancelled gesture or focus moving while the key is held must
  // restore the edited picture before the user continues or saves it.
  await cmp.dispatchEvent('pointerdown')
  await cmp.dispatchEvent('pointercancel')
  await expect(ed.locator('canvas.ed-original')).toHaveCount(0)
  await cmp.focus()
  await page.keyboard.down('Space')
  await expect(ed.locator('canvas.ed-original')).toBeVisible()
  await ed.getByRole('tab', { name: 'Resize' }).focus()
  await page.keyboard.up('Space')
  await expect(ed.locator('canvas.ed-original')).toHaveCount(0)

  if (!phone) {
    // Markup: an arrow, a box, a pen line, a text, a redaction.
    await ed.getByRole('tab', { name: 'Markup' }).click()
    const layer = ed.getByTestId('markup')
    const lb = (await layer.boundingBox())!
    const at = (fx: number, fy: number) => [lb.x + lb.width * fx, lb.y + lb.height * fy] as const
    const drag = async (a: readonly [number, number], b: readonly [number, number]) => {
      await page.mouse.move(...a)
      await page.mouse.down()
      await page.mouse.move(...b, { steps: 5 })
      await page.mouse.up()
    }
    await drag(at(0.2, 0.2), at(0.4, 0.35))
    await ed.getByRole('radio', { name: 'Box' }).click()
    await drag(at(0.5, 0.5), at(0.7, 0.65))
    await ed.getByRole('radio', { name: 'Pen' }).click()
    await ed.getByRole('radio', { name: '#1e88e5' }).click()
    await drag(at(0.3, 0.7), at(0.45, 0.8))
    await ed.getByRole('radio', { name: 'Text' }).click()
    await page.mouse.click(...at(0.25, 0.55))
    await ed.getByLabel('Text', { exact: true }).fill('Look here')
    await ed.getByLabel('Text', { exact: true }).press('Enter')
    await ed.getByRole('radio', { name: 'Redact' }).click()
    await drag(at(0.6, 0.15), at(0.75, 0.3))
    await expect(layer.locator('rect[fill="#000"]')).toHaveCount(1)
    await shot(page, info, 'pictures-14-markup')

    // Watermark: a text, bottom right; then a picture from Files.
    await ed.getByRole('tab', { name: 'Watermark' }).click()
    await ed.getByLabel('Watermark text').fill('Hearth')
    await ed.getByRole('radio', { name: 'tl' }).click()
    await expect(ed.locator('.ed-mark svg')).toHaveCount(1)
    await shot(page, info, 'pictures-15-watermark')

    // Export: WebP, a lower quality, half size; the resulting size shows.
    await ed.getByRole('tab', { name: 'Export' }).click()
    await ed.getByRole('radio', { name: 'WebP' }).click()
    await ed.getByRole('slider', { name: 'Quality', exact: true }).fill('60')
    await ed.getByRole('button', { name: '50%', exact: true }).click()
    await expect(ed.getByTestId('estimate')).toHaveText(/→ \d+(\.\d)? KB · \d+ × \d+/, { timeout: 30_000 })
    await shot(page, info, 'pictures-16-export')
    // Another format cannot replace the file: Save asks only for the
    // copy's name.
    await ed.getByRole('button', { name: 'Save', exact: true }).click()
    await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('dialog', { name: 'edit (edited).webp' })).toBeVisible({ timeout: 30_000 })
    await page.keyboard.press('Escape')
    await expect(page.getByRole('link', { name: 'edit (edited).webp', exact: true })).toBeVisible()
  } else {
    // A phone saves the crop and the colour as a new version: Save asks,
    // Replace keeps the picture before as a version.
    await ed.getByRole('button', { name: 'Save', exact: true }).click()
    await page.getByRole('dialog', { name: 'Save' }).getByRole('button', { name: 'Replace' }).click()
    await expect(ed).toHaveCount(0, { timeout: 30_000 })
    const vers = await (await page.request.get('/api/v1/files/versions?path=/edit.jpg')).json()
    expect(vers.versions.length).toBe(1)
    await page.keyboard.press('Escape')
  }
})

for (const mode of ['width', 'percentage', 'fit', 'stretch']) {
  test(`the picture editor keeps all four corners when resizing by ${mode}`, async ({ page, baseURL }, info) => {
    const policy = watchPolicy(page)
    await page.goto('/')
    const original = await cornerPhoto(page)
    await setup(page, baseURL!, info, { 'four.jpg': original })
    test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
    const v = await open(page, 'four.jpg')
    await v.getByRole('button', { name: 'Edit' }).click()
    const ed = page.getByRole('dialog', { name: 'Edit four.jpg' })
    const save = ed.getByRole('button', { name: 'Save', exact: true })
    const width = ed.getByLabel('Width (px)', { exact: true })
    const height = ed.getByLabel('Height (px)', { exact: true })
    const size = ed.getByLabel('Result size')
    const lock = ed.getByRole('checkbox', { name: 'Keep proportions' })
    await expect(ed.getByRole('tab', { name: 'Resize' })).toHaveAttribute('aria-selected', 'true')
    await expect(ed.getByTestId('crop-frame')).toHaveCount(0)
    await expect(lock).toBeChecked()
    await expect(width).toHaveValue('1200')
    await expect(height).toHaveValue('900')
    if (mode === 'width') {
      if (isPhone(info)) {
        const portrait = page.viewportSize()!
        await page.setViewportSize({ width: 568, height: 320 })
        // A visible caption on its own does not make the photo usable.
        await expect.poll(async () => {
          const preview = (await ed.locator('.ed-view').boundingBox())!
          const tools = (await ed.getByLabel('Tools', { exact: true }).boundingBox())!
          return preview.height >= 100 && preview.x + preview.width <= tools.x
        }).toBe(true)
        await expect(size).toBeInViewport()
        await expect(width).toBeInViewport()
        await expect(height).toBeInViewport()
        await expect(ed.getByRole('tab', { name: 'Export' })).toBeInViewport({ ratio: 0.95 })
        await shotThemes(page, info, 'pictures-18-resize-landscape')
        await page.setViewportSize(portrait)
      }
      await width.fill('0')
      await expect(save).toBeDisabled()
      await expect(ed.getByRole('alert')).toBeVisible()
      await lock.uncheck()
      await expect(width).toHaveValue('0')
      await expect(save).toBeDisabled()
      await lock.check()
      await height.fill('300')
      await expect(width).toHaveValue('400')
      await ed.getByRole('button', { name: 'Reset size' }).click()
      await expect(width).toHaveValue('1200')
      await expect(save).toBeDisabled()
      await ed.getByRole('button', { name: 'Undo', exact: true }).click()
      await expect(width).toHaveValue('400')
      await ed.getByRole('button', { name: 'Redo', exact: true }).click()
      await expect(height).toHaveValue('900')
    }
    if (mode === 'percentage') {
      await ed.getByRole('button', { name: 'Percentage' }).click()
      const scale = ed.getByLabel('Scale (%)')
      await scale.fill('1001')
      await ed.getByRole('button', { name: 'Pixels' }).click()
      await expect(ed.getByRole('alert')).toBeVisible()
      await expect(save).toBeDisabled()
      await ed.getByRole('button', { name: 'Percentage' }).click()
      await expect(scale).toHaveValue('1001')
      await scale.fill('12.5')
      await expect(size).toHaveText('150 × 113 px')
      await ed.getByRole('button', { name: '50%', exact: true }).click()
    } else {
      await width.fill('600')
      await expect(height).toHaveValue('450')
    }
    const box = mode === 'fit' || mode === 'stretch'
    if (box) {
      await lock.uncheck()
      await height.fill('800')
      await expect(width).toHaveValue('600')
      await expect(ed.getByRole('radio', { name: 'Fit', exact: true })).toBeChecked()
      if (mode === 'stretch') {
        const stretch = ed.getByRole('radio', { name: 'Stretch' })
        await stretch.check()
        // Looking at the other unit must not discard an unfinished size or
        // add a history step. One Undo brings the complete box back.
        await width.fill('')
        await ed.getByRole('button', { name: 'Percentage' }).click()
        await expect(ed.getByLabel('Scale (%)')).toHaveValue('')
        await expect(ed.getByRole('alert')).toBeVisible()
        await expect(save).toBeDisabled()
        await ed.getByRole('button', { name: 'Pixels' }).click()
        await expect(width).toHaveValue('')
        await expect(height).toHaveValue('800')
        await expect(stretch).toBeChecked()
        await ed.getByRole('button', { name: 'Undo', exact: true }).click()
        await expect(width).toHaveValue('600')
        await expect(stretch).toBeChecked()
      }
    }
    const h = box ? 800 : 450
    await expect(size).toHaveText(`600 × ${h} px`)
    for (const [layer, ratio] of [['.ed-view', 600 / h], ['.ed-image', mode === 'stretch' ? 0.75 : 4 / 3]] as const) {
      await expect.poll(async () => {
        const rect = (await ed.locator(layer).boundingBox())!
        return rect.width / rect.height
      }).toBeCloseTo(ratio, 2)
    }
    if (mode !== 'stretch') await shotThemes(page, info, 'pictures-10-resize-' + mode)
    await save.click()
    const dialog = page.getByRole('dialog', { name: 'Save', exact: true })
    if (mode === 'fit') {
      await dialog.getByRole('button', { name: 'Save as copy' }).click()
      await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
    } else await dialog.getByRole('button', { name: 'Replace' }).click()
    await expect(ed).toHaveCount(0, { timeout: 30_000 })
    if (mode === 'fit') {
      const file = await page.request.get('/api/v1/files/content?path=/four.jpg')
      expect((await file.body()).equals(original)).toBe(true)
    }
    const name = mode === 'fit' ? 'four (edited).jpg' : 'four.jpg'
    expect(await savedCorners(page, name, mode === 'fit' ? 175 : 0)).toEqual({
      width: 600, height: h, corners: ['100', '010', '001', '101'], padding: mode === 'fit' ? ['111', '111'] : [],
    })
    expect(policy).toEqual([])
  })
}

test('the picture editor previews the background of a transparent picture saved as JPEG', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  const png = Buffer.from(await page.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 240
    canvas.height = 160
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = '#f00'
    ctx.fillRect(0, 0, 120, 80)
    return canvas.toDataURL('image/png').split(',')[1]
  }), 'base64')
  await setup(page, baseURL!, info, { 'clear.png': png })
  test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
  const viewer = await open(page, 'clear.png')
  await viewer.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit clear.png' })
  await ed.getByLabel('Width (px)', { exact: true }).fill('120')
  await expect(ed.getByLabel('Result size')).toHaveText('120 × 80 px')
  await expect(ed.locator('canvas.ed-canvas')).toHaveAttribute('data-drawn', /\d+/)
  // Sample the painted preview, including its background. The image
  // canvas itself keeps its alpha across format changes.
  const background = async () => {
    const shot = await ed.locator('.ed-view').screenshot({ scale: 'css' })
    return page.evaluate(async (data) => {
      const img = new Image()
      img.src = 'data:image/png;base64,' + data
      await img.decode()
      const ctx = document.createElement('canvas').getContext('2d')!
      ctx.drawImage(img, 0, 0, 100, 100)
      return Array.from(ctx.getImageData(75, 75, 1, 1).data.slice(0, 3))
    }, shot.toString('base64'))
  }
  expect(Math.max(...await background())).toBeLessThan(35)
  await ed.getByRole('tab', { name: 'Export' }).click()
  await ed.getByRole('radio', { name: 'JPEG' }).click()
  expect(await background()).toEqual([255, 255, 255])
  await ed.getByRole('tab', { name: 'Resize' }).click()
  const lock = ed.getByRole('checkbox', { name: 'Keep proportions' })
  await lock.uncheck()
  await ed.getByLabel('Background').fill('#00ff00')
  expect(await background()).toEqual([0, 255, 0])
  await lock.check()
  expect(await background()).toEqual([255, 255, 255])
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  expect(await savedCorners(page, 'clear (edited).jpg', 0)).toEqual({
    width: 120, height: 80, corners: ['100', '111', '111', '111'], padding: [],
  })
  const file = await page.request.get('/api/v1/files/content?path=/clear.png')
  expect((await file.body()).equals(png)).toBe(true)
  expect(policy).toEqual([])
})

test('the picture editor exports a resized copy with the chosen quality', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  const original = await cornerPhoto(page)
  await setup(page, baseURL!, info, { 'original.jpg': original })
  test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
  const v = await open(page, 'original.jpg')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit original.jpg' })
  const save = ed.getByRole('button', { name: 'Save', exact: true })
  await ed.getByLabel('Height (px)', { exact: true }).fill('300')
  await expect(ed.getByLabel('Result size')).toHaveText('400 × 300 px')
  const exportTab = ed.getByRole('tab', { name: 'Export' })
  await expect(exportTab).toBeInViewport({ ratio: 0.95 })
  await exportTab.click()
  const keep = ed.getByRole('radio', { name: 'Remove location' })
  await keep.check()
  await ed.getByRole('radio', { name: 'AVIF' }).click()
  await expect(ed.getByText('AVIF exports omit camera and location details.')).toBeVisible()
  await expect(ed.getByRole('radio', { name: 'Keep all' })).toHaveCount(0)
  await ed.getByRole('radio', { name: 'WebP' }).click()
  await expect(keep).toBeChecked()
  await ed.getByRole('slider', { name: 'Quality', exact: true }).fill('80')
  const estimate = ed.getByTestId('estimate')
  await expect(estimate).toHaveText(/→ .+ · 400 × 300$/, { timeout: 30_000 })
  await expect(estimate).toBeInViewport()
  await shotThemes(page, info, 'pictures-16-export-resize')
  // An invalid edit must not leave the previous estimate on screen.
  await ed.getByLabel('Width', { exact: true }).fill('0')
  await expect(estimate).toHaveText('')
  await expect(save).toBeDisabled()
  await ed.getByLabel('Width', { exact: true }).fill('320')
  await expect(estimate).toHaveText(/→ .+ · 320 × 240$/, { timeout: 30_000 })
  await ed.getByRole('radio', { name: 'Remove all' }).check()
  await save.click()
  await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  const name = 'original (edited).webp'
  const copy = await page.request.get('/api/v1/files/content?path=' + encodeURIComponent('/' + name))
  expect((await copy.body()).toString('ascii', 8, 12)).toBe('WEBP')
  expect(await savedCorners(page, name, 0)).toEqual({
    width: 320, height: 240, corners: ['100', '010', '001', '101'], padding: [],
  })
  const file = await page.request.get('/api/v1/files/content?path=/original.jpg')
  expect((await file.body()).equals(original)).toBe(true)
  expect(policy).toEqual([])
})

test('the picture editor keeps keyboard focus while resizing a sideways photo', async ({ page, baseURL }, info) => {
  await page.goto('/')
  await setup(page, baseURL!, info, { 'sideways.jpg': testdata('sideways.jpg') })
  test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
  const viewer = await open(page, 'sideways.jpg')
  await viewer.getByRole('button', { name: 'Edit' }).press('Enter')
  const ed = page.getByRole('dialog', { name: 'Edit sideways.jpg' })
  const width = ed.getByLabel('Width (px)', { exact: true })
  const height = ed.getByLabel('Height (px)', { exact: true })
  // The fixture is stored at 64 × 48 with EXIF orientation 6.
  await expect(width).toHaveValue('48')
  await expect(height).toHaveValue('64')
  await width.fill('24')
  await expect(height).toHaveValue('32')
  const cancel = ed.getByRole('button', { name: 'Close', exact: true })
  await cancel.press('Shift+Tab')
  await expect(page.locator('.viewer-bar :focus, .viewer-nav:focus')).toHaveCount(0)
  // Even a direct focus request must not activate Close behind the
  // editor. On some platforms Tab skips buttons altogether.
  expect(await ed.evaluate((editor) => {
    const close = editor.closest('.pic-viewer')!.querySelector<HTMLButtonElement>('.viewer-bar [aria-label="Close"]')!
    close.focus()
    return document.activeElement === close
  })).toBe(false)
  const save = ed.getByRole('button', { name: 'Save', exact: true })
  await save.press('Enter')
  const choice = page.getByRole('dialog', { name: 'Save', exact: true })
  await expect(choice).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(choice).toHaveCount(0)
  await expect(width).toHaveValue('24')
  await cancel.press('Escape')
  const discard = page.getByRole('dialog', { name: 'Discard changes' })
  await discard.getByRole('button', { name: 'Cancel' }).press('Enter')
  await expect(width).toHaveValue('24')
  await save.press('Enter')
  await choice.getByRole('button', { name: 'Replace' }).press('Enter')
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  const files = await (await page.request.get('/api/v1/files/list?path=/')).json()
  const item = files.children.find((file: { name: string }) => file.name === 'sideways.jpg')
  const details = await (await page.request.get(`/api/v1/pictures/${item.id}`)).json()
  expect(details).toMatchObject({ width: 24, height: 32, orientation: 1 })
})

test('the picture editor saves an exact portrait crop', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  await setup(page, baseURL!, info, { 'portrait.jpg': await photo(page, 1600, 1200, 3) })
  test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
  const v = await open(page, 'portrait.jpg')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit portrait.jpg' })
  await ed.getByRole('tab', { name: 'Crop' }).click()
  // A handle can report the full 44px bounding box while most of it is
  // hidden under an ancestor's clip. Check the actual pointer targets.
  await expect.poll(() => ed.locator('[data-handle]').evaluateAll((handles) =>
    handles.filter((h) => {
      const r = h.getBoundingClientRect()
      return [r.left + 2, r.right - 2].every((x) =>
        [r.top + 2, r.bottom - 2].every((y) => document.elementFromPoint(x, y) === h))
    }).length,
  )).toBe(8)
  // Reset also clears numbers that were typed but never applied.
  await ed.getByLabel('Crop width (px)').fill('320')
  await ed.getByLabel('Crop height (px)').fill('240')
  await ed.getByRole('button', { name: 'Reset', exact: true }).click()
  await expect(ed.getByLabel('Crop width (px)')).toHaveValue('')
  await expect(ed.getByLabel('Crop height (px)')).toHaveValue('')
  // A user reaching for the old pixel boxes can still resize the
  // whole frame. A width-only export preset keeps the chosen height.
  await ed.getByLabel('Crop width (px)').fill('600')
  await ed.getByLabel('Crop height (px)').fill('800')
  await ed.getByRole('button', { name: 'Resize without cropping' }).click()
  await expect(ed.getByRole('radio', { name: 'Fit', exact: true })).toBeChecked()
  await expect(ed.getByLabel('Result size')).toHaveText('600 × 800 px')
  await ed.getByRole('tab', { name: 'Export' }).click()
  const height = ed.getByRole('spinbutton', { name: 'Height', exact: true })
  await expect(height).toHaveValue('800')
  await ed.getByRole('button', { name: '1280', exact: true }).click()
  await expect(height).toHaveValue('800')
  const exportWidth = ed.getByRole('spinbutton', { name: 'Width', exact: true })
  const estimate = ed.getByTestId('estimate')
  await expect(exportWidth).toHaveValue('1280')
  await expect(estimate).toHaveText(/→ .+ · 1280 × 800$/, { timeout: 30_000 })
  await height.fill('700')
  await expect(estimate).toHaveText(/→ .+ · 1280 × 700$/, { timeout: 30_000 })
  await shotThemes(page, info, 'pictures-17-fit-export')
  await ed.getByRole('button', { name: '50%', exact: true }).click()
  await expect(exportWidth).toHaveValue('800')
  await expect(estimate).toHaveText(/→ .+ · 800 × 600$/, { timeout: 30_000 })
  await expect(height).toHaveCount(0)
  await ed.getByRole('tab', { name: 'Resize' }).click()
  await ed.getByRole('button', { name: 'Reset size' }).click()
  await ed.getByRole('tab', { name: 'Crop' }).click()
  await ed.getByLabel('Crop width (px)').fill('600')
  await ed.getByLabel('Crop height (px)').fill('800')
  const apply = ed.getByRole('button', { name: 'Apply crop' })
  await apply.scrollIntoViewIfNeeded()
  await expect(ed.getByLabel('Crop width (px)')).toBeInViewport({ ratio: 0.95 })
  await expect(ed.getByLabel('Crop height (px)')).toBeInViewport({ ratio: 0.95 })
  await expect(apply).toBeInViewport({ ratio: 0.95 })
  await shotThemes(page, info, 'pictures-11-crop-size')
  await apply.click()
  await expect.poll(async () => {
    const box = (await ed.getByTestId('crop-frame').boundingBox())!
    return box.width / box.height
  }).toBeCloseTo(0.75, 2)
  // A portrait selection often needs a vertical adjustment. Moving
  // straight up must resize it with the opposite corner anchored.
  const frame = ed.getByTestId('crop-frame')
  const before = (await frame.boundingBox())!
  const handle = (await ed.locator('[data-handle=se]').boundingBox())!
  const x = handle.x + handle.width / 2
  const y = handle.y + handle.height / 2
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x, y - before.height / 4, { steps: 4 })
  await page.mouse.up()
  await expect.poll(async () => (await frame.boundingBox())!.height).toBeLessThan(before.height * 0.9)
  const after = (await frame.boundingBox())!
  expect(after.width / after.height).toBeCloseTo(0.75, 2)
  expect(Math.abs(after.x - before.x)).toBeLessThan(1)
  expect(Math.abs(after.y - before.y)).toBeLessThan(1)
  await ed.getByRole('tab', { name: 'Resize' }).click()
  await expect(ed.getByLabel('Result size')).toHaveText('600 × 800 px')
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('dialog', { name: 'Save', exact: true }).getByRole('button', { name: 'Replace' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  expect(await page.evaluate(async () => {
    const pic = await createImageBitmap(await (await fetch('/api/v1/files/content?path=/portrait.jpg', { cache: 'no-store' })).blob())
    return [pic.width, pic.height]
  })).toEqual([600, 800])
  expect(policy).toEqual([])
})

// Resize shows the size and file size before and after, Cancel puts the
// size back, Apply keeps it, and Save asks with the same numbers before
// anything is written; Replace keeps the picture before as a version.
test('the picture editor resizes with a preview and asks before saving', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  const original = await photo(page, 1600, 1200, 2)
  await setup(page, baseURL!, info, { 'tools.jpg': original })
  test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
  const v = await open(page, 'tools.jpg')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit tools.jpg' })
  const size = ed.getByLabel('Result size')
  const apply = ed.getByRole('button', { name: 'Apply', exact: true })
  const foot = ed.locator('.ed-tool-foot')
  await expect(apply).toBeDisabled()
  // A social size fills its frame, the middle kept.
  await ed.getByLabel('Preset size').selectOption('ig-square')
  await expect(size).toHaveText('1080 × 1080 px')
  await expect(ed.getByRole('radio', { name: 'Fill', exact: true })).toBeChecked()
  await expect(ed.getByTestId('resize-summary')).toContainText('1600 × 1200')
  await expect(ed.getByTestId('resize-estimate')).toHaveText(/^\d+(\.\d)? (KB|MB)$/, { timeout: 30_000 })
  await expect(foot.getByRole('status')).toHaveText('Not applied')
  await expect(apply).toBeInViewport()
  await shotThemes(page, info, 'pictures-40-resize-preset')
  // Cancel puts the size back.
  await foot.getByRole('button', { name: 'Cancel' }).click()
  await expect(size).toHaveText('1600 × 1200 px')
  await expect(apply).toBeDisabled()
  // Enlarging is a percentage over 100.
  await ed.getByRole('button', { name: 'Percentage' }).click()
  await ed.getByRole('button', { name: '200%' }).click()
  await expect(size).toHaveText('3200 × 2400 px')
  await ed.getByRole('button', { name: 'Pixels' }).click()
  await ed.getByLabel('Width (px)', { exact: true }).fill('800')
  await expect(size).toHaveText('800 × 600 px')
  await apply.click()
  await expect(foot.getByRole('status')).toHaveText('800 × 600 px')
  await expect(apply).toBeDisabled()
  // Save asks, with the sizes before and after; nothing is written yet.
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  const dlg = page.getByRole('dialog', { name: 'Save', exact: true })
  const summary = dlg.getByTestId('save-summary')
  await expect(summary).toContainText('1600 × 1200 → 800 × 600 px')
  await expect(summary).toContainText(/JPEG · \d+(\.\d)? (KB|MB)/, { timeout: 30_000 })
  await shot(page, info, 'pictures-41-save-summary')
  await dlg.getByRole('button', { name: 'Cancel' }).click()
  await expect(dlg).toHaveCount(0)
  expect((await (await page.request.get('/api/v1/files/content?path=/tools.jpg')).body()).equals(original)).toBe(true)
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await dlg.getByRole('button', { name: 'Replace' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  const vers = await (await page.request.get('/api/v1/files/versions?path=/tools.jpg')).json()
  expect(vers.versions.length).toBe(1)
  const list = await (await page.request.get('/api/v1/files/list?path=/')).json()
  const id = list.children.find((f: { name: string }) => f.name === 'tools.jpg').id
  expect(await (await page.request.get(`/api/v1/pictures/${id}`)).json()).toMatchObject({ width: 800, height: 600 })
  expect(policy).toEqual([])
})

// Rotate by any angle with the corners kept in a colour, the colour
// picker on the result, and converting: a GIF compressed to a file size,
// then an icon saved as a copy.
test('the picture editor turns by any angle, picks colours and converts', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  await page.goto('/')
  // Red on the left, blue on the right.
  const png = Buffer.from(await page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 400
    c.height = 300
    const g = c.getContext('2d')!
    g.fillStyle = '#d32f2f'
    g.fillRect(0, 0, 200, 300)
    g.fillStyle = '#1976d2'
    g.fillRect(200, 0, 200, 300)
    return c.toDataURL('image/png').split(',')[1]
  }), 'base64')
  await setup(page, baseURL!, info, { 'turn.png': png })
  test.skip(!(await (await page.request.get('/api/v1/auth/me')).json()).pictures, 'no picture engine')
  const v = await open(page, 'turn.png')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit turn.png' })
  await expect(ed.locator('canvas.ed-canvas')).toHaveAttribute('data-drawn', /\d+/)

  // Any angle: the corners kept, in black; the picture grows to 496 × 460.
  await ed.getByRole('tab', { name: 'Rotate' }).click()
  await ed.getByRole('button', { name: 'Fill', exact: true }).click()
  await ed.getByLabel('Angle in degrees').fill('30')
  await ed.getByRole('radio', { name: 'Black' }).click()
  await expect(ed.getByRole('slider', { name: 'Angle', exact: true })).toHaveValue('30')
  await shotThemes(page, info, 'pictures-42-rotate-angle')
  await ed.getByRole('tab', { name: 'Resize' }).click()
  await expect(ed.getByLabel('Result size')).toHaveText('496 × 460 px')

  // The colour picker reads the edited picture: red left of the middle,
  // black in a corner.
  await ed.getByRole('tab', { name: 'Colour' }).click()
  const layer = ed.getByTestId('picker')
  const lb = (await layer.boundingBox())!
  await page.mouse.click(lb.x + lb.width * 0.35, lb.y + lb.height * 0.5)
  const hex = ed.locator('.ed-picked strong')
  await expect(hex).toHaveText(/^#[0-9A-F]{6}$/)
  const rgb = (h: string) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16))
  const [r, g, b] = rgb(await hex.innerText())
  expect(r).toBeGreaterThan(170)
  expect(g).toBeLessThan(90)
  expect(b).toBeLessThan(90)
  const corner = (await layer.boundingBox())!
  await page.mouse.click(corner.x + 3, corner.y + 3)
  await expect(hex).toHaveText(/^#0[0-9A-F]0[0-9A-F]0[0-9A-F]$/)
  await expect(ed.getByRole('list', { name: 'Recent colours' }).getByRole('listitem')).toHaveCount(2)
  await expect(ed.getByLabel('RGB')).toHaveText(/^rgb\(\d+ \d+ \d+\)$/)
  await shotThemes(page, info, 'pictures-43-colour-picker')

  // Export: a GIF under 20 KB (smaller, as GIF has no quality), then an
  // icon, its largest square 256.
  await ed.getByRole('tab', { name: 'Export' }).click()
  await ed.getByRole('radio', { name: 'GIF' }).click()
  await ed.getByRole('button', { name: 'To a file size' }).click()
  await ed.getByLabel('Largest file (KB)').fill('20')
  const estimate = ed.getByTestId('estimate')
  await expect(estimate).toHaveText(/→ \d+(\.\d)? KB · \d+ × \d+$/, { timeout: 30_000 })
  const kb = Number(/→ (\d+(?:\.\d)?) KB/.exec(await estimate.innerText())![1])
  expect(kb).toBeLessThanOrEqual(20)
  await shot(page, info, 'pictures-44-export-gif-size')
  await ed.getByRole('radio', { name: 'ICO' }).click()
  await expect(ed.getByRole('button', { name: 'To a file size' })).toHaveCount(0)
  await expect(estimate).toHaveText(/· 256 × 256$/, { timeout: 30_000 })
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  const saveAs = page.getByRole('dialog', { name: 'Save as copy' })
  await expect(saveAs.getByTestId('save-summary')).toContainText('ICO')
  await expect(saveAs.getByLabel('Name')).toHaveValue('turn (edited).ico')
  await saveAs.getByRole('button', { name: 'Save' }).click()
  await expect(ed).toHaveCount(0, { timeout: 30_000 })
  const icon = await page.request.get('/api/v1/files/content?path=' + encodeURIComponent('/turn (edited).ico'))
  expect([...(await icon.body()).subarray(0, 4)]).toEqual([0, 0, 1, 0])
  expect((await (await page.request.get('/api/v1/files/content?path=/turn.png')).body()).equals(png)).toBe(true)
  expect(policy).toEqual([])
})

// The server's render matches the live preview: the same edit saved as a
// PNG copy, scaled to the preview's size, differs on average by a few
// levels at most.
test('the preview matches the saved picture', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'once is enough')
  await page.goto('/')
  await setup(page, baseURL!, info, { 'm.jpg': await photo(page, 1200, 900, 5, false) })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server')
  const v = await open(page, 'm.jpg')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit m.jpg' })
  await ed.getByRole('tab', { name: 'Rotate' }).click()
  await ed.getByRole('button', { name: 'Turn left' }).click()
  await ed.getByRole('tab', { name: 'Adjust' }).click()
  for (const [label, value] of [['Exposure', '35'], ['Contrast', '25'], ['Highlights', '-30'], ['Shadows', '30'], ['Saturation', '-35'], ['Warmth', '40']]) {
    await ed.getByRole('slider', { name: label, exact: true }).fill(value)
  }
  await ed.getByRole('tab', { name: 'Export' }).click()
  await ed.getByRole('radio', { name: 'PNG' }).click()
  await page.waitForTimeout(300)
  // The preview's pixels, kept in the page for after the save.
  await ed.locator('canvas.ed-canvas').evaluate(async (c: HTMLCanvasElement) => { (window as unknown as { preview: ImageBitmap }).preview = await createImageBitmap(c) })
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('dialog', { name: 'm (edited).png' })).toBeVisible({ timeout: 30_000 })
  const diff = await page.evaluate(async () => {
    const a = (window as unknown as { preview: ImageBitmap }).preview
    const b = await createImageBitmap(await (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/m (edited).png'))).blob())
    const read = (bm: ImageBitmap) => {
      const c = new OffscreenCanvas(a.width, a.height)
      const g = c.getContext('2d')!
      g.drawImage(bm, 0, 0, a.width, a.height)
      return g.getImageData(0, 0, a.width, a.height).data
    }
    const pa = read(a)
    const pb = read(b)
    let sum = 0
    const signed = [0, 0, 0]
    for (let i = 0; i < pa.length; i += 4) {
      for (let c = 0; c < 3; c++) {
        sum += Math.abs(pa[i + c] - pb[i + c])
        signed[c] += pa[i + c] - pb[i + c]
      }
    }
    const n = pa.length / 4
    return { mean: sum / n / 3, signed: signed.map((v) => (v / n).toFixed(2)), size: [a.width, a.height, b.width, b.height] }
  })
  console.log('preview match', JSON.stringify(diff))
  info.annotations.push({ type: 'match', description: `mean difference ${diff.mean.toFixed(2)} levels, by channel ${diff.signed.join(' ')} (preview ${diff.size[0]}x${diff.size[1]}, saved ${diff.size[2]}x${diff.size[3]})` })
  expect(diff.size[2] / diff.size[3]).toBeCloseTo(diff.size[0] / diff.size[1], 2)
  expect(diff.mean).toBeLessThan(3)
})

// Redaction is burnt in: the saved copy's box is black whatever was under
// it, and its details are gone.
test('redaction removes the pixels', async ({ page, baseURL }, info) => {
  test.skip(isPhone(info), 'redaction is a computer tool')
  await page.goto('/')
  await setup(page, baseURL!, info, { 'r.jpg': testdata('camera.jpg') })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server')
  const v = await open(page, 'r.jpg')
  await v.getByRole('button', { name: 'Edit' }).click()
  const ed = page.getByRole('dialog', { name: 'Edit r.jpg' })
  await ed.getByRole('tab', { name: 'Markup' }).click()
  await ed.getByRole('radio', { name: 'Redact' }).click()
  const lb = (await ed.getByTestId('markup').boundingBox())!
  await page.mouse.move(lb.x + 2, lb.y + 2)
  await page.mouse.down()
  await page.mouse.move(lb.x + lb.width / 2, lb.y + lb.height / 2, { steps: 4 })
  await page.mouse.up()
  await ed.getByRole('tab', { name: 'Export' }).click()
  await ed.getByRole('radio', { name: 'PNG' }).click()
  await expect(ed.getByText('Redacted pictures omit camera and location details.')).toBeVisible()
  await expect(ed.getByRole('radio', { name: 'Keep all' })).toHaveCount(0)
  await ed.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('dialog', { name: 'Save as copy' }).getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('dialog', { name: 'r (edited).png' })).toBeVisible({ timeout: 30_000 })
  const left = await page.evaluate(async () => {
    const bm = await createImageBitmap(await (await fetch('/api/v1/files/content?path=' + encodeURIComponent('/r (edited).png'))).blob())
    const c = new OffscreenCanvas(bm.width, bm.height)
    const g = c.getContext('2d')!
    g.drawImage(bm, 0, 0)
    const d = g.getImageData(4, 4, Math.floor(bm.width / 2) - 8, Math.floor(bm.height / 2) - 8).data
    let notBlack = 0
    for (let i = 0; i < d.length; i += 4) if (d[i] + d[i + 1] + d[i + 2] > 0) notBlack++
    return notBlack
  })
  expect(left).toBe(0)
  const saved = (await (await page.request.get('/api/v1/files/list?path=/')).json()).children.find((c: { name: string }) => c.name === 'r (edited).png')
  const details = await (await page.request.get(`/api/v1/pictures/${saved.id}`)).json()
  expect(details.camera).toBeUndefined()
})

test('batch actions on a selection', async ({ page, baseURL }, info) => {
  await page.goto('/')
  await setup(page, baseURL!, info, { 'p1.jpg': await photo(page, 1200, 800, 6), 'p2.jpg': await photo(page, 1000, 1000, 7), 'p3.heic': testdata('scene.heic') })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server')
  for (const n of ['p1.jpg', 'p2.jpg', 'p3.heic']) {
    await page.getByRole('row').filter({ has: page.getByRole('link', { name: n, exact: true }) }).getByRole('checkbox').dispatchEvent('click')
  }
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Edit pictures' }).click()
  const dlg = page.getByRole('dialog', { name: 'Edit 3 pictures' })
  await dlg.getByRole('tab', { name: 'Convert' }).click()
  await dlg.getByLabel('Format').selectOption('webp')
  await shot(page, info, 'pictures-20-batch')
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(dlg.getByTestId('batch-count')).toHaveText('3 of 3', { timeout: 60_000 })
  await shot(page, info, 'pictures-21-batch-done')
  await dlg.locator('.actions').getByRole('button', { name: 'Close' }).click()
  for (const n of ['p1.webp', 'p2.webp', 'p3.webp']) await expect(page.getByRole('link', { name: n, exact: true })).toBeVisible()
})

// Resizing a selection: the longest side (a portrait's height, not its
// width: the old dialog's bug), a preset, fill and crop with a position,
// the live estimate, and replacing with the old picture kept as a
// version.
test('batch resize', async ({ page, baseURL }, info) => {
  await page.goto('/')
  await setup(page, baseURL!, info, { 'wide.jpg': await photo(page, 1600, 1000, 3), 'tall.jpg': await photo(page, 900, 1500, 4) })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server')
  for (const n of ['wide.jpg', 'tall.jpg']) {
    await page.getByRole('row').filter({ has: page.getByRole('link', { name: n, exact: true }) }).getByRole('checkbox').dispatchEvent('click')
  }
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Edit pictures' }).click()
  const dlg = page.getByRole('dialog', { name: 'Edit 2 pictures' })
  await expect(dlg.getByRole('tab', { name: 'Resize' })).toHaveAttribute('aria-selected', 'true')
  await dlg.getByLabel('Preset').selectOption('email')
  await expect(dlg.getByLabel('Longest side')).toHaveValue('1280')
  // The estimate is the first picture's (by name, tall.jpg): a portrait
  // of 900 x 1500 whose longer side becomes 1280.
  await expect(dlg.getByTestId('estimate')).toContainText('768 × 1280', { timeout: 30_000 })
  await shot(page, info, 'image-tools-01-resize-preset')
  await dlg.getByRole('tab', { name: 'Width and height' }).click()
  await dlg.getByLabel('Width').fill('600')
  await dlg.getByLabel('Height').fill('600')
  await dlg.getByLabel('Fit').selectOption('cover')
  await dlg.getByRole('radio', { name: 'Top left' }).click()
  await expect(dlg.getByTestId('estimate')).toContainText('600 × 600', { timeout: 30_000 })
  await shot(page, info, 'image-tools-02-resize-fill')
  // Back to the longest side, replacing the pictures.
  await dlg.getByRole('tab', { name: 'Longest side' }).click()
  await dlg.getByLabel('Longest side').fill('500')
  await dlg.getByLabel('Replace').check()
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(dlg.getByTestId('batch-count')).toHaveText('2 of 2', { timeout: 60_000 })
  await shot(page, info, 'image-tools-03-resize-done')
  await dlg.locator('.actions').getByRole('button', { name: 'Close' }).click()
  const list = await (await page.request.get('/api/v1/files/list?path=%2F')).json()
  const byName = Object.fromEntries((list.children as { name: string; id: number }[]).map((i) => [i.name, i.id]))
  const sizeOf = async (n: string) => { const p = await (await page.request.get(`/api/v1/pictures/${byName[n]}`)).json(); return [p.width, p.height] }
  expect(await sizeOf('wide.jpg')).toEqual([500, 313])
  expect(await sizeOf('tall.jpg')).toEqual([300, 500])
  const vers = await (await page.request.get('/api/v1/files/versions?path=' + encodeURIComponent('/tall.jpg'))).json()
  expect(vers.versions.length).toBe(1)
})

// Frame: a wide picture padded to a square with a border, and a picture
// watermark chosen from Files, both as copies.
test('batch frame and picture watermark', async ({ page, baseURL }, info) => {
  await page.goto('/')
  await setup(page, baseURL!, info, { 'wide.jpg': await photo(page, 800, 400, 5), 'logo.png': testdata('alpha.png') })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server')
  const select = async (n: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name: n, exact: true }) }).getByRole('checkbox').dispatchEvent('click')
  await select('wide.jpg')
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Edit pictures' }).click()
  let dlg = page.getByRole('dialog', { name: 'Edit 1 picture' })
  await dlg.getByRole('tab', { name: 'Frame' }).click()
  await dlg.getByLabel('Ratio').selectOption('1:1')
  await dlg.getByRole('slider', { name: 'Border' }).fill('5')
  await dlg.getByRole('radio', { name: 'Black' }).click()
  await shot(page, info, 'image-tools-04-frame')
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(dlg.getByTestId('batch-count')).toHaveText('1 of 1', { timeout: 60_000 })
  await dlg.locator('.actions').getByRole('button', { name: 'Close' }).click()
  const list = async () => Object.fromEntries(((await (await page.request.get('/api/v1/files/list?path=%2F')).json()).children as { name: string; id: number }[]).map((i) => [i.name, i.id]))
  let ids = await list()
  const framed = await (await page.request.get(`/api/v1/pictures/${ids['wide (edited).jpg']}`)).json()
  expect([framed.width, framed.height]).toEqual([880, 880])

  // The selection outlives the batch: leave it, then pick wide.jpg again.
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Done' }).click()
  await select('wide.jpg')
  await page.getByRole('toolbar', { name: 'Selection' }).getByRole('button', { name: 'Edit pictures' }).click()
  dlg = page.getByRole('dialog', { name: 'Edit 1 picture' })
  await dlg.getByRole('tab', { name: 'Watermark' }).click()
  await dlg.getByRole('tab', { name: 'Picture' }).click()
  const pick = page.getByRole('dialog', { name: 'Watermark picture' })
  await pick.getByRole('option', { name: /logo\.png/ }).click()
  await expect(dlg.getByText('logo.png')).toBeVisible()
  await shot(page, info, 'image-tools-05-watermark-picture')
  await dlg.getByRole('button', { name: 'Start' }).click()
  await expect(dlg.getByTestId('batch-count')).toHaveText('1 of 1', { timeout: 60_000 })
  await expect(dlg.locator('.batch-items li.done')).toHaveCount(1)
  await dlg.locator('.actions').getByRole('button', { name: 'Close' }).click()
  ids = await list()
  expect(Object.keys(ids).filter((n) => n.startsWith('wide (edited)'))).toHaveLength(2)
})

test('SVG: safe, with a code view', async ({ page, baseURL }, info) => {
  const outside: string[] = []
  const dialogs: string[] = []
  page.on('request', (r) => { if (!r.url().startsWith(baseURL!) && !r.url().startsWith('data:') && !r.url().startsWith('blob:')) outside.push(r.url()) })
  page.on('dialog', (d) => { dialogs.push(d.message()); void d.dismiss() })
  await page.goto('/')
  const hostile = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="200" height="120" onload="alert('onload')">
<script>alert('script'); fetch('https://evil.example/s')</script>
<foreignObject width="200" height="120"><iframe xmlns="http://www.w3.org/1999/xhtml" src="https://evil.example/f"></iframe></foreignObject>
<image href="https://evil.example/i.png" width="10" height="10"/>
<style>@import url(https://evil.example/c.css);</style>
<rect width="200" height="120" fill="#2e7d32"/><circle cx="100" cy="60" r="40" fill="#fdd835"/></svg>`
  await setup(page, baseURL!, info, { 'logo.svg': hostile })
  const boot = await (await page.request.get('/api/v1/auth/me')).json()
  test.skip(!boot.pictures, 'no picture engine on this test server')
  const v = await open(page, 'logo.svg')
  await shot(page, info, 'pictures-30-svg-viewer')
  await v.getByRole('button', { name: 'Code' }).click()
  const code = page.getByRole('dialog', { name: 'Code of logo.svg' })
  if (isPhone(info)) await code.getByRole('tab', { name: 'Preview' }).click()
  await expect(code.getByTestId('svg-preview')).toBeVisible()
  await expect(code.getByTestId('svg-removed')).toContainText('script')
  await shot(page, info, 'pictures-31-svg-code')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.waitForTimeout(400) // the colours' transition
  await shot(page, info, 'pictures-32-svg-code-dark')
  await page.emulateMedia({ colorScheme: 'light' })
  if (isPhone(info)) await code.getByRole('tab', { name: 'Code' }).click()
  // Edit the code: the preview follows; Save makes a version.
  const text = code.getByLabel('SVG code')
  await text.fill((await text.inputValue()).replace('#2e7d32', '#1565c0'))
  if (isPhone(info)) {
    await page.goBack()
    await page.getByRole('dialog', { name: 'Discard changes' }).getByRole('button', { name: 'Cancel' }).click()
    await expect(text).toHaveValue(/#1565c0/)
  }
  await code.getByRole('button', { name: 'Save' }).click()
  await expect(code).toHaveCount(0)
  const vers = await (await page.request.get('/api/v1/files/versions?path=/logo.svg')).json()
  expect(vers.versions.length).toBe(1)
  // Clean: the saved file loses what was removed.
  await page.getByRole('dialog', { name: 'logo.svg', exact: true }).getByRole('button', { name: 'Code' }).click()
  await page.getByRole('dialog', { name: 'Code of logo.svg' }).getByRole('button', { name: 'Clean' }).click()
  await expect(page.getByRole('dialog', { name: 'Code of logo.svg' })).toHaveCount(0)
  const saved = await (await page.request.get('/api/v1/files/content?path=/logo.svg')).text()
  expect(saved).not.toContain('script')
  expect(saved).toContain('#1565c0')
  expect(outside).toEqual([])
  expect(dialogs).toEqual([])
})
