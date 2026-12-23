// The Copilot's memory, a person's instructions and projects
// (docs/plans/copilot-parity.md, section 7), with the stand-in model:
// Instructions and Memory in Settings, Copilot, kept and shown again; a
// chat folder made a project (instructions, a file from Files) and a new
// chat started in it from the folder's menu. What the model is told is
// the Go tests' (copilot_memory_test.go). At desktop, phone and iPhone.
// Screenshots mem0-mem2.
import { expect, test } from '@playwright/test'
import { api, gotoSettings, makeUser, nav, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model only (E2E_COPILOT_STANDIN=1)')

test('copilot: instructions, memory and a project', async ({ page, baseURL }, info) => {
  test.setTimeout(150_000)
  const policy = watchPolicy(page)
  const name = unique(info, 'mem')
  await makeUser(baseURL!, name, { displayName: 'Mo Memory' })
  const me = await api(baseURL!, name, password)
  await me.call('PUT', '/files/content?path=' + encodeURIComponent('/Garden plan.md'), '# Beds\n')
  await me.call('POST', '/copilot/folders', { name: 'Garden' })
  await me.dispose()
  await signIn(page, name, password)
  await signedIn(page)

  // Settings, Copilot: the instructions and the memory, saved and kept.
  await gotoSettings(page, 'Copilot')
  await page.getByLabel('Instructions', { exact: true }).fill('Answer in French.')
  await page.locator('.cp-text-setting').filter({ has: page.getByLabel('Instructions', { exact: true }) }).getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.getByLabel('Memory', { exact: true }).fill('Grows tomatoes.')
  await page.locator('.cp-text-setting').filter({ has: page.getByLabel('Memory', { exact: true }) }).getByRole('button', { name: 'Save' }).click()
  await page.reload()
  await expect(page.getByLabel('Instructions', { exact: true })).toHaveValue('Answer in French.')
  await expect(page.getByLabel('Memory', { exact: true })).toHaveValue('Grows tomatoes.')
  await shot(page, info, 'mem0-settings')

  // A folder made a project: instructions and a file.
  await openCopilot(page)
  const chats = await nav(page, 'Chats')
  await chats.getByRole('button', { name: 'Actions for Garden' }).click()
  await page.getByRole('menuitem', { name: 'Project' }).click()
  const dlg = page.getByRole('dialog', { name: 'Project: Garden' })
  await dlg.getByLabel('Instructions', { exact: true }).fill('Use metric units.')
  await dlg.getByRole('button', { name: 'Add files' }).click()
  const pick = page.getByRole('dialog', { name: 'Add files' })
  await pick.getByText('Garden plan.md').click()
  await pick.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(dlg.getByText('Garden plan.md')).toBeVisible()
  await shot(page, info, 'mem1-project')
  await dlg.getByRole('button', { name: 'Save' }).click()
  await expect(dlg).toBeHidden()

  // A new chat in the project, from the folder's menu.
  await (await nav(page, 'Chats')).getByRole('button', { name: 'Actions for Garden' }).click()
  await page.getByRole('menuitem', { name: 'New chat' }).click()
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill('hello')
  await sendChat(page, page.locator('.cp-composer'))
  await expect(page.locator('.cp-composer').getByRole('button', { name: 'Send', exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(page).toHaveURL(/\/copilot\/c\/\d+$/)
  const n = await nav(page, 'Chats')
  await n.getByRole('button', { name: 'Garden', exact: true }).click()
  await expect((await nav(page, 'Chats')).getByRole('group', { name: 'Garden' }).getByRole('link', { name: 'hello' })).toBeVisible()
  await shot(page, info, 'mem2-chat-in-project')
  expect(policy).toEqual([])
})
