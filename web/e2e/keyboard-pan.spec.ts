// The on-screen keyboard and the person's own scrolling, on every screen
// (lib/viewport.ts installViewport): with the keyboard up, a swipe pans
// the page over the keyboard a frame at a time (Safari reports each as a
// visual viewport scroll). Nothing may scroll the page back against the
// finger. Maintainer, 2026-12-06, Safari on an iPhone, a long note: "With
// keyboard up and I swipe down to move up, page vibrates": the focused
// field (the whole note) was scrolled to its middle on every frame.
// Simulated in WebKit at iPhone size: a field taller than the screen in
// the app's own page, the keyboard as the visual viewport shrinking, the
// swipe as the document's scroll and the viewport's pan moving together.
import { expect, test } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique } from './helpers'

test('the keyboard up: a swipe over a long field is never pulled back', async ({ page, baseURL }, info) => {
  const name = unique(info, 'kbpan')
  await makeUser(baseURL!, name)
  await signIn(page, name, password)
  await signedIn(page)
  const got = await page.evaluate(async () => {
    // A long note's editor: taller than the screen, the caret at its top.
    const note = document.createElement('div')
    note.contentEditable = 'true'
    note.style.height = '3000px'
    note.textContent = 'A long note'
    document.body.prepend(note)
    note.focus()
    let calls = 0
    const real = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = function (this: Element, ...a: Parameters<typeof real>) { calls++; return real.apply(this, a) }
    const frame = () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    const vv = window.visualViewport!
    const h = innerHeight
    // The keyboard comes up.
    Object.defineProperty(vv, 'height', { configurable: true, get: () => h - 336 })
    vv.dispatchEvent(new Event('resize'))
    await frame()
    const atKeyboard = calls
    // The swipe: the person scrolls 20 px a frame, the view pans with it.
    const asked: number[] = []
    const got: number[] = []
    let y = document.scrollingElement!.scrollTop
    for (let i = 0; i < 15; i++) {
      y += 20
      document.scrollingElement!.scrollTop = y
      Object.defineProperty(vv, 'offsetTop', { configurable: true, get: () => (i % 2 ? 40 : 120) })
      vv.dispatchEvent(new Event('scroll'))
      await frame()
      asked.push(y)
      got.push(document.scrollingElement!.scrollTop)
    }
    Element.prototype.scrollIntoView = real
    return { atKeyboard, during: calls - atKeyboard, asked, got }
  })
  expect(got.during, 'scrolls into view during the swipe').toBe(0)
  expect(got.got, 'the page where the finger put it').toEqual(got.asked)
})
