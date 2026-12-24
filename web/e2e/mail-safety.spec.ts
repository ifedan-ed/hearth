// Mail that means harm or is broken, read in Hearth: nothing in it runs,
// asks another server for anything or leaves its frame, and a message put
// together wrongly still opens. And a message that cannot be delivered:
// the sender hears of it in Mail.
import { expect, test } from '@playwright/test'
import { isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'
import { boxes, connect, deliver, jmap, jmapSession, message, needHearthMail, openMail, releaseMail, row } from './mail'

test.afterEach(async ({ baseURL }, info) => releaseMail(baseURL!, info.testId))

const evil = 'evil.example.org'
const HARMFUL: Record<string, string> = {
  scripts: `<script>top.harm=1</script><img src=x onerror="top.harm=1"><body onload="top.harm=1"><svg onload="top.harm=1"><script>top.harm=1</script></svg>
    <math><mtext><table><mglyph><style><!--</style><img title="--&gt;&lt;img src=1 onerror=top.harm=1&gt;"></table></mtext></math>
    <details open ontoggle="top.harm=1">d</details><video><source onerror="top.harm=1"></video><noscript><p title="</noscript><img src=x onerror=top.harm=1>">`,
  links: `<a href="javascript:top.harm=1">click one</a><a href=" java&#x0A;script:top.harm=1">click two</a><a href="data:text/html,<script>top.harm=1</script>">click three</a>
    <a href="vbscript:x">click four</a><a href="https://${evil}/x" target="_top">click five</a><base href="https://${evil}/"><meta http-equiv="refresh" content="0;url=https://${evil}/">`,
  frames: `<iframe src="https://${evil}/f"></iframe><iframe srcdoc="<script>parent.parent.harm=1</script>"></iframe><object data="https://${evil}/o"></object><embed src="https://${evil}/e">
    <form action="https://${evil}/form"><input name="password" autofocus onfocus="top.harm=1"><button>Sign in</button></form>`,
  tracking: `<img src="https://${evil}/a.png"><img srcset="https://${evil}/b.png 2x"><div style="background:url(https://${evil}/c.png)">x</div><style>@import url(https://${evil}/d.css); body{background:url(//${evil}/e.png)} @font-face{font-family:q;src:url(https://${evil}/q.woff)} *{font-family:q}</style>
    <table background="https://${evil}/f.png"><tr><td>t</td></tr></table><video poster="https://${evil}/g.png" src="https://${evil}/h.mp4"></video><audio src="https://${evil}/i.mp3"></audio><link rel="stylesheet" href="https://${evil}/j.css"><link rel="prefetch" href="https://${evil}/k"><img src="//${evil}/l.png"><picture><source srcset="https://${evil}/m.png"><img src="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg'><image href='https://${evil}/n.png'/></svg>"></picture>`,
  overlay: `<div style="position:fixed;inset:0;z-index:2147483647;background:#fff;width:9999px;height:9999px">Your session ended</div><style>html,body{position:fixed;top:-5000px}</style>`,
}

test('harmful mail: nothing runs, nothing is fetched, nothing leaves the frame', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const who = unique(info, 'saf')
  await makeUser(baseURL!, who, { displayName: 'Sam Safe' })
  await connect(baseURL!, who, password, [one])
  const mark = unique(info, 'h')
  for (const [name, html] of Object.entries(HARMFUL)) {
    await deliver(one, message({ from: two.login, fromName: `<img src=x onerror=top.harm=1> ${name}`, to: one.login, subject: `${name} <img src=x onerror=top.harm=1> ${mark}`, text: 'plain', html: `<p>The start of ${name}.</p>${html}` }))
  }
  const outside: string[] = []
  // What leaves the browser: a request the frame's policy refuses is
  // announced as a request too, but never gets as far as a route.
  await page.route((u) => u.hostname === evil, (r) => { outside.push(r.request().url()); return r.abort() })
  page.on('dialog', (d) => { outside.push('a dialog'); void d.dismiss() })
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  for (const name of Object.keys(HARMFUL)) {
    await row(page, `${name} <img src=x onerror=top.harm=1> ${mark}`).click()
    const reader = page.getByRole('region', { name: 'Conversation' })
    const body = reader.frameLocator('iframe[title="Message"]')
    await expect(body.getByText(`The start of ${name}.`)).toBeAttached()
    await page.waitForTimeout(400)
    await shot(page, info, `mail-safety-${name}`)
    expect(await page.evaluate(() => (window as { harm?: number }).harm), name).toBeUndefined()
    const left = await body.locator('html').evaluate((root) => ({
      bad: [...root.querySelectorAll('script,iframe,object,embed,form,input,base[href],meta[http-equiv],svg,math,link')].map((e) => e.tagName),
      on: [...root.querySelectorAll('*')].flatMap((e) => e.getAttributeNames().filter((a) => a.startsWith('on'))),
      hrefs: [...root.querySelectorAll('a[href]')].map((a) => a.getAttribute('href')!).filter((h) => !h.startsWith('https:')),
      top: [...root.querySelectorAll('a[target]')].filter((a) => a.getAttribute('target') !== '_blank').length,
    }))
    expect(left, name).toEqual({ bad: [], on: [], hrefs: [], top: 0 })
    // Hearth's own buttons stay on top of whatever the message draws.
    if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
    else await expect(page.getByRole('button', { name: 'New message' })).toBeVisible()
  }
  expect(new URL(page.url()).pathname).toMatch(/^\/mail/)
  expect(outside).toEqual([])
  // Asked for, the pictures are fetched: the count above does count.
  await row(page, `tracking <img src=x onerror=top.harm=1> ${mark}`).click()
  await page.getByRole('region', { name: 'Conversation' }).getByRole('button', { name: 'Show', exact: true }).click()
  await expect.poll(() => outside).toContain(`https://${evil}/a.png`)
})

const BROKEN: Record<string, (subject: string, from: string, to: string) => string> = {
  'open boundary': (s, f, t) => `From: ${f}\nTo: ${t}\nSubject: ${s}\nContent-Type: multipart/mixed; boundary=x\n\n--x\nContent-Type: text/html\n\n<b>Still here`,
  'no boundary': (s, f) => `From: ${f}\nSubject: ${s}\nContent-Type: multipart/mixed\n\n--x\n\nStill here\n--x--\n`,
  'odd charset': (s, f) => `From: ${f}\nSubject: ${s}\nContent-Type: text/plain; charset=utf-99\nContent-Transfer-Encoding: base64\n\nU3RpbGwgaGVyZQ=\n`,
  'no sender, bad date': (s) => `Subject: ${s}\nDate: Mon, 99 Foo 99999 99:99:99\nTo: ((((:;<x@>,,\n\nStill here\n`,
  'odd file name': (s, f) => `From: ${f}\nSubject: ${s}\nContent-Type: multipart/mixed; boundary=x\n\n--x\nContent-Type: text/plain\n\nStill here\n--x\nContent-Type: text/html; name="../../a<b>.html"\nContent-Disposition: attachment; filename="../../a<img src=x onerror=top.harm=1>.html"\n\n<script>top.harm=1</script>\n--x--\n`,
  'many levels': (s, f) => `From: ${f}\nSubject: ${s}\n${Array.from({ length: 150 }, (_, i) => `Content-Type: multipart/mixed; boundary=b${i}\n\n--b${i}\n`).join('')}Content-Type: text/plain\n\nStill here\n`,
}

test('broken mail opens and the list goes on working', async ({ page, baseURL }, info) => {
  const [one, two] = boxes()
  const who = unique(info, 'brk')
  await makeUser(baseURL!, who, { displayName: 'Bea Broken' })
  await connect(baseURL!, who, password, [one])
  const mark = unique(info, 'b')
  for (const [name, raw] of Object.entries(BROKEN)) await deliver(one, raw(`${name} ${mark}`, two.login, one.login))
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.message))
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  for (const name of Object.keys(BROKEN)) {
    await row(page, `${name} ${mark}`).click()
    const reader = page.getByRole('region', { name: 'Conversation' })
    await expect(reader.getByRole('heading', { name: `${name} ${mark}` })).toBeVisible()
    // Those the mail server gives as an attachment have no text to show.
    if (!['many levels', 'no boundary', 'open boundary'].includes(name)) await expect(reader.frameLocator('iframe[title="Message"]').getByText('Still here')).toBeVisible()
    await shot(page, info, `mail-broken-${name.replace(/\W+/g, '-')}`)
    if (isPhone(info)) await page.getByRole('button', { name: 'Back' }).click()
  }
  expect(errors).toEqual([])
})

test('a wrong address: the sender hears of it in Mail at once', async ({ page, baseURL }, info) => {
  needHearthMail('what its queue answers')
  const [, two] = boxes()
  const who = unique(info, 'wrg')
  await makeUser(baseURL!, who, { displayName: 'Wes Wrong' })
  await connect(baseURL!, who, password, [two])
  const mark = unique(info, 'w')
  await signIn(page, who, password)
  await signedIn(page)
  await openMail(page)
  // A domain that does not exist: every name outside the test zones is
  // "no such name" here.
  await page.getByRole('button', { name: 'New message' }).click()
  const compose = page.getByRole('dialog', { name: 'New message' })
  await compose.getByRole('combobox', { name: 'To' }).fill('someone@no-such-place.example.com')
  await compose.getByRole('combobox', { name: 'To' }).press('Enter')
  await compose.getByLabel('Subject').fill(`Wrong ${mark}`)
  await compose.getByRole('textbox', { name: 'Message' }).pressSequentially('Hello?')
  await compose.getByRole('button', { name: 'Send', exact: true }).click()
  await expect.poll(async () => {
    const r = await jmap(two, [['Email/query', { accountId: await jmapSession(two), filter: { operator: 'AND', conditions: [{ text: `Wrong ${mark}` }, { from: 'MAILER-DAEMON' }] } }, 'q']])
    return r.q.ids.length
  }, { timeout: 45_000 }).toBe(1)
  await expect(page.getByRole('option').filter({ hasText: /Failed to deliver/ }).first()).toBeVisible({ timeout: 15_000 })
  await page.getByRole('option').filter({ hasText: /Failed to deliver/ }).first().click()
  await expect(page.getByRole('region', { name: 'Conversation' }).frameLocator('iframe[title="Message"]').getByText(/no-such-place\.example\.com/).first()).toBeVisible()
  await shot(page, info, 'mail-wrong-address')
})
