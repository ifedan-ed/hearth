// The add-ins' bridge answers only the editor's own frames, from the
// engine's origin, and only there.
import { afterEach, expect, test, vi } from 'vitest'

vi.mock('../references/rapi', () => ({
  rapi: { search: vi.fn(async (q: string) => [{ id: 1, title: 'found ' + q }]) },
}))
vi.mock('../../lib/cite/engine', () => ({ format: vi.fn(), styles: vi.fn(async () => []) }))
// A quick action's stream: two words, then done; it stops when told to.
vi.mock('../copilot/capi', () => ({
  capi: {},
  streamTurn: vi.fn(async (_path: string, _body: unknown, on: (e: unknown) => void, signal: AbortSignal) => {
    on({ type: 'text', text: 'Fine ' })
    if (signal.aborted) return
    await new Promise((r) => setTimeout(r, 300))
    if (signal.aborted) return
    on({ type: 'text', text: 'words' })
    on({ type: 'done', firstMs: 5, run: { model: 'm1' } })
  }),
}))

import { streamTurn } from '../copilot/capi'
import { listen } from './bridge'

const ENGINE = 'https://office.example'
let stop = () => {}
afterEach(() => stop())

// fakeWindow is a frame: its parent chain and what it was sent.
function fakeWindow(parent?: object) {
  const w: { parent: object; sent: unknown[]; postMessage: (m: unknown, o: string) => void } = {
    parent: parent ?? {}, sent: [], postMessage(m, o) { this.sent.push({ m, o }) },
  }
  if (!parent) w.parent = w
  return w
}

function send(source: object, origin: string, data: unknown) {
  window.dispatchEvent(new MessageEvent('message', { data, origin, source: source as Window }))
}

test('a plugin inside the editor is answered, at the engine origin', async () => {
  const editorFrame = fakeWindow()
  const plugin = fakeWindow(fakeWindow(editorFrame))
  stop = listen(() => editorFrame as unknown as Window, ENGINE, 42)
  send(plugin, ENGINE, { hearth: 'references', id: 7, op: 'search', args: { q: 'asthma' } })
  await vi.waitFor(() => expect(plugin.sent).toHaveLength(1))
  expect(plugin.sent[0]).toEqual({ m: { hearth: 'references', id: 7, ok: true, result: [{ id: 1, title: 'found asthma' }], error: undefined }, o: ENGINE })
})

test('another origin, another frame or another shape is ignored', async () => {
  const editorFrame = fakeWindow()
  const stranger = fakeWindow()
  const plugin = fakeWindow(editorFrame)
  stop = listen(() => editorFrame as unknown as Window, ENGINE, 42)
  send(plugin, 'https://evil.example', { hearth: 'references', id: 1, op: 'search', args: { q: 'x' } })
  send(stranger, ENGINE, { hearth: 'references', id: 2, op: 'search', args: { q: 'x' } })
  send(plugin, ENGINE, { hearth: 'other', id: 3, op: 'search' })
  await new Promise((r) => setTimeout(r, 50))
  expect(plugin.sent).toHaveLength(0)
  expect(stranger.sent).toHaveLength(0)
  // An unknown request is refused, with a reason.
  send(plugin, ENGINE, { hearth: 'references', id: 4, op: 'delete-everything', args: {} })
  await vi.waitFor(() => expect(plugin.sent).toHaveLength(1))
  expect((plugin.sent[0] as { m: { ok: boolean } }).m.ok).toBe(false)
})

test('a streamed answer arrives in pieces, then its end; a cancel ends it quietly', async () => {
  const editorFrame = fakeWindow()
  const plugin = fakeWindow(editorFrame)
  stop = listen(() => editorFrame as unknown as Window, ENGINE, 42)
  send(plugin, ENGINE, { hearth: 'assistant', id: 1, op: 'task', args: { system: 's', user: 'u' } })
  await vi.waitFor(() => expect(plugin.sent).toHaveLength(3), { timeout: 3000 })
  const got = plugin.sent.map((x) => (x as { m: Record<string, unknown> }).m)
  expect(got[0]).toEqual({ hearth: 'assistant', id: 1, part: { type: 'text', text: 'Fine ' } })
  expect(got[1]).toEqual({ hearth: 'assistant', id: 1, part: { type: 'text', text: 'words' } })
  expect(got[2]).toMatchObject({ hearth: 'assistant', id: 1, ok: true, result: { model: 'm1', firstMs: 5 } })

  plugin.sent.length = 0
  send(plugin, ENGINE, { hearth: 'assistant', id: 2, op: 'task', args: { system: 's', user: 'u' } })
  await vi.waitFor(() => expect(plugin.sent).toHaveLength(1))
  send(plugin, ENGINE, { hearth: 'assistant', id: 2, op: 'cancel' })
  await new Promise((r) => setTimeout(r, 500))
  expect(plugin.sent).toHaveLength(1)
})

// The chat beside the document sends the document's file with its text:
// the id of the file open in the editor, known to this page, never one
// the add-in names. The Copilot leaves the text out when the person
// keeps it out of where that file lies (Files or Notes off).
test('the chat beside the document names the open file', async () => {
  const editorFrame = fakeWindow()
  const plugin = fakeWindow(editorFrame)
  stop = listen(() => editorFrame as unknown as Window, ENGINE, 42)
  send(plugin, ENGINE, { hearth: 'assistant', id: 9, op: 'chat', args: { text: 'hi', document: { name: 'Letter.docx', text: 'Dear', file: 7 } } })
  await vi.waitFor(() => expect(plugin.sent.length).toBeGreaterThan(0), { timeout: 3000 })
  const [path, body] = vi.mocked(streamTurn).mock.calls.at(-1)!
  expect(path).toBe('/copilot/send')
  expect((body as { document: unknown }).document).toEqual({ file: 42, name: 'Letter.docx', text: 'Dear' })
})
