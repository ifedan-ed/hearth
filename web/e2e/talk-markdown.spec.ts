// Markdown in Talk (docs/talk-markdown.md), on desktop, phone and iPhone
// (WebKit), in an Encrypted chat and in a Standard one: a chat holding
// each construct (emphasis, code, a long code block with its copy
// button, quotes, lists, tasks, a wide table that scrolls in its bubble,
// headings, a rule, links kept whole), raw HTML and pictures drawn as
// words, the plain version in the chat list, a reply's quote, the pin
// bar and the server's search, a webhook's message drawn the same, and
// the composer: the formatting bar, the shortcuts, Shift+Enter and a
// paste of formatted text. Words without marks never fetch the
// renderer. Screenshots tm1-tm6, light and dark, for the eye.
import { expect, request, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { adminPassword, api, isPhone, makeUser, password, shot, unique } from './helpers'
import { openTalk, pair, person, say } from './talkpair'

// The chat: one message per construct, as someone would type them.
const WIKI = 'https://en.wikipedia.org/wiki/Rust_(programming_language)'
const FILE = 'https://example.org/docs/my_long_file_name.txt'
const CODE = ['```go', 'func main() {', ...Array.from({ length: 30 }, (_, i) => `\tfmt.Println("line ${i + 1} of a block that is long both ways, so that it scrolls sideways and down inside its own box")`), '}', '```'].join('\n')
const TABLE = ['| Item | Owner | Due | Status | Notes on what is still to be done |', '|---|---|--:|:-:|---|', '| Budget | Ada | 12 March | **late** | Waiting for the figures of the second quarter |', '| Venue | Ben | 3 April | ok | `booked`, deposit paid |'].join('\n')
const MESSAGES = [
  'Plain words, no marks at all',
  '**Bold**, *italic*, ~~struck~~ and `inline code` in one line',
  `Read (${WIKI}) and ${FILE} today`,
  '# Plan for the week\n## Monday\nFirst the budget.\n\nThen the venue.',
  '- Fruit\n  - Oranges\n  - Mangoes\n- Bread\n\n1. Buy\n2. Carry',
  '- [x] Invite everyone\n- [ ] Book the hall',
  '> Shall we meet at six?\n> > Or seven?\n\nSix is fine.\n\n---\n\nSee you there.',
  CODE,
  TABLE,
  'No HTML: <b>not bold</b> <img src=x onerror=alert(1)> and no pictures: ![a cat](https://tracker.example/cat.png)',
]

// both shoots the screen light and dark.
async function both(page: Page, info: TestInfo, name: string) {
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await shot(page, info, `${name}-${scheme}`)
    await info.attach(`${name}-${scheme}`, { path: `screenshots/${info.project.name}/${name}-${scheme}.png`, contentType: 'image/png' })
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

// The renderer's chunk has been fetched by this page.
const fetchedRenderer = (page: Page) => page.evaluate(() => performance.getEntriesByType('resource').some((e) => /\/MessageMarkdown-[\w-]+\.js/.test(e.name)))

// bubble is the message holding the words.
const bubble = (page: Page, words: string) => page.locator('.talk-room .talk-msg').filter({ hasText: words }).last().locator('.talk-bubble')

// drawn checks every construct of the chat on a page that shows it.
async function drawn(page: Page, info: TestInfo) {
  const inline = bubble(page, 'in one line')
  await expect(inline.locator('strong')).toHaveText('Bold')
  await expect(inline.locator('em')).toHaveText('italic')
  await expect(inline.locator('del')).toHaveText('struck')
  await expect(inline.locator('code')).toHaveText('inline code')
  await expect(inline).not.toContainText('*')

  // Links whole: brackets in pairs, no emphasis from an address's underscores.
  const links = bubble(page, 'today')
  await expect(links.getByRole('link', { name: WIKI })).toHaveAttribute('href', WIKI)
  await expect(links.getByRole('link', { name: FILE })).toHaveAttribute('href', FILE)
  await expect(links.locator('em')).toHaveCount(0)

  // Headings, modest: under the chat's own heading, no larger than a title.
  const plan = bubble(page, 'Plan for the week')
  await expect(plan.getByRole('heading', { name: 'Plan for the week', level: 3 })).toBeVisible()
  await expect(plan.getByRole('heading', { name: 'Monday', level: 4 })).toBeVisible()
  expect(await plan.locator('h3').evaluate((h) => parseFloat(getComputedStyle(h).fontSize))).toBeLessThanOrEqual(20)
  await expect(plan.locator('p')).toHaveCount(2)

  const lists = bubble(page, 'Oranges')
  await expect(lists.locator('ul > li')).toHaveCount(4)
  await expect(lists.locator('ul ul > li')).toHaveCount(2)
  await expect(lists.locator('ol > li')).toHaveCount(2)
  const tasks = bubble(page, 'Book the hall')
  await expect(tasks.getByRole('checkbox')).toHaveCount(2)
  await expect(tasks.getByRole('checkbox').first()).toBeChecked()
  await expect(tasks.getByRole('checkbox').first()).toBeDisabled()

  const quote = bubble(page, 'Six is fine')
  await expect(quote.locator('blockquote blockquote')).toHaveText('Or seven?')
  await expect(quote.locator('hr')).toHaveCount(1)

  // A long code block scrolls in its own box, both ways; the bubble
  // stays inside the chat.
  const code = bubble(page, 'func main()')
  const pre = code.locator('.talk-code pre')
  await expect(pre).toContainText('line 30 of a block')
  const box = await pre.evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth, sh: el.scrollHeight, ch: el.clientHeight }))
  expect(box.sw).toBeGreaterThan(box.cw)
  expect(box.sh).toBeGreaterThan(box.ch)
  await expect(code.getByRole('button', { name: 'Copy code' })).toBeVisible()

  // A wide table scrolls sideways inside its bubble.
  const table = bubble(page, 'Budget')
  await expect(table.getByRole('columnheader')).toHaveCount(5)
  await expect(table.locator('td strong')).toHaveText('late')
  const frame = await table.locator('.md-table').evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth }))
  if (isPhone(info)) expect(frame.sw).toBeGreaterThan(frame.cw)
  // Nothing in the chat is wider than the chat, and the page does not
  // scroll sideways.
  const wide = await page.evaluate(() => {
    const room = document.querySelector('.talk-messages')!.getBoundingClientRect()
    const out = [...document.querySelectorAll('.talk-bubble')].filter((b) => b.getBoundingClientRect().right > room.right + 1 || b.getBoundingClientRect().left < room.left - 1).length
    return { out, page: document.documentElement.scrollWidth - document.documentElement.clientWidth }
  })
  expect(wide).toEqual({ out: 0, page: 0 })

  // Raw HTML is the characters typed; a picture is a link, never loaded.
  const html = bubble(page, 'No HTML')
  await expect(html).toContainText('<b>not bold</b> <img src=x onerror=alert(1)>')
  await expect(html.locator('b, img')).toHaveCount(0)
  await expect(html.getByRole('link', { name: 'a cat' })).toHaveAttribute('href', 'https://tracker.example/cat.png')
}

// field is the chat's composer.
const field = (page: Page) => page.locator('.talk-room').getByRole('textbox', { name: 'Message' }).first()

// pasteHtml pastes formatted text as a browser's copy holds it.
async function pasteHtml(box: Locator, html: string, text: string) {
  await box.evaluate((el, [h, t]) => {
    const dt = new DataTransfer()
    dt.setData('text/html', h)
    dt.setData('text/plain', t)
    el.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: dt }))
  }, [html, text])
}

test('talk markdown: an Encrypted chat with every construct, the plain versions and the composer', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const requests: string[] = []
  const { ada, ben, adaName } = await pair(browser, baseURL!, info, 'tm')
  ben.page.on('request', (r) => requests.push(r.url()))

  // Words without marks are drawn without the renderer.
  await say(ada.page, info, MESSAGES[0])
  await expect(bubble(ben.page, MESSAGES[0])).toBeVisible()
  expect(await fetchedRenderer(ben.page)).toBe(false)
  expect(await fetchedRenderer(ada.page)).toBe(false)

  for (const m of MESSAGES.slice(1)) {
    await say(ada.page, info, m)
    await expect(ada.page.locator('.talk-room .talk-msg.pending')).toHaveCount(0)
  }
  await expect(bubble(ben.page, 'No HTML')).toBeVisible()
  expect(await fetchedRenderer(ben.page)).toBe(true)
  await drawn(ben.page, info)
  await drawn(ada.page, info)
  // Nothing was fetched from where a message pointed.
  expect(requests.filter((u) => /tracker\.example|wikipedia|example\.org/.test(u))).toEqual([])

  // The pictures: the foot of the chat, then each wide or long thing.
  await both(ben.page, info, 'tm1-chat-foot')
  await bubble(ben.page, 'func main()').scrollIntoViewIfNeeded()
  await both(ben.page, info, 'tm2-code-block')
  await bubble(ben.page, 'Plan for the week').scrollIntoViewIfNeeded()
  await both(ben.page, info, 'tm3-headings-lists-quotes')
  await bubble(ben.page, 'Budget').scrollIntoViewIfNeeded()
  await both(ada.page, info, 'tm4-own-messages')

  // Copy code gives the code as written.
  if (browser.browserType().name() === 'chromium') {
    await ben.ctx.grantPermissions(['clipboard-read', 'clipboard-write'])
    await bubble(ben.page, 'func main()').getByRole('button', { name: 'Copy code' }).click()
    expect(await ben.page.evaluate(() => navigator.clipboard.readText())).toBe(CODE.split('\n').slice(1, -1).join('\n'))
  }

  // A reply quotes the plain version; so does the chat list's line.
  await say(ada.page, info, '**Final** answer: *yes*, see `notes.md`')
  const last = ben.page.locator('.talk-room .talk-msg').filter({ hasText: 'Final answer' }).last()
  await expect(last.locator('strong')).toHaveText('Final')
  if (isPhone(info)) await last.locator('.talk-bubble').click({ position: { x: 8, y: 8 } })
  else await last.hover()
  await last.getByRole('button', { name: 'Reply', exact: true }).click()
  await expect(ben.page.locator('.talk-quote-bar .talk-quote-text')).toHaveText('Final answer: yes, see notes.md')
  await ben.page.getByRole('button', { name: 'Cancel reply' }).click()
  if (isPhone(info)) await ben.page.getByRole('button', { name: 'Back to chats' }).click()
  await expect(ben.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: adaName }).locator('.talk-row-line')).toHaveText('Final answer: yes, see notes.md')
  if (isPhone(info)) await ben.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: adaName }).click()

  // The composer. Formatting shows the bar; a button puts the marks
  // around the selection and takes them off again.
  const box = field(ben.page)
  await box.fill('word')
  await ben.page.locator('.talk-room').getByRole('button', { name: 'Formatting' }).click()
  const bar = ben.page.getByRole('toolbar', { name: 'Formatting' })
  await expect(bar.getByRole('button')).toHaveCount(6)
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(0, 4))
  await bar.getByRole('button', { name: 'Bold' }).click()
  await expect(box).toHaveValue('**word**')
  await expect(box).toBeFocused()
  await bar.getByRole('button', { name: 'Bold' }).click()
  await expect(box).toHaveValue('word')
  await bar.getByRole('button', { name: 'Italic' }).click()
  await expect(box).toHaveValue('*word*')
  await box.fill('one\ntwo')
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(0, 7))
  await bar.getByRole('button', { name: 'List' }).click()
  await expect(box).toHaveValue('- one\n- two')
  await bar.getByRole('button', { name: 'Quote' }).click()
  await expect(box).toHaveValue('> - one\n> - two')
  await box.fill('x = 1')
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(0, 5))
  await bar.getByRole('button', { name: 'Code' }).click()
  await expect(box).toHaveValue('`x = 1`')
  await box.fill('the page')
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(0, 8))
  await bar.getByRole('button', { name: 'Link' }).click()
  await expect(box).toHaveValue('[the page]()')
  await ben.page.keyboard.type('https://example.org/a')
  await expect(box).toHaveValue('[the page](https://example.org/a)')
  await both(ben.page, info, 'tm5-formatting-bar')

  // The keyboard: Ctrl+B and Ctrl+I around the selection, Shift+Enter a
  // new line, Enter sends (a touch screen has no such keys).
  if (!isPhone(info)) {
    await box.fill('quick')
    await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(0, 5))
    await box.press('ControlOrMeta+b')
    await expect(box).toHaveValue('**quick**')
    await box.press('ControlOrMeta+i')
    await expect(box).toHaveValue('***quick***')
    await box.press('End')
    await box.press('Shift+Enter')
    await ben.page.keyboard.type('second line')
    await expect(box).toHaveValue('***quick***\nsecond line')
    await box.press('Enter')
    const sent = bubble(ada.page, 'second line')
    await expect(sent.locator('em strong')).toHaveText('quick')
    await expect(sent.locator('br')).toHaveCount(1)
  }

  // Formatted text pasted becomes Markdown in the field; plain text
  // stays as it is.
  await box.fill('')
  await pasteHtml(box, '<meta charset="utf-8"><h2>Agenda</h2><p>A <b>bold</b> start, see <a href="https://example.org/plan">the plan</a></p><ul><li>one</li><li>two</li></ul>', 'Agenda\nA bold start, see the plan\none\ntwo')
  await expect(box).toHaveValue('## Agenda\n\nA **bold** start, see [the plan](https://example.org/plan)\n\n- one\n- two')
  await box.fill('')
  await pasteHtml(box, '<span style="color: #000">only words</span>', 'only words')
  await expect(box).toHaveValue('only words')
  await box.fill('')
  // The bar is put away again, and stays away.
  await box.fill('x')
  await ben.page.locator('.talk-room').getByRole('button', { name: 'Formatting' }).click()
  await expect(bar).toHaveCount(0)
  await box.fill('')

  await Promise.all([ada.ctx.close(), ben.ctx.close()])
})

test('talk markdown: a Standard chat, a webhook, pins and the search', async ({ browser, baseURL }, info) => {
  test.setTimeout(240_000)
  const login = unique(info, 'tms')
  await makeUser(baseURL!, login, { displayName: `Ada ${login}` })
  const chat = `Planning ${login}`
  const a = await api(baseURL!, login, password)
  const room = ((await a.call('POST', '/talk/rooms', { kind: 'group', name: chat, members: [], standard: true })) as { id: number }).id
  await a.dispose()
  // A webhook's text is drawn as a member's.
  const admin = await api(baseURL!, 'admin', adminPassword())
  await admin.call('POST', '/auth/confirm', { password: adminPassword() })
  const made = (await admin.call('POST', '/admin/talk/bots', { kind: 'webhook', name: 'CI', room })) as { hook: string }
  await admin.dispose()
  const out = await request.newContext({ baseURL: baseURL! })
  expect((await out.post(made.hook, { data: { text: '## Build 412\n\n| Step | Result |\n|---|---|\n| tests | **passed** |\n\n- [x] deployed to `staging`' } })).status()).toBe(200)
  await out.dispose()

  const ada = await person(browser, info, login)
  await openTalk(ada.page)
  await ada.page.getByRole('list', { name: 'Chats' }).getByRole('listitem').filter({ hasText: chat }).click()
  await expect(ada.page.locator('.talk-room-head').getByRole('img', { name: 'Standard' })).toBeVisible()
  const built = bubble(ada.page, 'Build 412')
  await expect(built.getByRole('heading', { name: 'Build 412', level: 4 })).toBeVisible()
  await expect(built.locator('td strong')).toHaveText('passed')
  await expect(built.getByRole('checkbox')).toBeChecked()
  await expect(built.locator('code')).toHaveText('staging')

  for (const m of MESSAGES) {
    await say(ada.page, info, m)
    await expect(ada.page.locator('.talk-room .talk-msg.pending')).toHaveCount(0)
  }
  await drawn(ada.page, info)
  await both(ada.page, info, 'tm6-standard-chat')

  // A pin shows the plain version.
  await say(ada.page, info, 'Keep: **zebra crossing** at *noon*')
  const keep = ada.page.locator('.talk-room .talk-msg').filter({ hasText: 'zebra crossing' }).last()
  await expect(keep).not.toHaveClass(/pending/)
  if (isPhone(info)) await keep.locator('.talk-bubble').click({ position: { x: 8, y: 8 } })
  else await keep.hover()
  await keep.getByRole('button', { name: 'Pin', exact: true }).click()
  await expect(ada.page.locator('.talk-pinned-line')).toHaveText('Keep: zebra crossing at noon')

  // Finding in the chat reads the plain version: words either side of
  // a mark are found together.
  if (!isPhone(info)) {
    await ada.page.getByRole('button', { name: 'Find in chat' }).click()
    await ada.page.getByRole('searchbox', { name: 'Find in chat' }).fill('zebra crossing at noon')
    await expect(ada.page.locator('.talk-room .talk-msg')).toHaveCount(1)
    await ada.page.getByRole('searchbox', { name: 'Find in chat' }).press('Escape')
  }

  // The list's search (the server's index) finds it and shows it without marks.
  if (isPhone(info)) await ada.page.getByRole('button', { name: 'Back to chats' }).click()
  await ada.page.getByRole('searchbox', { name: 'Search chats' }).fill('zebra')
  const found = ada.page.getByRole('list', { name: 'Messages' }).getByRole('listitem').first()
  await expect(found).toContainText('zebra crossing at noon')
  await expect(found).not.toContainText('*')
  await ada.ctx.close()
})
