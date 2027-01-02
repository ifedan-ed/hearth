// Contacts: making, editing, a photo, groups, search, import, duplicates
// and merging, sharing an address book; the people card. Screenshots
// b0-bx.
import { fileURLToPath } from 'node:url'
import { expect, test } from '@playwright/test'
import { api, isPhone, makeUser, nav, openApp, password, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

const vcf = [
  'BEGIN:VCARD\r\nVERSION:3.0\r\nUID:imp-grace\r\nFN:Grace Hopper\r\nN:Hopper;Grace;;;\r\nORG:US Navy\r\nTITLE:Rear Admiral\r\nTEL;TYPE=CELL:+1 555 0100\r\nEMAIL;TYPE=WORK:grace@navy.example\r\nCATEGORIES:Pioneers\r\nEND:VCARD\r\n',
  'BEGIN:VCARD\r\nVERSION:2.1\r\nN:Lovelace;Ada\r\nTEL;HOME:+44 20 7946 0001\r\nEMAIL:ada@analytical.example\r\nEND:VCARD\r\n',
  'BEGIN:VCARD\r\nVERSION:4.0\r\nUID:imp-grace-2\r\nFN:Grace B. Hopper\r\nEMAIL:GRACE@navy.example\r\nNOTE:Wrote the first compiler\r\nEND:VCARD\r\n',
  'BEGIN:VCARD\r\nVERSION:4.0\r\nUID:imp-alan\r\nFN:Alan Turing\r\nTEL:+44 161 496 0000\r\nCATEGORIES:Pioneers\r\nEND:VCARD\r\n',
].join('')

// A photo to upload: any picture (it is cropped square on the server).
const photo = fileURLToPath(new URL('fixtures/photo.png', import.meta.url))

test('contacts: make, edit, photo, groups, import, duplicates, share', async ({ page, baseURL }, info) => {
  const policy = watchPolicy(page)
  const name = unique(info, 'ct')
  const friend = unique(info, 'cf')
  await makeUser(baseURL!, name, { displayName: 'Cora Contacts' })
  await makeUser(baseURL!, friend, { displayName: 'Finn Friend' })
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Contacts')
  const books = () => nav(page, 'Address books and groups')
  await expect(page.getByText('No contacts yet')).toBeVisible()
  await shot(page, info, 'b0-contacts-empty')

  // A new contact.
  await (await books()).getByRole('button', { name: 'New contact' }).click()
  const ed = page.getByRole('form', { name: 'New contact' })
  await ed.getByLabel('First name').fill('Katherine')
  await ed.getByLabel('Last name').fill('Johnson')
  await ed.getByLabel('Organisation').fill('NASA')
  await ed.getByRole('button', { name: 'Add phone' }).click()
  await ed.getByLabel('Phone 1', { exact: true }).fill('+1 757 555 0199')
  await ed.getByRole('button', { name: 'Add email' }).click()
  await ed.getByLabel('Email 1', { exact: true }).fill('katherine@nasa.example')
  await ed.getByLabel('Birthday').fill('1918-08-26')
  await ed.getByLabel('Choose a photo').setInputFiles(photo)
  await shot(page, info, 'b1-contact-new')
  await ed.getByRole('button', { name: 'Save' }).first().click()
  const card = page.getByRole('article', { name: 'Katherine Johnson' })
  await expect(card.getByRole('heading', { name: 'Katherine Johnson' })).toBeVisible()
  await expect(card.getByRole('link', { name: 'katherine@nasa.example' })).toBeVisible()
  await expect(card.locator('img.cphoto')).toBeVisible()
  await expect(card.getByText(/1918/)).toBeVisible()
  await shot(page, info, 'b2-contact-details')

  // Into a group from the card, at once.
  await card.getByLabel('Add to a group').fill('Mathematicians')
  await card.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(card.locator('.chip', { hasText: 'Mathematicians' })).toBeVisible()

  // Edit: a job title; the rest stays.
  await card.getByRole('button', { name: 'Edit' }).click()
  const ed2 = page.getByRole('form', { name: 'Edit Katherine Johnson' })
  // What is typed while the photo is being removed stays.
  let typed = () => {}
  const wait = new Promise<void>((done) => { typed = done })
  await page.route(/\/photo$/, async (r) => { await wait; await r.continue() })
  await ed2.getByRole('button', { name: 'Remove', exact: true }).first().click()
  await ed2.getByLabel('Job title').fill('Research mathematician')
  typed()
  await expect(ed2.getByRole('button', { name: 'Add photo' })).toBeVisible()
  await expect(ed2.getByLabel('Job title')).toHaveValue('Research mathematician')
  await page.unroute(/\/photo$/)
  await shot(page, info, 'b3-contact-edit')
  // Leaving with changes asks first (on a phone the back gesture too);
  // keeping on keeps what was typed.
  if (isPhone(info)) await page.goBack()
  else await ed2.getByRole('button', { name: 'Cancel' }).first().click()
  const discard = page.getByRole('dialog', { name: 'Discard' })
  await discard.getByRole('button', { name: 'Cancel' }).click()
  await expect(discard).toBeHidden()
  await expect(ed2.getByLabel('Job title')).toHaveValue('Research mathematician')
  await ed2.getByRole('button', { name: 'Save' }).first().click()
  await expect(card.getByText(/Research mathematician/)).toBeVisible()
  await expect(card.locator('.chip', { hasText: 'Mathematicians' })).toBeVisible()

  // Import a file: 3.0, 2.1 and 4.0 cards.
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the list' }).click()
  await (await books()).getByRole('button', { name: 'Import' }).click()
  const imp = page.getByRole('dialog', { name: 'Import contacts' })
  await imp.getByLabel('A vCard file (.vcf)').setInputFiles({ name: 'people.vcf', mimeType: 'text/vcard', buffer: Buffer.from(vcf) })
  await imp.getByRole('button', { name: 'Import' }).click()
  await expect(imp.getByText('4 added, 0 updated.')).toBeVisible()
  await shot(page, info, 'b4-import-done')
  await imp.getByRole('button', { name: 'Done' }).click()
  const list = page.getByRole('list', { name: 'Contacts' })
  await expect(list.getByRole('listitem')).toHaveCount(5)
  await shot(page, info, 'b5-contacts-list')

  // Search: by name, by phone digits.
  const search = page.getByRole('searchbox', { name: 'Search contacts' })
  await search.fill('lovelace')
  await expect(list.getByRole('listitem')).toHaveCount(1)
  await search.fill('7946')
  await expect(list.getByRole('listitem', { name: undefined }).filter({ hasText: 'Lovelace' })).toHaveCount(1)
  await search.fill('')

  // A group filter.
  await (await books()).getByRole('button', { name: /^Pioneers/ }).click()
  await expect(list.getByRole('listitem')).toHaveCount(2)
  await shot(page, info, 'b6-group')
  await (await books()).getByRole('button', { name: /All contacts/ }).click()

  // Duplicates: the two Graces share an email; merge them.
  await (await books()).getByRole('button', { name: 'Find duplicates' }).click()
  const set = page.locator('.dupe-set').first()
  await expect(set.getByText('Same email')).toBeVisible()
  await shot(page, info, 'b7-duplicates')
  await set.getByRole('button', { name: /Merge 2/ }).click()
  await expect(page.getByText('No duplicates found')).toBeVisible()
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the list' }).click()
  await expect(list.getByRole('listitem')).toHaveCount(4)
  await list.getByRole('listitem').filter({ hasText: 'Grace Hopper' }).click()
  const grace = page.getByRole('article', { name: 'Grace Hopper' })
  await expect(grace.getByText('Wrote the first compiler')).toBeVisible()
  await expect(grace.getByRole('link', { name: '+1 555 0100' })).toBeVisible()

  // Share the address book with a friend, read-only.
  if (isPhone(info)) await page.getByRole('button', { name: 'Back to the list' }).click()
  await (await books()).getByRole('button', { name: 'Actions for Contacts' }).click()
  await page.getByRole('menuitem', { name: 'Share' }).click()
  const share = page.getByRole('dialog', { name: 'Share Contacts' })
  await share.getByLabel('Share with').fill(friend)
  await share.getByRole('option', { name: new RegExp(friend) }).click()
  await expect(share.locator('.share-list').getByText('Finn Friend')).toBeVisible()
  await shot(page, info, 'b8-share-book')
  await share.getByRole('button', { name: 'Close' }).click()

  // The friend sees the shared book, read-only.
  const f = await api(baseURL!, friend, password)
  const seen = (await f.call('GET', '/contacts')) as { contacts: { fn: string }[] }
  expect(seen.contacts.map((c) => c.fn)).toContain('Grace Hopper')
  await f.dispose()

  // Delete one: gone at once.
  await list.getByRole('listitem').filter({ hasText: 'Alan Turing' }).click()
  const alan = page.getByRole('article', { name: 'Alan Turing' })
  await alan.getByRole('button', { name: 'More actions' }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  if (isPhone(info)) await expect(page.getByRole('searchbox', { name: 'Search contacts' })).toBeVisible()
  await expect(list.getByRole('listitem').filter({ hasText: 'Alan Turing' })).toHaveCount(0)
  expect(policy).toEqual([])
})

// The card chosen in one set stays chosen when another set leaves the list.
test('contacts: the choice in a set of duplicates stays its own', async ({ page, baseURL }, info) => {
  const name = unique(info, 'cd')
  await makeUser(baseURL!, name, { displayName: 'Dora Double' })
  await signIn(page, name, password)
  await signedIn(page)
  await openApp(page, 'Contacts')
  const file = ['Anna Berg', 'Annette Berg', 'Zoe Quist', 'Zara Quist'].map((fn, i) =>
    `BEGIN:VCARD\r\nVERSION:4.0\r\nUID:twice-${i}\r\nFN:${fn}\r\nEMAIL:${i < 2 ? 'berg' : 'quist'}@example.org\r\nEND:VCARD\r\n`).join('')
  await page.getByRole('button', { name: 'Import a vCard file' }).click()
  const imp = page.getByRole('dialog', { name: 'Import contacts' })
  await imp.getByLabel('A vCard file (.vcf)').setInputFiles({ name: 'twice.vcf', mimeType: 'text/vcard', buffer: Buffer.from(file) })
  await imp.getByRole('button', { name: 'Import' }).click()
  await imp.getByRole('button', { name: 'Done' }).click()
  await (await nav(page, 'Address books and groups')).getByRole('button', { name: 'Find duplicates' }).click()
  const sets = page.locator('.dupe-set')
  await expect(sets).toHaveCount(2)
  const later = sets.nth(1).getByRole('radio')
  await later.nth(1).check()
  await sets.nth(0).getByRole('button', { name: 'Not the same' }).click()
  await expect(sets).toHaveCount(1)
  await expect(sets.nth(0).getByRole('radio').nth(1)).toBeChecked()
})

test('contacts: one being written asks before a link or Back takes it away', async ({ page, baseURL }, info) => {
  const me = unique(info, 'cask')
  await makeUser(baseURL!, me)
  await signIn(page, me, password)
  await signedIn(page)
  await page.goto('/contacts')
  await (isPhone(info) ? page.getByRole('button', { name: 'New contact' }).first() : (await nav(page, 'Address books and groups')).getByRole('button', { name: 'New contact' })).click()
  const job = page.getByLabel('Job title')
  await job.fill('Gardener')
  const discard = page.getByRole('dialog', { name: 'Discard' })
  await page.evaluate(() => history.back())
  await expect(discard).toBeVisible()
  await discard.getByRole('button', { name: 'Cancel' }).click()
  await expect(job).toHaveValue('Gardener')
  if (!isPhone(info)) {
    await (await nav(page, 'Address books and groups')).getByRole('button', { name: 'Find duplicates' }).click()
    await expect(discard).toBeVisible()
    await discard.getByRole('button', { name: 'Cancel' }).click()
    await expect(job).toHaveValue('Gardener')
  }
  await page.evaluate(() => history.back())
  await discard.getByRole('button', { name: 'Discard' }).click()
  await expect(job).toHaveCount(0)
  await expect(page).toHaveURL(/\/contacts$/)
})
