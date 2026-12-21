// The signed-out pages in each of the three sign-in designs (Theming,
// "Sign-in design"): every state of the first and second step, the ways
// in (password, password and code, backup code, a passkey by its button
// and from the username field's suggestions), errors, the keyboard
// alone, themes, an admin's colour and picture, a long name, a phone
// with its keyboard open, and the text's contrast throughout. Runs in
// Chromium at desktop and phone size and in WebKit (desktop and iPhone);
// the passkey tests need Chromium's virtual authenticator.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { api, isPhone, makeUser, password, shot, signedIn, signOut, totp, unique, watchPolicy } from './helpers'
import { designs, leastContrast, open, plain, signInWith, smallTargets, surface, theme, toPassword, type Design } from './signin-designs'

const fx = (name: string) => readFileSync(join(import.meta.dirname, 'fixtures', name))
const AA = 4.5

// Every test leaves the instance as the other suites expect it.
test.afterEach(async ({ baseURL }) => { await plain(baseURL!) })

// picture saves a state's screenshot once its text has been measured.
async function picture(page: Page, info: TestInfo, design: Design, state: string) {
  const least = await leastContrast(page)
  console.log(`[contrast] ${design} ${state} ${info.project.name}: ${least.ratio.toFixed(2)} "${least.text}"`)
  expect(least.ratio, `${design} ${state}: "${least.text}" at ${least.ratio.toFixed(2)}:1`).toBeGreaterThanOrEqual(AA)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'no sideways scroll').toBe(true)
  await shot(page, info, `signin-${design}-${state}`)
}

// withTotp makes an account with an authenticator app and backup codes.
async function withTotp(baseURL: string, name: string) {
  await makeUser(baseURL, name)
  const me = await api(baseURL, name, password)
  const setup = await me.call('POST', '/me/totp/begin')
  const { codes } = await me.call('POST', '/me/totp/confirm', { code: totp(setup.secret) })
  await me.dispose()
  return { secret: setup.secret as string, codes: codes as string[] }
}

for (const design of designs) {
  test.describe(`${design} design`, () => {
    test.beforeEach(async ({ baseURL }) => { await theme(baseURL!, { signinDesign: design }) })

    test('password: the states of the first step, a wrong password, signing in', async ({ page, baseURL }, info) => {
      const name = unique(info, 'si')
      await makeUser(baseURL!, name, { email: `${name}@example.com` })
      await open(page, design)
      // The frame: the brand and the form on a solid surface.
      await expect(page.locator(surface[design])).toBeVisible()
      await expect(page.locator('.sx-wordmark')).toHaveText('Hearth')
      // The brand word is the theming name; the tab's title is the site's.
      await expect(page).toHaveTitle('Hearth Suite')
      if (isPhone(info)) expect(await smallTargets(page), 'touch targets under 44px').toEqual([])
      await picture(page, info, design, 'empty')

      const pw = await toPassword(page, design, name)
      await expect(pw).toHaveAttribute('autocomplete', 'current-password')
      // 16px fields: iOS Safari zooms the page on anything smaller.
      for (const field of await page.locator('.sx input:not(.sx-offstage)').all()) expect(parseFloat(await field.evaluate((e) => getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
      await pw.fill('not the password')
      await page.getByRole('button', { name: 'Show password' }).click()
      await expect(pw).toHaveAttribute('type', 'text')
      await page.getByRole('button', { name: 'Hide password' }).click()
      await picture(page, info, design, 'typed')

      // Busy: the button shows it and keeps its size, so nothing moves.
      const submit = page.getByRole('button', { name: 'Sign in', exact: true })
      const before = (await submit.boundingBox())!
      let release!: () => void
      const held = new Promise<void>((r) => { release = r })
      await page.route('**/api/v1/auth/signin', async (route) => { await held; await route.continue() })
      await submit.click()
      const busy = page.locator('.sx-form button[type="submit"]')
      await expect(busy).toHaveAttribute('aria-busy', 'true')
      expect(await busy.boundingBox()).toEqual(before)
      await shot(page, info, `signin-${design}-busy`)
      release()

      // Refused: said at once, the field emptied, marked and focused.
      await expect(page.getByRole('alert')).toHaveText('Wrong username or password')
      await page.unroute('**/api/v1/auth/signin')
      await expect(pw).toHaveValue('')
      await expect(pw).toBeFocused()
      await expect(pw).toHaveAttribute('aria-invalid', 'true')
      if (isPhone(info)) expect(await smallTargets(page)).toEqual([])
      await picture(page, info, design, 'wrong-password')

      // By email, in another case.
      await page.goto('/')
      await signInWith(page, design, `${name.toUpperCase()}@EXAMPLE.COM`, password)
      await signedIn(page)
      await signOut(page)
      await expect(page.locator(`.sx-${design}`)).toBeVisible()
    })

    test('too many tries: the wait is said, in two even lines at most', async ({ page, baseURL }, info) => {
      // The server's own answer (internal/auth/tries): two wrong
      // passwords are free, the third earns a minute's wait.
      const name = unique(info, 'tm')
      await makeUser(baseURL!, name)
      await open(page, design)
      const pw = await toPassword(page, design, name)
      for (let i = 1; i <= 3; i++) {
        await pw.fill('not the password')
        await page.getByRole('button', { name: 'Sign in', exact: true }).click()
        await expect(page.getByRole('alert')).toHaveText(i < 3 ? 'Wrong username or password' : 'Too many tries. Wait 1 minute.')
      }
      const alert = page.getByRole('alert')
      // Never one word alone on a second line.
      const lines = await alert.locator('span').evaluate((el) => { const r = document.createRange(); r.selectNodeContents(el); const tops = [...r.getClientRects()].map((x) => Math.round(x.top)); const last = [...r.getClientRects()].filter((x) => Math.round(x.top) === Math.max(...tops)).reduce((w, x) => w + x.width, 0); return { count: new Set(tops).size, lastWidth: last, width: el.getBoundingClientRect().width } })
      expect(lines.count).toBeLessThanOrEqual(2)
      if (lines.count === 2) expect(lines.lastWidth).toBeGreaterThan(lines.width * 0.4)
      await picture(page, info, design, 'too-many-tries')
    })

    test('the second step: a code, a wrong code, a backup code', async ({ page, baseURL }, info) => {
      const name = unique(info, 'tf')
      const { secret, codes } = await withTotp(baseURL!, name)
      await open(page, design)
      await signInWith(page, design, name, password)
      await expect(page.getByRole('heading', { level: 1, name: 'Authenticator app' })).toBeVisible()
      // The same frame, and the code as phones and password managers expect one.
      await expect(page.locator(surface[design])).toBeVisible()
      const code = page.getByLabel('Code')
      await expect(code).toBeFocused()
      await expect(code).toHaveAttribute('autocomplete', 'one-time-code')
      await expect(code).toHaveAttribute('inputmode', 'numeric')
      await code.fill('4071')
      await picture(page, info, design, 'second-step')
      await code.fill('000000')
      await page.getByRole('button', { name: 'Verify' }).click()
      await expect(page.getByRole('alert')).toHaveText('Wrong code')
      await picture(page, info, design, 'second-step-wrong')
      // The code that turned the app on was used; the next step's is new.
      await code.fill(totp(secret, 1))
      await page.getByRole('button', { name: 'Verify' }).click()
      await signedIn(page)

      // A backup code, once.
      await signOut(page)
      await signInWith(page, design, name, password)
      await page.getByRole('button', { name: 'Use a backup code' }).click()
      await expect(page.getByRole('heading', { level: 1, name: 'Backup code' })).toBeVisible()
      await page.getByLabel('Code').fill(codes[0])
      await picture(page, info, design, 'backup-code')
      await page.getByRole('button', { name: 'Verify' }).click()
      await signedIn(page)

      // Cancel goes back to the first step.
      await signOut(page)
      await signInWith(page, design, name, password)
      await page.getByRole('button', { name: 'Cancel' }).click()
      await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
    })

    test('the keyboard alone', async ({ page, baseURL }, info) => {
      test.skip(isPhone(info), 'a desktop matter')
      // Safari leaves buttons out of the Tab order unless the person
      // turns that on; the order is checked where Tab reaches them.
      const name = unique(info, 'kb')
      const { secret } = await withTotp(baseURL!, name)
      await open(page, design)
      // The name, Enter for Next, the password, Enter: the same in
      // every design.
      await expect(page.getByLabel('Username or email')).toBeFocused()
      await page.keyboard.type(name)
      await page.keyboard.press('Enter')
      await expect(page.getByLabel('Password', { exact: true })).toBeFocused()
      await page.keyboard.type(password)
      await page.keyboard.press('Enter')
      await expect(page.getByLabel('Code')).toBeFocused()
      await page.keyboard.type(totp(secret, 1))
      await page.keyboard.press('Enter')
      await signedIn(page)
    })

    test('a chosen theme wins over the system\'s, and the contrast themes are solid', async ({ page }, info) => {
      const isDark = () => page.locator(surface[design]).evaluate((el) => {
        let e: Element | null = el
        // The surface's own colour, or its nearest painted ancestor's.
        while (e && /rgba?\(0, 0, 0, 0\)|transparent/.test(getComputedStyle(e).backgroundColor)) e = e.parentElement
        const [r, g, b] = getComputedStyle(e ?? el).backgroundColor.match(/[\d.]+/g)!.map(Number)
        return (r + g + b) / 3 < 128
      })
      for (const [system, chosen, dark] of [['light', 'dark', true], ['dark', 'light', false], ['light', 'system', false], ['dark', 'system', true]] as const) {
        await page.emulateMedia({ colorScheme: system })
        await open(page, design)
        await page.evaluate((t) => { document.documentElement.dataset.theme = t }, chosen)
        await page.waitForTimeout(250)
        expect(await isDark(), `system ${system}, chosen ${chosen}`).toBe(dark)
        if (system === 'dark' && chosen === 'system') await picture(page, info, design, 'dark')
      }
      for (const t of ['light-contrast', 'dark-contrast']) {
        await page.evaluate((x) => { document.documentElement.dataset.theme = x }, t)
        await page.waitForTimeout(250)
        await picture(page, info, design, t)
      }
    })

    test('an admin\'s colour and picture, a slogan, links and a long name', async ({ page, baseURL }, info) => {
      const long = 'Northumberland & Borders Community Health Partnership'
      await theme(baseURL!, { name: long, slogan: 'Our files, our calendars, our mail', imprintUrl: 'https://example.org/imprint', privacyUrl: 'https://example.org/privacy', backgroundKind: 'color', backgroundColor: '#7a1f3d' })
      await open(page, design)
      // The long name wraps inside its surface; nothing runs off.
      const mark = (await page.locator('.sx-wordmark').boundingBox())!
      const card = (await page.locator(surface[design]).boundingBox())!
      expect(mark.x).toBeGreaterThanOrEqual(card.x)
      expect(mark.x + mark.width).toBeLessThanOrEqual(card.x + card.width + 0.5)
      await expect(page.getByRole('link', { name: 'Legal notice' })).toHaveAttribute('href', 'https://example.org/imprint')
      await expect(page.getByRole('link', { name: 'Privacy' })).toHaveAttribute('href', 'https://example.org/privacy')
      // The admin's colour is drawn (as the ground, or the pane's).
      const painted = () => page.evaluate(() => [...document.querySelectorAll('.sx, .sx *')].some((e) => getComputedStyle(e).backgroundColor === 'rgb(122, 31, 61)'))
      expect(await painted(), 'the admin\'s colour is on the page').toBe(true)
      await picture(page, info, design, 'admin-colour')
      for (const scheme of ['dark', 'light'] as const) {
        await page.emulateMedia({ colorScheme: scheme })
        expect((await leastContrast(page)).ratio).toBeGreaterThanOrEqual(AA)
      }

      for (const photo of ['light', 'dark', 'busy']) {
        await theme(baseURL!, { backgroundKind: 'image' }, fx(`bg-${photo}.jpg`))
        await open(page, design)
        const img = page.locator('.sx-picture')
        await expect(img).toHaveAttribute('src', /\/theming\/images\/background/)
        await expect.poll(() => img.evaluate((e: HTMLImageElement) => e.complete && e.naturalWidth > 0 && getComputedStyle(e).opacity === '1')).toBe(true)
        // The daily photo's credit and the collage give way to it.
        await expect(page.locator('.sx-photo-credit, .sx-collage')).toHaveCount(0)
        for (const scheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme: scheme })
          await page.waitForTimeout(200)
          const least = await leastContrast(page)
          expect(least.ratio, `${design} over the ${photo} picture, ${scheme}: "${least.text}"`).toBeGreaterThanOrEqual(AA)
        }
        await page.emulateMedia({ colorScheme: 'light' })
        await shot(page, info, `signin-${design}-admin-picture-${photo}`)
      }
    })

    test('an admin\'s primary colour, light or dark: every text still reads', async ({ page, baseURL }, info) => {
      // A pale yellow and a deep plum: the primary button's label and the
      // links must read on both, in both themes (internal/theming's
      // palette picks the label's colour against the accent).
      for (const primary of ['#f5c542', '#6b2d5c']) {
        await theme(baseURL!, { primary })
        for (const scheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme: scheme })
          await open(page, design)
          // The primary button (Next) is in view on every design.
          await expect(page.locator('.sx-btn-primary').first()).toBeVisible()
          const least = await leastContrast(page)
          console.log(`[contrast] ${design} ${primary} ${scheme} ${info.project.name}: ${least.ratio.toFixed(2)} "${least.text}"`)
          expect(least.ratio, `${design}, primary ${primary}, ${scheme}: "${least.text}"`).toBeGreaterThanOrEqual(AA)
          if (scheme === 'light') await shot(page, info, `signin-${design}-primary-${primary.slice(1)}`)
        }
      }
    })

    test('a phone with its keyboard open: the field and the button stay in view', async ({ page, baseURL }, info) => {
      test.skip(!isPhone(info), 'a phone matter')
      await theme(baseURL!, { slogan: 'Our files, our calendars, our mail' })
      await page.setViewportSize({ width: page.viewportSize()!.width, height: 500 })
      await open(page, design)
      const pw = await toPassword(page, design, 'ada@example.org')
      await pw.fill('correct horse battery')
      await expect(pw).toBeInViewport({ ratio: 1 })
      await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeInViewport({ ratio: 1 })
      // On a scroll, the page's height and what reaches lowest are named.
      const fit = await page.evaluate(() => {
        let low = { bottom: 0, what: '' }
        for (const el of document.body.querySelectorAll('*')) {
          const r = el.getBoundingClientRect()
          if (r.bottom + scrollY > low.bottom) low = { bottom: Math.round(r.bottom + scrollY), what: `${el.tagName.toLowerCase()}.${el.className}` }
        }
        // The chain from the lowest element up, each with its box.
        const chain: string[] = []
        let el = [...document.body.querySelectorAll('*')].find((e) => Math.round(e.getBoundingClientRect().bottom + scrollY) === low.bottom) as Element | null
        for (; el && el !== document.documentElement; el = el.parentElement) {
          const r = el.getBoundingClientRect(), cs = getComputedStyle(el)
          chain.push(`${el.tagName.toLowerCase()}.${el.className} top ${Math.round(r.top + scrollY)} h ${Math.round(r.height)} pad ${cs.paddingTop}/${cs.paddingBottom} margin ${cs.marginTop}/${cs.marginBottom} minh ${cs.minHeight}`)
        }
        return { scrollY, height: document.documentElement.scrollHeight, inner: innerHeight, low, chain }
      })
      expect(fit.scrollY, JSON.stringify(fit)).toBe(0)
      if (design === 'photo') {
        // A browser can leave scrollY at zero while the footer overflows.
        expect(fit.height, JSON.stringify(fit)).toBeLessThanOrEqual(fit.inner)
        await expect(page.locator('.sx-photo-credit a')).toBeInViewport({ ratio: 1 })
      }
      await shot(page, info, `signin-${design}-keyboard-open`)
    })

    test('passkeys: by the button, from the field, and the password beside an open prompt', async ({ page, baseURL, browserName }, info) => {
      test.skip(browserName !== 'chromium', 'needs Chromium\'s virtual authenticator')
      const name = unique(info, 'pk')
      await makeUser(baseURL!, name)
      await page.goto('/')
      const cdp = await page.context().newCDPSession(page)
      await cdp.send('WebAuthn.enable')
      await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } })
      const begun: string[] = []
      page.on('request', (r) => { if (r.url().endsWith('/api/v1/auth/passkey/begin')) begun.push(r.url()) })
      await signInWith(page, design, name, password)
      await signedIn(page)
      await page.goto('/settings/security')
      await page.getByRole('button', { name: 'Add passkey' }).click()
      await expect(page.getByText('Passkey added')).toBeVisible()

      // No challenge is asked of the server for a visitor who touches
      // nothing: the offer in the username field starts with the field.
      await signOut(page)
      begun.length = 0
      await open(page, design)
      await page.waitForTimeout(1500)
      expect(begun, 'no passkey challenge on load').toEqual([])

      // The password beside an open prompt. The prompt is held open at
      // its first request (the virtual authenticator cannot keep one
      // waiting), and the password still signs in.
      let release!: () => void
      const held = new Promise<void>((r) => { release = r })
      await page.route('**/api/v1/auth/passkey/begin', async (route) => { await held; await route.abort().catch(() => {}) })
      await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
      await expect(page.getByRole('button', { name: 'Sign in with a passkey' })).toHaveAttribute('aria-busy', 'true')
      await shot(page, info, `signin-${design}-passkey-prompt`)
      const pw = await toPassword(page, design, name)
      await expect(pw).toBeEnabled()
      await pw.fill(password)
      await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeEnabled()
      await page.getByRole('button', { name: 'Sign in', exact: true }).click()
      // The account has a passkey, so the password asks for the second step.
      await expect(page.getByRole('heading', { level: 1, name: 'Passkey' })).toBeVisible()
      release()
      await page.unroute('**/api/v1/auth/passkey/begin')
      await page.getByRole('button', { name: 'Use passkey' }).click()
      await signedIn(page)

      // From the username field's suggestions: touching the field asks
      // for the one challenge, and the authenticator's answer signs in
      // with nothing else pressed.
      await signOut(page)
      begun.length = 0
      await open(page, design)
      await expect(page.getByLabel('Username or email')).toHaveAttribute('autocomplete', 'username webauthn')
      await page.getByLabel('Username or email').click()
      await signedIn(page)
      expect(begun.length, 'one challenge for the offer').toBe(1)

      // By the button while an offer is on its way to the field (held at
      // its request): the press withdraws the offer and opens a prompt
      // of its own, which the authenticator answers.
      await signOut(page)
      let first = true
      let letGo!: () => void
      const offer = new Promise<void>((r) => { letGo = r })
      await page.route('**/api/v1/auth/passkey/begin', async (route) => {
        if (!first) return route.continue()
        first = false
        await offer
        await route.abort().catch(() => {})
      })
      begun.length = 0
      await open(page, design)
      await page.getByLabel('Username or email').click()
      await expect.poll(() => begun.length).toBe(1)
      await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
      await signedIn(page)
      expect(begun.length, 'the button asked for a challenge of its own').toBe(2)
      letGo()
    })

    test('a public link: its password page, a wrong password, and a link that is gone', async ({ page, baseURL }, info) => {
      const name = unique(info, 'pl')
      await makeUser(baseURL!, name)
      const me = await api(baseURL!, name, password)
      await me.raw('PUT', `/files/content?path=${encodeURIComponent('/Minutes.md')}`, Buffer.from('# Minutes\n'), 'text/markdown')
      const link = await me.call('POST', '/shares', { type: 'link', path: '/Minutes.md', password: 'open sesame' })
      await me.dispose()
      // No policy complaint from any of these pages.
      const policy = watchPolicy(page)

      await page.goto(`/s/${link.token}`)
      await expect(page.getByRole('heading', { level: 1, name: 'Password' })).toBeVisible()
      await expect(page.locator(`.sx-${design}`)).toBeVisible()
      await expect(page.locator(surface[design])).toBeVisible()
      const pw = page.getByLabel('Password', { exact: true })
      await expect(pw).toBeFocused()
      await expect(page.getByRole('button', { name: 'Show password' })).toBeVisible()
      await picture(page, info, design, 'link-password')
      await pw.fill('wrong')
      await page.getByRole('button', { name: 'Open' }).click()
      await expect(page.getByRole('alert')).toBeVisible()
      await picture(page, info, design, 'link-password-wrong')
      await pw.fill('open sesame')
      await page.getByRole('button', { name: 'Open' }).click()
      await expect(page.getByText('Minutes.md').first()).toBeVisible()

      await page.goto('/s/doesnotexist1234')
      await expect(page.getByRole('heading', { level: 1, name: 'Link not found' })).toBeVisible()
      await expect(page.locator(surface[design])).toBeVisible()
      await picture(page, info, design, 'link-gone')
      expect(policy).toEqual([])
    })

    test('less motion: nothing moves in', async ({ page }) => {
      await page.emulateMedia({ reducedMotion: 'reduce' })
      await open(page, design)
      expect(await page.locator(surface[design]).evaluate((el) => getComputedStyle(el).animationDuration)).toMatch(/^0s/)
    })
  })
}
