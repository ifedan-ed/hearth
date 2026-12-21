// Save while an automatic send is waiting for its acknowledgement.
// Hold the reply from the throwaway Office engine, not the request. The
// text has reached the engine. A user Save must also reach Hearth before
// the last editor closes the document.
import { expect, test } from '@playwright/test'
import { makeUser, password, signIn, signedIn, unique, watchPolicy } from './helpers'
import { dismiss, docText, editor, loaded, session, type, until } from './office-helpers'

test.skip(!process.env.E2E_OFFICE_URL, 'needs the office engine (scripts/office-engines.sh up)')
test.setTimeout(180_000)

for (const via of ['shortcut', 'button']) {
  test('Save from the ' + via + ' during an automatic save writes the open file', async ({ page, baseURL }, info) => {
    test.skip(info.project.name !== 'desktop', 'the desktop editor and its Save button in Chromium')
    const who = unique(info, 'oac')
    const line = 'Saved while the editor was sending changes'
    const path = '/Overlap.docx'
    const bad = watchPolicy(page)
    await makeUser(baseURL!, who)
    const api = await session(baseURL!, who)
    let armed = false
    let release: (() => void) | undefined
    let requests = 0
    try {
      const doc = await api.json('POST', '/office/new', { folder: '/', kind: 'document', name: 'Overlap' })
      await page.routeWebSocket(/\/doc\/[^/]+\/c\//, (socket) => {
        const server = socket.connectToServer()
        server.onMessage((data) => {
          if (armed && !release && typeof data === 'string' && data.includes('"type":"unSaveLock"')) {
            release = () => socket.send(data)
            return
          }
          socket.send(data)
        })
        socket.onMessage((data) => {
          if (typeof data === 'string' && data.includes('"type":"forceSaveStart"')) requests++
          server.send(data)
        })
      })
      await signIn(page, who, password)
      await signedIn(page)
      await page.goto('/office/' + doc.id)
      await loaded(page)
      const ed = await editor(page)
      await dismiss(page)
      armed = true
      await type(page, line)
      await expect.poll(() => !!release, { timeout: 15_000 }).toBe(true)
      // In the two-row layout a hidden toolbar copy has the same
      // shortcut. Use the Save control a person can reach in the header.
      if (via === 'button') await ed.getByRole('button', { name: 'Save (Ctrl+S)', exact: true }).click()
      else await page.keyboard.press('Control+s')
      armed = false
      release!()
      release = undefined
      const read = async () => docText(await api.bytes(path)).includes(line)
      const open = await until(read, 30_000)
      const whileOpen = requests
      await page.getByRole('button', { name: 'Back to files' }).click()
      await expect(page.locator('.office-stage')).toHaveCount(0)
      const closed = await until(read)
      console.log('[Office Save]', via, 'host save requests', whileOpen, 'while open', open, 'after close', closed)
      expect({ open, closed, whileOpen }).toEqual({ open: true, closed: true, whileOpen: 1 })
      expect(bad).toEqual([])
    } finally {
      if (armed) release?.()
      await api.ctx.dispose()
    }
  })
}
