// Driving the PDF workspace's pages in browser tests (pdf-fidelity.spec.ts,
// pdf-textedit.spec.ts): opening a PDF, waiting for a page to be drawn,
// keeping its pixels and comparing them later outside the boxes an edit
// may change, clicking and dragging at fractions of a page.
import { expect, request, type Locator, type Page, type TestInfo } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'

export type Rect = [number, number, number, number]

export const canvasOf = (n: number) => `.page[data-page-number="${n}"] .canvasWrapper canvas`

export async function open(page: Page, id: number) {
  await page.goto(`/pdf/${id}`)
  await expect(page.locator(canvasOf(1)).first()).toBeVisible({ timeout: 30_000 })
  await settle(page, 1)
}

// settle waits until page n's canvas has been drawn and stays the same.
export async function settle(page: Page, n: number) {
  let last = ''
  await expect.poll(async () => {
    const now = await page.evaluate((sel) => {
      const c = document.querySelector(sel) as HTMLCanvasElement | null
      return c && c.width > 0 ? c.toDataURL().slice(-200) + c.width : ''
    }, canvasOf(n))
    const same = now !== '' && now === last
    last = now
    return same
  }, { timeout: 30_000, intervals: [300] }).toBe(true)
}

// goToPage brings page n to the top of the view through the toolbar's
// page field, and again if the view went elsewhere meanwhile: a file
// just changed opens its new version a moment after the server has it,
// back at the scroll it was left at, and a jump made before that moment
// was undone by it (pdf-fidelity's moved pages, by a few milliseconds).
export async function goToPage(page: Page, n: number) {
  const field = page.getByLabel('Page', { exact: true })
  await expect.poll(async () => {
    const near = await page.evaluate((n) => {
      const el = document.querySelector(`.page[data-page-number="${n}"]`)
      const v = document.querySelector('.pdf-scroll')
      if (!el || !v) return false
      const d = el.getBoundingClientRect().top - v.getBoundingClientRect().top
      // At the top, or as near it as the last pages can come.
      return d > -40 && (d < 120 || v.scrollTop + v.clientHeight >= v.scrollHeight - 2)
    }, n)
    if (near) return true
    // The field shows the page in view and acts only on a change: from
    // that page, by way of a neighbour.
    if ((await field.inputValue()) === String(n)) await field.fill(String(n === 1 ? 2 : n - 1))
    await field.fill(String(n))
    return false
  }, { timeout: 30_000, intervals: [300] }).toBe(true)
}

// The drawing tools, under Annotate in the phone's row.
const annotations = ['Highlight', 'Draw', 'Text box', 'Stamp', 'Comment']

// toolButton is a button of the workspace's tools by its label: in the
// row, or (on a phone, PhoneTools) under Annotate or More, which it opens.
export async function toolButton(page: Page, label: string) {
  const bar = page.getByRole('toolbar', { name: 'PDF tools' })
  const b = bar.getByRole('button', { name: label, exact: true })
  const more = bar.getByRole('button', { name: 'More', exact: true })
  if (!(await more.isVisible()) || (await b.isVisible())) return b
  await bar.getByRole('button', { name: annotations.includes(label) ? 'Annotate' : 'More', exact: true }).click()
  await expect(b).toBeVisible()
  return b
}

export const tool = async (page: Page, label: string) => (await toolButton(page, label)).click()

// keep stores page n's canvas pixels in the page under name. Like
// differs, it settles again when the canvas was swapped in between.
export async function keep(page: Page, n: number, name: string) {
  for (let i = 0; i < 10; i++) {
    await settle(page, n)
    const kept = await page.evaluate(([sel, name]) => {
      const c = document.querySelector(sel) as HTMLCanvasElement | null
      if (!c) return false
      const d = c.getContext('2d')!.getImageData(0, 0, c.width, c.height)
      const w = window as unknown as { __kept?: Record<string, { w: number; h: number; data: Uint8ClampedArray }> }
      w.__kept ??= {}
      w.__kept[name] = { w: c.width, h: c.height, data: d.data }
      return true
    }, [canvasOf(n), name] as const)
    if (kept) return
  }
  throw new Error(`page ${n}'s canvas kept disappearing`)
}

// differs compares page n's canvas now with the kept one: pixels that
// differ outside the boxes (points from the page's top-left, grown by
// 2 points for anti-aliasing) and inside them. pageWidth is the page's
// width in points (the canvas's scale follows from it).
export async function differs(page: Page, n: number, name: string, boxes: Rect[], pageWidth: number) {
  // pdf.js swaps a page's canvas when it draws it again (a new version, a
  // sharper one after zooming): a moment without one is waited out, never
  // read as a failure.
  for (let i = 0; ; i++) {
    await settle(page, n)
    const d = await compare(page, n, name, boxes, pageWidth)
    if (d || i >= 10) return d ?? { sized: false, outside: -1, inside: -1, where: [] as number[] }
  }
}

async function compare(page: Page, n: number, name: string, boxes: Rect[], pageWidth: number) {
  return page.evaluate(([sel, name, boxes, pageWidth]) => {
    const c = document.querySelector(sel) as HTMLCanvasElement | null
    if (!c) return null
    const kept = (window as unknown as { __kept: Record<string, { w: number; h: number; data: Uint8ClampedArray }> }).__kept[name]
    if (kept.w !== c.width || kept.h !== c.height) return { sized: false, outside: -1, inside: -1, where: [] as number[] }
    const now = c.getContext('2d')!.getImageData(0, 0, c.width, c.height).data
    const k = c.width / pageWidth
    const inBox = (x: number, y: number) => boxes.some((b) => x >= (b[0] - 2) * k && x <= (b[2] + 2) * k && y >= (b[1] - 2) * k && y <= (b[3] + 2) * k)
    let outside = 0
    let inside = 0
    // Where the pixels outside differ, in points (for the message).
    const where = [Infinity, Infinity, -Infinity, -Infinity]
    for (let y = 0; y < c.height; y++) {
      for (let x = 0; x < c.width; x++) {
        const i = (y * c.width + x) * 4
        if (now[i] === kept.data[i] && now[i + 1] === kept.data[i + 1] && now[i + 2] === kept.data[i + 2]) continue
        if (inBox(x, y)) inside++
        else {
          outside++
          where[0] = Math.min(where[0], x / k); where[1] = Math.min(where[1], y / k)
          where[2] = Math.max(where[2], x / k); where[3] = Math.max(where[3], y / k)
        }
      }
    }
    return { sized: true, outside, inside, where: outside ? where.map((v) => Math.round(v)) : [] }
  }, [canvasOf(n), name, boxes, pageWidth] as const)
}

// waitForChange waits until page n's canvas differs from the kept one
// (the new version is drawn).
export async function waitForChange(page: Page, n: number, name: string, pageWidth: number) {
  // A moment without a canvas (pdf.js swapping it) is not a change yet.
  await expect.poll(async () => {
    const d = await compare(page, n, name, [], pageWidth)
    return d !== null && (!d.sized || d.outside > 0)
  }, { timeout: 60_000, intervals: [500] }).toBe(true)
}

// inView scrolls the pages so a point of page n (fractions of its size)
// is in the middle of the view, when it is not in view already: a phone
// keeps the zoom it had after a block was edited.
export async function inView(page: Page, n: number, x: number, y: number) {
  await page.evaluate(([n, x, y]) => {
    const scroller = document.querySelector('.pdf-scroll') as HTMLElement
    const r = (document.querySelector(`.page[data-page-number="${n}"]`) as HTMLElement).getBoundingClientRect()
    const v = scroller.getBoundingClientRect()
    const px = r.left + r.width * x
    const py = r.top + r.height * y
    if (px < v.left + 8 || px > v.right - 8) scroller.scrollLeft += px - (v.left + v.width / 2)
    if (py < v.top + 8 || py > v.bottom - 8) scroller.scrollTop += py - (v.top + v.height / 2)
  }, [n, x, y] as const)
}

// pageBox is page n's box on screen. After a save the viewer opens the
// file's new version and makes its pages anew, so a page found a moment
// before can be gone when its box is read (null: pdf-edit's "a click right
// after a save" on GitHub's runners); it is read again until a page is
// there.
export async function pageBox(page: Page, n: number) {
  let b: Awaited<ReturnType<Locator['boundingBox']>> = null
  await expect.poll(async () => (b = await page.locator(`.page[data-page-number="${n}"]`).boundingBox()) !== null, { timeout: 15_000, intervals: [50] }).toBe(true)
  return b!
}

// clickAt clicks a point of page n, as fractions of its size.
export async function clickAt(page: Page, n: number, x: number, y: number) {
  await inView(page, n, x, y)
  const b = await pageBox(page, n)
  await page.mouse.click(b.x + b.width * x, b.y + b.height * y)
}

export async function drag(page: Page, n: number, from: [number, number], to: [number, number]) {
  await inView(page, n, (from[0] + to[0]) / 2, (from[1] + to[1]) / 2)
  const b = await pageBox(page, n)
  await page.mouse.move(b.x + b.width * from[0], b.y + b.height * from[1])
  await page.mouse.down()
  await page.mouse.move(b.x + b.width * to[0], b.y + b.height * to[1], { steps: 6 })
  await page.mouse.up()
}

// showLine scrolls the workspace so a line (points from the page's top)
// is in the upper part of the view, for the screenshots.
export async function showLine(page: Page, rect: Rect, pageWidth: number) {
  await page.evaluate(([rect, pageWidth, sel]) => {
    const c = document.querySelector(sel) as HTMLCanvasElement
    const scroller = document.querySelector('.pdf-scroll') as HTMLElement
    const k = c.getBoundingClientRect().width / pageWidth
    scroller.scrollTop += c.getBoundingClientRect().top + rect[1] * k - scroller.getBoundingClientRect().top - 220
  }, [rect, pageWidth, canvasOf(1)] as const)
}


// Para is a text block as the server lists it (/pdf/{id}/paragraphs).
export type Para = { paragraph: number; text: string; editor_text: string; rect: Rect; size: number }

// paragraphs lists page n's blocks through the API context's fetch.
export async function paragraphs(json: (method: string, path: string) => Promise<{ paragraphs: Para[] }>, id: number, n = 1) {
  return (await json('GET', `/pdf/${id}/paragraphs?page=${n}`)).paragraphs
}

// startText turns on the Edit mode, in which text is edited in place. On
// a phone the panel takes the lower part of the screen (the pages end
// above it); blocks above it are tapped.
export async function startText(page: Page) {
  await tool(page, 'Edit text and pictures')
  // The editor's layer is there (its code loads when editing starts).
  await expect(page.locator('.pdf-textlayer')).toBeAttached({ timeout: 30_000 })
}

// pointIn is the screen point at fractions (fx, fy) of a box given in
// points on page n (pageWidth points wide).
export async function pointIn(page: Page, n: number, r: Rect, fx: number, fy: number, pageWidth: number) {
  const b = await pageBox(page, n)
  const k = b.width / pageWidth
  return { x: b.x + (r[0] + (r[2] - r[0]) * fx) * k, y: b.y + (r[1] + (r[3] - r[1]) * fy) * k }
}

// editor is the field of the block being edited.
export const editor = (page: Page) => page.locator('textarea.pdf-te-input')

// touchBar is the bar on the keyboard while a block of page n is edited
// on a touch screen (Cancel, Bold, Italic, Done).
export const touchBar = (page: Page, n = 1) => page.getByRole('toolbar', { name: `Text on page ${n}` })

// session is a person's API client, for set-up and checks.
export async function session(baseURL: string, login: string) {
  const ctx = await request.newContext({ baseURL, extraHTTPHeaders: { Origin: baseURL } })
  const res = await ctx.post('/api/v1/auth/signin', { data: { login, password } })
  const h = { 'X-CSRF-Token': (await res.json()).csrf as string }
  const json = async (method: string, path: string, data?: unknown) => {
    const r = await ctx.fetch('/api/v1' + path, { method, data, headers: h })
    if (r.status() >= 400) throw new Error(`${method} ${path}: ${r.status()} ${await r.text()}`)
    return r.json()
  }
  return {
    json,
    upload: async (path: string, data: Buffer) => {
      const r = await ctx.put(`/api/v1/files/content?path=${encodeURIComponent(path)}`, { data, headers: h })
      expect(r.status(), await r.text()).toBeLessThan(300)
      return (await r.json()).id as number
    },
    paragraphs: (id: number, page = 1) => paragraphs(json, id, page),
    // get is the bytes an API address answers with (a picture).
    get: async (path: string) => {
      const r = await ctx.get('/api/v1' + path)
      expect(r.status(), path).toBe(200)
      return r.body()
    },
    // raw is a file's bytes as stored.
    raw: async (path: string) => (await ctx.get(`/api/v1/files/content?path=${encodeURIComponent(path)}`)).body(),
    versions: async (path: string) => ((await json('GET', `/files/versions?path=${encodeURIComponent(path)}`)).versions as unknown[]).length,
  }
}

export async function person(page: Page, info: TestInfo, baseURL: string, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name)
  await signIn(page, name, password)
  await signedIn(page)
  return session(baseURL, name)
}

// panelOverlaps lists the pairs of controls in the panel whose boxes overlap by
// more than a pixel each way (neither inside the other: a label around its
// box is one control), and the controls reaching outside the panel's
// sides. Hidden and zero-sized elements are left out.
export async function panelOverlaps(page: Page) {
  return page.locator('aside.pdf-panel').evaluate((panel) => {
    const sel = 'input:not([type=hidden]), select, textarea, button, label, h2, h3, p, .field, ul.pdf-list, ul.pdf-chips, .pdf-row'
    const els = [...panel.querySelectorAll<HTMLElement>(sel)].filter((e) => {
      const r = e.getBoundingClientRect()
      const s = getComputedStyle(e)
      return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'
    })
    const name = (e: HTMLElement) => `${e.tagName.toLowerCase()}${e.className && typeof e.className === 'string' ? '.' + e.className.split(' ')[0] : ''} "${(e.getAttribute('aria-label') ?? e.textContent ?? '').trim().slice(0, 30)}"`
    const box = panel.getBoundingClientRect()
    // The panel's head stays at the top while its content scrolls under
    // it: what is under the head is out of sight, not overlapped.
    const head = panel.querySelector('.pdf-panel-head')!
    const top = head.getBoundingClientRect().bottom
    const seen = (e: HTMLElement) => {
      let r = e.getBoundingClientRect()
      // A box or a radio is drawn 20px inside a clear border that makes
      // its touch area 44px (styles.css): the drawn box is what must not
      // overlap.
      if (e instanceof HTMLInputElement && (e.type === 'checkbox' || e.type === 'radio')) {
        const b = parseFloat(getComputedStyle(e).borderTopWidth) || 0
        r = new DOMRect(r.left + b, r.top + b, r.width - 2 * b, r.height - 2 * b)
      }
      if (head.contains(e)) return r
      return r.bottom <= top ? null : new DOMRect(r.left, Math.max(r.top, top), r.width, r.bottom - Math.max(r.top, top))
    }
    const bad: string[] = []
    for (const e of els) {
      const r = e.getBoundingClientRect()
      if (r.left < box.left - 0.5 || r.right > box.right + 0.5) bad.push(`outside the panel: ${name(e)}`)
    }
    for (let i = 0; i < els.length; i++) {
      for (let j = i + 1; j < els.length; j++) {
        const a = els[i]
        const b = els[j]
        if (a.contains(b) || b.contains(a)) continue
        // A control and the label that names it (a label's for, or the
        // field wrapper's own label) are one control.
        if (a.closest('label') && a.closest('label') === b.closest('label')) continue
        // A password box and its show button are one control too: the
        // button stands inside the box (ui.tsx PasswordField).
        if (a.closest('.field-secret-box') && a.closest('.field-secret-box') === b.closest('.field-secret-box')) continue
        const p = seen(a)
        const q = seen(b)
        if (!p || !q) continue
        const w = Math.min(p.right, q.right) - Math.max(p.left, q.left)
        const h = Math.min(p.bottom, q.bottom) - Math.max(p.top, q.top)
        if (w > 1 && h > 1) bad.push(`${name(a)} overlaps ${name(b)}`)
      }
    }
    return bad
  })
}
