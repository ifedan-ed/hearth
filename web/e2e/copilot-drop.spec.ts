// The Copilot always answers (docs/plans/copilot-always-answers.md), in
// the browser with the stand-in model:
//
//   - a stream that fails after the server took the turn (Safari drops a
//     long stream, as an iPhone did on 2026-12-01 when the answer was
//     already saved) shows the saved answer, never "The Copilot could not
//     be reached";
//   - a question nothing answers runs to the step limit and is answered
//     from what was found, with Continue under it;
//   - a stream cut while the answer is still being written: the server
//     writes it to its end all the same (since 2026-12-07, "One chat on
//     several devices" in docs/copilot-v2.md: a turn no longer depends on
//     the device), and the page, reading the saved chat while it is busy,
//     shows it whole, with no Continue.
//
// The cut is made in the page: its fetch of the turn's stream is wrapped
// so that, after a given number of events, the reader fails with
// Safari's own "Load failed" TypeError. "after" reads the server's whole
// stream first (the server finishes, as in the real case); "during"
// cancels it, so the server sees the connection go.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { makeUser, openCopilot, password, sendChat, shot, signIn, signedIn, unique, watchPolicy } from './helpers'

test.skip(!process.env.E2E_COPILOT_STANDIN, 'the stand-in model answers (E2E_COPILOT_STANDIN=1)')

type Cut = { events: number; when: 'after' | 'during' }

// cutStreams wraps the page's fetch: the next stream of a Copilot turn
// fails after cut.events events (window.cpCut, set by cutNext).
async function cutStreams(page: Page) {
  await page.addInitScript(() => {
    const w = window as unknown as { cpCut?: Cut | null }
    const real = window.fetch.bind(window)
    window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      const res = await real(input, init)
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      const cut = w.cpCut
      if (!cut || !/\/api\/v1\/copilot\/(send|chats\/\d+\/(regenerate|runs\/\d+\/continue))$/.test(url) || !res.ok || !res.body) return res
      w.cpCut = null
      const reader = res.body.getReader()
      const enc = new TextEncoder()
      const dec = new TextDecoder()
      let buf = ''
      let sent = 0
      let all: string[] | null = null
      const body = new ReadableStream<Uint8Array>({
        async pull(ctl) {
          if (cut.when === 'after' && all === null) {
            // The whole stream first: the server finishes the turn.
            for (;;) {
              const { value, done } = await reader.read()
              if (done) break
              buf += dec.decode(value, { stream: true })
            }
            all = buf.split('\n\n').filter(Boolean).map((b) => b + '\n\n')
          }
          if (all) {
            if (sent < cut.events && sent < all.length) {
              ctl.enqueue(enc.encode(all[sent++]))
              return
            }
            ctl.error(new TypeError('Load failed'))
            return
          }
          const { value, done } = await reader.read()
          if (done) { ctl.close(); return }
          const text = dec.decode(value, { stream: true })
          sent += (text.match(/\n\n/g) ?? []).length
          ctl.enqueue(value)
          if (sent >= cut.events) {
            // The connection goes: the server sees it, the page errors.
            await reader.cancel()
            ctl.error(new TypeError('Load failed'))
          }
        },
      })
      return new Response(body, { status: res.status, headers: res.headers })
    }
  })
}

async function cutNext(page: Page, cut: Cut) {
  await page.evaluate((c) => { (window as unknown as { cpCut: Cut }).cpCut = c }, cut)
}

async function ask(page: Page, text: string) {
  await page.getByRole('textbox', { name: 'Ask the Copilot' }).fill(text)
  await sendChat(page)
}

const lastTurn = (page: Page) => page.locator('.cp-turn').last()

async function start(page: Page, baseURL: string, info: TestInfo, prefix: string) {
  const name = unique(info, prefix)
  await makeUser(baseURL, name, { displayName: 'Dana Drop' })
  await cutStreams(page)
  await signIn(page, name, password)
  await signedIn(page)
  await openCopilot(page)
}

test('a dropped stream shows the saved answer; the step limit answers with Continue', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  await start(page, baseURL!, info, 'cd')
  // The real case: the server answers in full (16 steps, the wrap-up),
  // the page's stream fails after a few events.
  await cutNext(page, { events: 6, when: 'after' })
  await ask(page, "keep looking for 'appointment' in my files")
  const turn = lastTurn(page)
  await expect(turn.getByText('I did not find the answer itself.')).toBeVisible({ timeout: 60_000 })
  await expect(page.getByText('The Copilot could not be reached')).toHaveCount(0)
  await expect(page.locator('.cp-error')).toHaveCount(0)
  // Where it looked, in plain words: never a tool's name.
  await expect(turn.getByText(/I looked in your (mail|files)/)).toBeVisible()
  await expect(turn.getByText(/search_mail|search_files/)).toHaveCount(0)
  await expect(turn.getByRole('button', { name: 'Continue' })).toBeVisible()
  await shot(page, info, 'cd01-limit-answered')

  // Continue goes on from what was found: one more answer under it, and
  // nothing left to continue.
  await turn.getByRole('button', { name: 'Continue' }).click()
  await expect(turn.getByText('I looked further and found nothing more.')).toBeVisible({ timeout: 30_000 })
  await expect(turn.getByText('I did not find the answer itself.')).toBeVisible()
  await expect(turn.getByRole('button', { name: 'Continue' })).toHaveCount(0)
  await shot(page, info, 'cd02-continued')
  expect(policy).toEqual([])
})

test('a stream cut mid-answer: the answer is written to its end and shown whole', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const policy = watchPolicy(page)
  await start(page, baseURL!, info, 'cm')
  // The stand-in writes a word every 25 ms: the cut comes while it writes.
  await cutNext(page, { events: 30, when: 'during' })
  await ask(page, 'Tell me about the weather at length')
  const turn = lastTurn(page)
  // What came before the cut shows at once; the page reads the saved
  // chat while the server goes on, until every one of the stand-in's 40
  // sentences is there.
  const sentences = async () => ((await turn.locator('.cp-md').textContent()) ?? '').match(/keeps writing/g)?.length ?? 0
  await expect.poll(sentences, { timeout: 30_000 }).toBe(40)
  await expect(turn.locator('.cp-answer-tools')).toBeVisible()
  await expect(turn.getByRole('button', { name: 'Continue' })).toHaveCount(0)
  await expect(page.locator('.cp-error')).toHaveCount(0)
  await shot(page, info, 'cd03-cut-finished')
  expect(policy).toEqual([])
})
