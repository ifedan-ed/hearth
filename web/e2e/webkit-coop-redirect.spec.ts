// A limit of Playwright's WebKit driver, kept as a test so its end is
// noticed. A cross-origin navigation through a redirect that sends
// Cross-Origin-Opener-Policy makes WebKit swap processes during the
// redirect, and the driver's bookkeeping of that swap (playwright-core
// 1.65.1, its provisional-page asserts) throws a bare "Assertion error"
// that ends the test, whatever it waits on. No Hearth and no mail server
// here: two plain servers, the shape of the mail console's way in (Hearth
// sends the browser to the console's host, whose /.hearth/enter answers
// 303 with COOP). Measured 2026-12-06 on the x86 machine: every shape with
// COOP on the redirect failed in desktop-webkit and iphone-webkit and
// passed in Chromium; COOP on the first page alone passed everywhere.
//
// While it fails in WebKit, mail-console.spec's way in and mail.spec's
// mail-server sign-in skip WebKit. When this starts passing there (a
// Playwright upgrade), test.fail turns it red: remove those skips and
// this file.
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test } from '@playwright/test'

let from: Server, to: Server, fromURL = '', toURL = ''

test.beforeAll(async () => {
  const coop = { 'Cross-Origin-Opener-Policy': 'same-origin' }
  to = createServer((req, res) => {
    if (req.url!.startsWith('/enter')) {
      res.writeHead(303, { Location: '/', 'Set-Cookie': 'gate=1; Path=/; HttpOnly; SameSite=Lax', ...coop }).end()
    } else if (req.url === '/token') {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ cookie: req.headers.cookie ?? '' }))
    } else {
      res.writeHead(200, { 'Content-Type': 'text/html' })
        .end(`<!doctype html><title>to</title><script>fetch('/token',{method:'POST'})</script><h1>arrived</h1>`)
    }
  })
  from = createServer((_req, res) => {
    res.writeHead(200, { 'Content-Type': 'text/html', ...coop })
      .end(`<!doctype html><title>from</title><button onclick="location.assign('${toURL}/enter?ticket=t')">Go</button>`)
  })
  // Two origins, as Hearth and the console's host are.
  await new Promise<void>((r) => from.listen(0, 'localhost', r))
  await new Promise<void>((r) => to.listen(0, '127.0.0.1', r))
  fromURL = `http://localhost:${(from.address() as AddressInfo).port}`
  toURL = `http://127.0.0.1:${(to.address() as AddressInfo).port}`
})
test.afterAll(() => { from.close(); to.close() })

test('a cross-origin redirect that sends COOP lands, cookie and all', async ({ page, browserName }) => {
  test.fail(browserName === 'webkit', 'Playwright\'s WebKit driver throws "Assertion error" on the process swap a COOP redirect causes')
  await page.goto(fromURL)
  const token = page.waitForResponse((r) => r.url() === `${toURL}/token` && r.request().method() === 'POST', { timeout: 15_000 })
  await page.getByRole('button', { name: 'Go' }).click()
  expect((await (await token).json()).cookie).toBe('gate=1')
  await expect(page.getByRole('heading', { name: 'arrived' })).toBeVisible()
})
