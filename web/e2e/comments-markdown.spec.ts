// Comments in Markdown (ui/comments; docs/spaces.md, "Comments"): under a
// news post, on a file and on a card. Comments written before there was
// Markdown read as they were typed; one is written with the buttons, the
// keys, a list that goes on by itself, a paste and a mention picked by
// keyboard; a hostile one runs and loads nothing; the notification and the
// histories are in plain words; and axe finds nothing serious, light and
// dark. Desktop, phone and iPhone (WebKit).
import { expect, test, type Locator, type Page, type TestInfo } from '@playwright/test'
import { audit, tabWalk } from './a11y'
import { api, isPhone, makeUser, openDetails, password, section, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const OLD = 'Thanks all.\n1. chairs: yes\n3. tables: no\n2*3*4 = 24 plates, from ~5 to ~10 pm\n# 3 on the list is done\nfile_name_old.txt'
const RICH = 'The **plan** for *Saturday*, see [the park](https://example.org/park):\n\n- chairs\n- a blanket\n  - the *big* one\n\n1. Meet\n2. Eat\n\n> Bring your own plate?\n\nYes. Set `RAIN=no` and run:\n\n```\nif rain; then\n  echo "Sunday instead, in the hall behind the old station"\nfi\n```'
const HOSTILE = '# <img src="https://tracker.example/a.png" onerror="alert(1)">\n![pic](https://tracker.example/b.png) [bad](javascript:alert(1)) <script>alert(1)</script>'

// both shoots the screen light and dark.
async function both(page: Page, info: TestInfo, name: string, scope: string) {
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme })
    await shot(page, info, `${name}-${scheme}`)
    expect((await audit(page, info, `${name} ${scheme}`, [], scope)).fresh).toEqual([])
  }
  await page.emulateMedia({ colorScheme: 'light' })
}

const pasteHtml = (box: Locator, html: string, text: string) => box.evaluate((el, [html, text]) => {
  const data = new DataTransfer()
  data.setData('text/html', html)
  data.setData('text/plain', text)
  el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
}, [html, text])

// drawn checks a comment that holds RICH.
async function drawn(c: Locator) {
  const text = c.locator('.comment-text')
  await expect(text.locator('strong')).toHaveText('plan')
  await expect(text.getByRole('link', { name: 'the park' })).toHaveAttribute('href', 'https://example.org/park')
  await expect(text.locator('ul ul > li')).toHaveText('the big one')
  await expect(text.locator('ol > li')).toHaveCount(2)
  await expect(text.locator('blockquote')).toHaveText('Bring your own plate?')
  await expect(text.locator('pre')).toContainText('echo "Sunday instead')
  // A list is a list wherever the comment stands: its bullets by depth.
  expect(await text.locator('li').evaluateAll((l) => l.map((x) => `${getComputedStyle(x).display} ${getComputedStyle(x).listStyleType}`)))
    .toEqual(['list-item disc', 'list-item disc', 'list-item circle', 'list-item decimal', 'list-item decimal'])
  // Nothing scrolls sideways inside a comment.
  expect(await text.evaluate((el) => [el, ...el.querySelectorAll('*')].every((x) => x.scrollWidth <= x.clientWidth || getComputedStyle(x).display === 'inline'))).toBe(true)
}

test('comments in Markdown under a news post', async ({ page, baseURL }, info) => {
  test.setTimeout(180_000)
  const owner = unique(info, 'cwo')
  const member = unique(info, 'cwm')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const memberU = await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Fete ${owner}` })).team
  await o.call('PUT', `/teams/${team.id}/members/${memberU.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const news = await o.call('POST', `/spaces/${space.id}/pages`, { kind: 'news', title: 'Summer fete', content: { blocks: [{ id: 't', kind: 'text', span: 3, text: 'Noon at the park.' }] } })
  const at = `/spaces/${space.id}/pages/${news.id}`
  await o.call('POST', `${at}/publish`, {})
  for (const body of [OLD, HOSTILE, RICH]) await o.call('POST', `${at}/comments`, { body })

  const policy = watchPolicy(page)
  const outside: string[] = []
  page.on('request', (r) => { if (r.url().includes('tracker.example')) outside.push(r.url()) })
  page.on('dialog', (d) => { outside.push(d.message()); void d.dismiss() })
  await signIn(page, member, password)
  await signedIn(page)
  await page.goto(`/spaces/${space.slug}/pages/${news.id}`)
  const comments = page.getByRole('region', { name: 'Comments' })
  const each = comments.getByRole('article')
  await expect(each).toHaveCount(3)
  await drawn(each.nth(0))
  // The hostile one: words and links, no heading, picture or script.
  await expect(each.nth(1).locator('img, script, h1, h2, h3')).toHaveCount(0)
  // Two: the picture's, and the address typed inside the tag.
  await expect(each.nth(1).getByRole('link')).toHaveCount(2)
  await expect(each.nth(1)).toContainText('<script>alert(1)</script>')
  // The old one: its own numbers, its stars and tildes, each line its own.
  const old = each.nth(2).locator('.comment-text')
  await expect(old.locator('li')).toHaveText(['chairs: yes', 'tables: no'])
  expect(await old.locator('li').evaluateAll((l) => l.map((x) => (x as HTMLLIElement).value))).toEqual([1, 3])
  await expect(old).toContainText('2*3*4 = 24 plates, from ~5 to ~10 pm')
  await expect(old).toContainText('# 3 on the list is done')
  await expect(old).toContainText('file_name_old.txt')
  await expect(old.locator('em, del, strong')).toHaveCount(0)
  // At rest the box is the field alone.
  const bar = comments.getByRole('toolbar', { name: 'Formatting' })
  await expect(bar).toHaveCount(0)
  await both(page, info, 'cm1-thread', '.pc')

  // Writing: the row of buttons, a list that goes on, a mention picked
  // with the keyboard.
  const box = comments.getByLabel('Add a comment')
  await box.click()
  await expect(bar.getByRole('button')).toHaveCount(6)
  await box.pressSequentially('I bring')
  await box.press('Enter')
  await box.pressSequentially('- plates')
  await box.press('Enter')
  await expect(box).toHaveValue('I bring\n- plates\n- ')
  await box.pressSequentially('cake')
  await box.press('Enter')
  await box.press('Enter')
  await expect(box).toHaveValue('I bring\n- plates\n- cake\n')
  await box.pressSequentially(`Is that all, @${owner.slice(0, 5)}`)
  await expect(page.getByRole('listbox', { name: 'Mention' }).getByRole('option', { name: 'Olive Owner' })).toHaveAttribute('aria-selected', 'true')
  await box.press('Enter')
  await expect(box).toHaveValue(`I bring\n- plates\n- cake\nIs that all, @${owner} `)
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(2, 7))
  await bar.getByRole('button', { name: 'Bold' }).click()
  await expect(box).toHaveValue(`I **bring**\n- plates\n- cake\nIs that all, @${owner} `)
  await expect(box).toBeFocused()
  // The box shows all of it.
  expect(await box.evaluate((el) => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1)
  await both(page, info, 'cm2-writing', '.pc')
  await comments.getByRole('button', { name: 'Post' }).click()
  await expect(each).toHaveCount(4)
  await expect(each.nth(0).locator('strong').last()).toHaveText('bring')
  await expect(each.nth(0).locator('.comment-text li')).toHaveText(['plates', 'cake'])
  await expect(each.nth(0).locator('.mention')).toHaveText('@Olive Owner')
  await expect(box).toHaveValue('')
  await expect(bar).toHaveCount(0)

  // Formatted text pasted becomes Markdown.
  await box.click()
  await pasteHtml(box, '<p>A <b>bold</b> <a href="https://example.org/plan">plan</a></p>', 'A bold plan')
  await expect(box).toHaveValue('A **bold** [plan](https://example.org/plan)')
  await box.fill('')

  // By keyboard: the bar is one stop, its arrows go through it, and Tab
  // never sticks (a computer; WebKit's Tab skips buttons as Safari's does).
  if (!isPhone(info)) {
    await box.fill('x')
    await box.press('Tab')
    await expect(bar.getByRole('button', { name: 'Bold' })).toBeFocused()
    await page.keyboard.press('ArrowRight')
    await expect(bar.getByRole('button', { name: 'Italic' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(box).toBeFocused()
    await box.fill('x')
    const walk = await tabWalk(page, '.pc')
    expect(walk.trapped).toBeNull()
    expect(walk.missed).toEqual([])
    await box.fill('')
  }
  const [scroll, width] = await page.evaluate(() => [document.scrollingElement!.scrollWidth, window.innerWidth])
  expect(scroll).toBeLessThanOrEqual(width)

  // Told in plain words.
  await expect.poll(async () => JSON.stringify((await o.call('GET', '/notifications')).items ?? [])).toContain('Milo Member mentioned you in Summer fete')
  expect(outside).toEqual([])
  expect(policy).toEqual([])
  await o.dispose()
})

test('comments in Markdown on a file and on a card', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const name = unique(info, 'cwf')
  await makeUser(baseURL!, name, { displayName: 'Dora Deck' })
  const a = await api(baseURL!, name, password)
  await a.call('PUT', '/files/content?path=/plan.txt', 'noon')
  await a.call('POST', '/files/comments', { path: '/plan.txt', body: OLD })
  await a.call('POST', '/files/comments', { path: '/plan.txt', body: RICH })
  const board = (await a.call('POST', '/deck/boards', { title: 'Fete', color: '#31CC7C' })) as { id: number }
  const stack = (await a.call('POST', `/deck/boards/${board.id}/stacks`, { title: 'To do' })) as { id: number }
  const card = (await a.call('POST', `/deck/stacks/${stack.id}/cards`, { title: 'Order plates' })) as { id: number }
  await a.call('POST', `/deck/cards/${card.id}/comments`, { body: RICH })
  const policy = watchPolicy(page)
  await signIn(page, name, password)
  await signedIn(page)

  await page.goto('/files')
  const details = await openDetails(page, 'plan.txt')
  const part = await section(details, 'Comments')
  await drawn(part.getByRole('listitem').filter({ has: page.locator('pre') }).first())
  const box = part.getByLabel('New comment')
  await box.click()
  await box.pressSequentially('see _this_')
  await box.scrollIntoViewIfNeeded()
  await both(page, info, 'cm3-file', '.details-pane')
  await part.getByRole('button', { name: 'Post' }).click()
  await expect(part.locator('.comment-text em').last()).toHaveText('this')
  // One's own is changed in the same box.
  await part.getByRole('button', { name: 'Edit comment' }).last().click()
  const edit = part.getByLabel('Comment', { exact: true })
  await expect(edit).toHaveValue('see _this_')
  await edit.fill('see **that**')
  await part.getByRole('button', { name: 'Save' }).click()
  await expect(part.locator('.comment-text strong').last()).toHaveText('that')
  // The activity quotes it in plain words.
  await expect(await section(details, 'Activity')).toContainText('see this')

  await page.goto(`/deck/board/${board.id}`)
  await page.getByRole('article', { name: 'Order plates' }).click()
  const side = page.getByRole('complementary', { name: 'Card details' })
  await side.getByRole('tab', { name: 'Comments' }).click()
  await drawn(side.locator('.deck-comment').first())
  const own = side.getByLabel('New comment')
  await own.click()
  await own.pressSequentially('**@Dor')
  await expect(page.getByRole('listbox', { name: 'Mention' }).getByRole('option', { name: 'Dora Deck' })).toBeVisible()
  await own.press('Tab')
  await expect(own).toHaveValue(`**@${name} `)
  await own.fill(`**@${name}** has them`)
  await both(page, info, 'cm4-card', '.deck-comments')
  await side.getByRole('button', { name: 'Post' }).click()
  await expect(side.locator('.comment-text strong .mention')).toHaveText('@Dora Deck')
  await side.getByRole('tab', { name: 'Activity' }).click()
  await expect(side.getByText(`commented: @${name} has them`)).toBeVisible()
  expect(policy).toEqual([])
  await a.dispose()
})
