// The six places of a one-time code (parts.tsx, CodeBoxes), as on the
// sign-in's second step: typed one digit at a time, pasted whole, pasted
// with a space, filled at once as a phone's autofill does, and taken
// back with Backspace. After each step every digit must be drawn inside
// its own place from the first, the caret in the next empty place (none
// after the sixth) and the field never scrolled sideways: on iPhone
// Safari the old letter-spaced field drew the digits one place to the
// right (2026-12-09). Runs at desktop and phone size in Chromium and on
// an iPhone in WebKit. The sign-in's answers are written here: only the
// step's own screen is under test.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { password, shot, signIn } from './helpers'

// Places reads what the screen draws: each place's box, the box of the
// digit drawn in it, whether its caret shows, and the field's scroll.
async function places(page: Page) {
  return page.locator('.sx-code-boxes').evaluate((boxes) => {
    const input = boxes.querySelector('input')!
    const cells = [...boxes.querySelectorAll('.sx-code-cell')].map((cell) => {
      const box = cell.getBoundingClientRect()
      let digit: { left: number; right: number; top: number; bottom: number } | null = null
      if (cell.textContent) {
        const range = document.createRange()
        range.selectNodeContents(cell)
        const r = range.getBoundingClientRect()
        digit = { left: r.left, right: r.right, top: r.top, bottom: r.bottom }
      }
      const caret = getComputedStyle(cell, '::before').content
      return { text: cell.textContent ?? '', box: { left: box.left, right: box.right, top: box.top, bottom: box.bottom }, digit, caret: caret !== 'none' && caret !== 'normal' }
    })
    const field = input.getBoundingClientRect()
    const all = boxes.getBoundingClientRect()
    const style = getComputedStyle(input)
    return {
      value: input.value, scrollLeft: input.scrollLeft, caretAt: input.selectionStart, focused: document.activeElement === input,
      fontSize: parseFloat(style.fontSize), painted: style.webkitTextFillColor !== 'rgba(0, 0, 0, 0)' && style.webkitTextFillColor !== 'transparent',
      covers: Math.abs(field.left - all.left) < 1 && Math.abs(field.right - all.right) < 1, cells,
    }
  })
}

// expectCode checks the places hold `code` as said above, then saves a
// picture of the step.
async function expectCode(page: Page, info: TestInfo, code: string, step: string) {
  await expect(page.getByLabel('Code')).toHaveValue(code)
  // The caret is put back after the last digit when the document's
  // selectionchange comes, which is after the press (parts.tsx): waited
  // for, then everything read at once.
  await expect.poll(async () => (await places(page)).caretAt, { message: `${step}: the caret after the last digit` }).toBe(code.length)
  const p = await places(page)
  expect(p.scrollLeft, `${step}: the field scrolled`).toBe(0)
  expect(p.fontSize, '16px or iOS zooms').toBeGreaterThanOrEqual(16)
  expect(p.painted, 'the field\'s own text is never painted').toBe(false)
  expect(p.covers, 'the field lies over all six places').toBe(true)
  expect(p.cells).toHaveLength(6)
  expect(p.caretAt, `${step}: the caret after the last digit`).toBe(code.length)
  for (const [i, cell] of p.cells.entries()) {
    expect(cell.text, `${step}: place ${i + 1}`).toBe(code[i] ?? '')
    if (cell.digit) {
      // Drawn wholly inside its own place, and centred in it.
      expect(cell.digit.left, `${step}: digit ${i + 1} left`).toBeGreaterThanOrEqual(cell.box.left)
      expect(cell.digit.right, `${step}: digit ${i + 1} right`).toBeLessThanOrEqual(cell.box.right)
      expect(cell.digit.top).toBeGreaterThanOrEqual(cell.box.top)
      expect(cell.digit.bottom).toBeLessThanOrEqual(cell.box.bottom)
      expect(Math.abs((cell.digit.left + cell.digit.right) / 2 - (cell.box.left + cell.box.right) / 2), `${step}: digit ${i + 1} centred`).toBeLessThan(2)
    }
    expect(cell.caret, `${step}: caret in place ${i + 1}`).toBe(p.focused && i === code.length)
  }
  // The places stand side by side, the first at the left.
  for (let i = 1; i < 6; i++) expect(p.cells[i].box.left).toBeGreaterThanOrEqual(p.cells[i - 1].box.right - 0.5)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
  await shot(page, info, `signin-code-${step}`)
}

// insert types text where the caret is as a paste does (one input
// event with the whole text), in every engine.
async function insert(page: Page, text: string) {
  await page.getByLabel('Code').evaluate((el, t) => { (el as HTMLInputElement).focus(); document.execCommand('insertText', false, t) }, text)
}

test.beforeEach(async ({ page }) => {
  await page.route('**/api/v1/auth/signin', (route) =>
    route.fulfill({ json: { signedIn: false, apps: [], unread: 0, mailUnread: 0, confirmed: false, pending: ['totp', 'backup_code'] } }))
  await signIn(page, 'anyone', password)
  await expect(page.getByRole('heading', { level: 1, name: 'Authenticator app' })).toBeVisible()
  await expect(page.getByLabel('Code')).toBeFocused()
})

test('typed one digit at a time, then taken back', async ({ page }, info) => {
  const code = page.getByLabel('Code')
  await expect(code).toHaveAttribute('autocomplete', 'one-time-code')
  await expect(code).toHaveAttribute('inputmode', 'numeric')
  await expectCode(page, info, '', 'empty')
  const digits = '928701'
  for (let n = 1; n <= 6; n++) {
    await page.keyboard.type(digits[n - 1])
    await expectCode(page, info, digits.slice(0, n), `typed-${n}`)
  }
  // A seventh digit and a letter are not taken.
  await page.keyboard.type('5')
  await page.keyboard.type('a')
  await expectCode(page, info, digits, 'typed-seventh')
  // A tap on the first place leaves the caret after the sixth digit.
  await page.locator('.sx-code-cell').first().click({ force: true })
  await expectCode(page, info, digits, 'tapped-first')
  for (let n = 5; n >= 0; n--) {
    await page.keyboard.press('Backspace')
    await expectCode(page, info, digits.slice(0, n), `backspace-${n}`)
  }
})

test('pasted whole, with a space, and filled as autofill does', async ({ page }, info) => {
  await insert(page, '928701')
  await expectCode(page, info, '928701', 'pasted')
  await page.getByLabel('Code').fill('')
  await insert(page, '928 701')
  await expectCode(page, info, '928701', 'pasted-space')
  await page.getByLabel('Code').fill('')
  await insert(page, ' 92-87 01\n')
  await expectCode(page, info, '928701', 'pasted-dashes')
  // A paste after two typed digits fills the rest and drops the excess.
  await page.getByLabel('Code').fill('')
  await page.keyboard.type('12')
  await insert(page, '3456789')
  await expectCode(page, info, '123456', 'pasted-after-two')
  // The whole code selected, as Select All does: marked, no caret, and
  // the next paste replaces it.
  await page.getByLabel('Code').evaluate((el) => (el as HTMLInputElement).select())
  await expect(page.locator('.sx-code-boxes')).toHaveAttribute('data-whole', 'true')
  expect((await places(page)).cells.some((c) => c.caret), 'no caret over a selection').toBe(false)
  await shot(page, info, 'signin-code-selected')
  await insert(page, '650 321')
  await expect(page.locator('.sx-code-boxes')).not.toHaveAttribute('data-whole')
  await expectCode(page, info, '650321', 'pasted-over-selection')
  // The system's autofill sets the whole value at once.
  await page.getByLabel('Code').fill('')
  await page.getByLabel('Code').fill('404 112')
  await expectCode(page, info, '404112', 'autofill')
})

test('the six digits are what Verify sends; a refusal marks the places', async ({ page }, info) => {
  let sent: unknown = null
  await page.route('**/api/v1/auth/signin/totp', (route) => {
    sent = route.request().postDataJSON()
    return route.fulfill({ status: 401, json: { code: 'wrong_code', message: 'Wrong code' } })
  })
  await insert(page, '123 456')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('alert')).toHaveText('Wrong code')
  expect(sent).toEqual({ code: '123456' })
  await expect(page.getByLabel('Code')).toHaveAttribute('aria-invalid', 'true')
  await page.getByLabel('Code').focus()
  await expectCode(page, info, '', 'refused')
  await page.keyboard.type('77')
  await expectCode(page, info, '77', 'refused-typing')
  // A backup code is a plain field, not six places.
  await page.getByRole('button', { name: 'Use a backup code' }).click()
  await expect(page.locator('.sx-code-boxes')).toHaveCount(0)
  await expect(page.getByLabel('Code')).toBeFocused()
})
