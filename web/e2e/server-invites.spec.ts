// Invitations between servers (internal/talk invites.go) on the web: in
// Settings, Other servers, an invitation's link; its page, which asks for
// the invited person's server and sends them on to it; the person met, in
// one's contacts, in Share with and in New chat; and accepting what
// somebody sent, from the page their server's link leads to or typed in.
// The other server is a stand-in that signs (other-server.ts); two whole
// servers, and one that signs nothing, are TestTalkInvitations
// (internal/httpapi). Runs at desktop and phone width and on the iPhone.
import { expect, test } from '@playwright/test'
import { makeUser, password, shot, signedIn, signIn, unique, uploadFile, watchPolicy } from './helpers'
import { otherServer, talkServer } from './other-server'

test('people of other servers are invited, and their invitations accepted', async ({ page, browser, baseURL }, info) => {
  const ben = unique(info, 'inv')
  await makeUser(baseURL!, ben, { displayName: 'Ben Okafor' })
  await uploadFile(baseURL!, ben, '/Packing list.txt', Buffer.from('boots, a map'))
  const there = await talkServer(baseURL!), plain = await otherServer()
  try {
    const bad = watchPolicy(page)
    await signIn(page, ben, password)
    await signedIn(page)
    await page.goto('/settings/servers')
    await expect(page.getByText('No open invitations')).toBeVisible()
    await page.getByRole('button', { name: 'Invite', exact: true }).click()
    const link = await page.getByLabel('Invitation link').innerText()
    expect(link).toContain('/invite/server?token=')
    await shot(page, info, 'invites1-link')

    // The link, opened by somebody signed out.
    const context = await browser.newContext()
    const guest = await context.newPage()
    await guest.goto(link)
    await expect(guest.getByRole('heading', { name: 'Invitation from Ben Okafor' })).toBeVisible()
    await shot(guest, info, 'invites2-page')
    await guest.getByLabel('Your server').fill(plain.address)
    await guest.getByRole('button', { name: 'Continue' }).click()
    await expect(guest.getByRole('alert')).toHaveText('That server has no page for invitations')
    const token = new URL(link).searchParams.get('token')!
    expect(Buffer.from(await guest.getByLabel('Code').inputValue(), 'base64url').toString()).toBe(`${token}@${baseURL}`)
    await shot(guest, info, 'invites3-code')
    await guest.getByLabel('Your server').fill(`ana@${there.address}`)
    await guest.getByRole('button', { name: 'Continue' }).click()
    await guest.waitForURL((u) => u.pathname === '/accept')
    expect(guest.url()).toBe(`${there.address}/accept?${new URLSearchParams({ providerDomain: baseURL!, token }).toString()}`)

    // Ana accepts there: she is here, and the invitation is used.
    expect(JSON.parse(await there.accepted(token))).toMatchObject({ userID: ben, name: 'Ben Okafor' })
    // In a new tab: WebKit's driver fails on going back from another site.
    const again = await context.newPage()
    await again.goto(link)
    await expect(again.getByRole('alert')).toHaveText('This invitation can no longer be used')
    await context.close()
    await page.reload()
    await expect(page.getByText('No open invitations')).toBeVisible()
    const people = page.getByRole('region', { name: 'People' }).getByRole('listitem')
    await expect(people).toHaveCount(1)
    await expect(people).toContainText(there.ana)

    // An invitation of Bo's, through his server's link to the page here.
    await page.goto(`/settings/servers?token=from-bo&providerDomain=${encodeURIComponent(there.address)}`)
    const dialog = page.getByRole('dialog', { name: 'Accept invitation' })
    await expect(dialog).toContainText(there.address)
    await shot(page, info, 'invites4-accept')
    await dialog.getByRole('button', { name: 'Accept' }).click()
    await expect(people).toHaveCount(2)
    await expect(page).toHaveURL(/\/settings\/servers$/)
    await people.filter({ hasText: 'Bo Lindqvist' }).getByRole('button', { name: 'Remove Bo Lindqvist' }).click()
    await page.getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(people).toHaveCount(1)

    // One typed in: no invitation, then a good one.
    await page.getByRole('button', { name: 'Accept', exact: true }).click()
    await dialog.getByLabel('Link or code').fill('good morning')
    await dialog.getByRole('button', { name: 'Accept' }).click()
    await expect(dialog.getByRole('alert')).toContainText("not an invitation's link or code")
    await dialog.getByLabel('Link or code').fill(Buffer.from(`from-bo@${there.address}`).toString('base64'))
    await dialog.getByRole('button', { name: 'Accept' }).click()
    await expect(people).toHaveCount(2)
    await shot(page, info, 'invites5-people')

    // Found by name in Share with and in New chat.
    await page.goto('/files')
    await page.getByRole('button', { name: 'Actions for Packing list.txt' }).click()
    await page.getByRole('menuitem', { name: 'Details' }).click()
    const sharing = page.getByRole('complementary', { name: 'Details' }).getByRole('region', { name: 'Sharing' })
    await sharing.getByRole('combobox', { name: 'Share with' }).fill('sousa')
    await expect(sharing.getByRole('option', { name: /Ana Sousa/ })).toContainText(there.ana)
    await page.goto('/talk')
    await page.getByRole('button', { name: 'New', exact: true }).first().click()
    await page.getByRole('menuitem', { name: 'New chat' }).click()
    await page.getByRole('dialog', { name: 'New chat' }).getByRole('searchbox', { name: 'Find people' }).fill('sousa')
    await expect(page.getByRole('option', { name: /Ana Sousa/ })).toContainText(there.ana)
    await shot(page, info, 'invites6-chat')
    expect(bad).toEqual([])
  } finally {
    there.close()
    plain.close()
  }
})
