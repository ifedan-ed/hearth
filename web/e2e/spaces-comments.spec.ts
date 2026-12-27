// Comments under Spaces' pages (docs/spaces.md, "Comments"): a member
// comments on a news post with an @mention picked from the list, replies
// and reacts; the owner, with the page open in another browser, sees it
// arrive without reloading; with the space's moderation on (the stand-in
// model, E2E_COPILOT_STANDIN), a comment is held and approved in place
// and another refused with its reason; the news card counts comments.
// Desktop, phone and iPhone (WebKit).
import { expect, test, type Browser, type Page } from '@playwright/test'
import { adminPassword, api, makeUser, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

// The words that make the stand-in model hold or refuse a comment
// (internal/llm/llmtest moderation.go, HoldWord and BlockWord).
const llmWords = { hold: 'zorbleflux', block: 'grimblesnatch' }

async function second(browser: Browser, page: Page) {
  const phone = (page.viewportSize()?.width ?? 1440) < 720
  const ctx = await browser.newContext({ viewport: page.viewportSize()!, isMobile: phone, hasTouch: phone })
  return { ctx, page: await ctx.newPage() }
}

async function noSideways(page: Page) {
  const [scroll, width] = await page.evaluate(() => [document.scrollingElement!.scrollWidth, window.innerWidth])
  expect(scroll).toBeLessThanOrEqual(width)
}

test('comments: mentions, replies, reactions, live, moderation', async ({ page, browser, baseURL }, info) => {
  test.setTimeout(180_000)
  const owner = unique(info, 'cmo')
  const member = unique(info, 'cmm')
  await makeUser(baseURL!, owner, { displayName: 'Olive Owner' })
  const memberU = await makeUser(baseURL!, member, { displayName: 'Milo Member' })
  const o = await api(baseURL!, owner, password)
  const team = (await o.call('POST', '/teams', { name: `Picnic ${owner}` })).team
  await o.call('PUT', `/teams/${team.id}/members/${memberU.id}`, { role: 'member' })
  const space = await o.call('GET', `/space-of-team/${team.id}`)
  const sp = `/spaces/${space.id}`
  const news = await o.call('POST', `${sp}/pages`, { kind: 'news', title: 'Saturday picnic', content: { blocks: [{ id: 't', kind: 'text', span: 3, text: 'Noon at the park.' }] } })
  await o.call('POST', `${sp}/pages/${news.id}/publish`, {})
  const moderated = !!process.env.E2E_COPILOT_STANDIN
  if (moderated) await o.call('PUT', sp, { title: space.title, comments: 'readers', moderation: 'on' })
  const href = `/spaces/${space.slug}/pages/${news.id}`
  const policy = watchPolicy(page)

  // The owner keeps the page open in another browser.
  const other = await second(browser, page)
  await signIn(other.page, owner, password)
  await signedIn(other.page)
  await other.page.goto(href)
  const ownerComments = other.page.getByRole('region', { name: 'Comments' })
  await expect(ownerComments.getByLabel('Add a comment')).toBeVisible()

  await signIn(page, member, password)
  await signedIn(page)
  await page.goto(href)
  const comments = page.getByRole('region', { name: 'Comments' })
  const box = comments.getByLabel('Add a comment')
  await box.click()
  await box.pressSequentially(`Count me in @${owner.slice(0, 4)}`)
  const pick = page.getByRole('listbox', { name: 'Mention' }).getByRole('option', { name: 'Olive Owner' })
  await expect(pick).toBeVisible()
  await shot(page, info, 'spaces-comments-01-mention')
  await pick.dispatchEvent('mousedown')
  await expect(box).toHaveValue(`Count me in @${owner} `)
  await box.pressSequentially('bringing chairs')
  await comments.getByRole('button', { name: 'Post' }).click()
  const first = comments.getByRole('article', { name: 'Comment by Milo Member' }).first()
  await expect(first.locator('.mention')).toHaveText('@Olive Owner')
  // Live: the owner's page shows it without a reload.
  await expect(ownerComments.getByText('bringing chairs')).toBeVisible({ timeout: 15_000 })
  await expect.poll(async () => (await o.call('GET', '/notifications')).unread).toBeGreaterThan(0)

  // A reply, and a reaction.
  await comments.getByRole('button', { name: 'Reply' }).click()
  const reply = comments.getByLabel('Reply', { exact: true })
  await reply.fill('And a blanket')
  await comments.getByRole('button', { name: 'Reply', exact: true }).last().click()
  // The reply itself, not the words still in its box, which closes as the
  // reply shows: a press while the box goes and the page moves up is lost.
  await expect(comments.locator('.pc-replies').getByRole('article').getByText('And a blanket')).toBeVisible()
  await expect(reply).toHaveCount(0)
  await first.getByRole('button', { name: 'React' }).click()
  await first.getByRole('group', { name: 'Reactions' }).getByRole('button', { name: 'Like' }).click()
  await expect(first.getByRole('button', { name: 'Like: 1' })).toHaveAttribute('aria-pressed', 'true')
  await noSideways(page)
  await shot(page, info, 'spaces-comments-02-thread')

  if (moderated) {
    // Held: marked for its author; the owner approves it in place.
    await box.fill(`Cheap tickets ${llmWords.hold}`)
    await comments.getByRole('button', { name: 'Post' }).click()
    const held = comments.locator('.pc-comment.held')
    await expect(held.getByText('Held for review')).toBeVisible()
    await shot(page, info, 'spaces-comments-03-held')
    const ownerHeld = ownerComments.locator('.pc-comment.held')
    await expect(ownerHeld.getByRole('button', { name: 'Approve' })).toBeVisible({ timeout: 15_000 })
    await shot(other.page, info, 'spaces-comments-04-review')
    await ownerHeld.getByRole('button', { name: 'Approve' }).click()
    await expect(held).toHaveCount(0, { timeout: 15_000 })
    // Refused, with its reason; nothing is kept.
    await box.fill(`You ${llmWords.block}`)
    await comments.getByRole('button', { name: 'Post' }).click()
    await expect(comments.getByText('This comment looks abusive')).toBeVisible()
    await shot(page, info, 'spaces-comments-05-refused')
    await box.fill('')
  }

  // The news card counts the comments readers see.
  await page.goto('/spaces')
  const want = moderated ? 3 : 2
  await expect(page.locator('.news-card', { hasText: 'Saturday picnic' }).locator('.news-comments')).toHaveText(String(want))
  await shot(page, info, 'spaces-comments-06-news')
  expect(policy).toEqual([])
  await other.ctx.close()

  // The comment box is the shared text box (.field), never the browser's
  // bare one: its padding is the design system's.
  await page.goto(href)
  expect(await page.getByRole('textbox', { name: 'Add a comment' }).evaluate((el) => getComputedStyle(el).paddingLeft)).toBe('10px')

  // Administration, Spaces: the moderation settings, drawn with the
  // shared switch and text boxes, and saved.
  const adminCtx = await browser.newContext({ ...info.project.use })
  const admin = await adminCtx.newPage()
  await signIn(admin, 'admin', adminPassword())
  await signedIn(admin)
  await admin.goto('/admin/spaces')
  const mod = admin.getByRole('region', { name: 'Comment moderation' })
  await expect(mod.getByRole('switch', { name: 'Moderate comments' })).toBeVisible()
  const figure = mod.getByRole('spinbutton', { name: 'Spam allow' })
  expect(await figure.evaluate((el) => getComputedStyle(el).paddingLeft)).toBe('10px')
  await mod.getByRole('button', { name: 'Save' }).scrollIntoViewIfNeeded()
  await shot(admin, info, 'spaces-comments-07-admin')
  await mod.getByRole('button', { name: 'Save' }).click()
  await expect(admin.getByText('Saved', { exact: true })).toBeVisible()
  await adminCtx.close()
  await o.dispose()
})
