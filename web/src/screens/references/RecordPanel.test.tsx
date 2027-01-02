// A note or an edit not saved yet is asked about before it is left, and
// the list is told of it; a note that could not be deleted says so.
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import RecordPanel from './RecordPanel'

const had = vi.hoisted(() => ({ ask: vi.fn(), deleteNote: vi.fn(), editNote: vi.fn(), update: vi.fn(), item: vi.fn() }))
vi.mock('../../ui/ui', async (real) => ({ ...await real<object>(), ask: had.ask }))
vi.mock('../files/useLinkedFile', () => ({ useLinkedFile: () => ({ viewer: null, open: () => {} }) }))
vi.mock('../../ui/layout', () => ({
  AppSidebar: ({ children, tabs, onTab }: { children: React.ReactNode; tabs: { id: string }[]; onTab: (t: string) => void }) => (
    <div>{tabs.map((t) => <button key={t.id} data-tab={t.id} onClick={() => onTab(t.id)} />)}{children}</div>
  ),
}))
vi.mock('./rapi', async (real) => {
  const r = await real<{ rapi: object }>()
  return { ...r, rapi: { ...r.rapi, item: had.item, deleteNote: had.deleteNote, editNote: had.editNote, update: had.update } }
})

const record = { id: 4, csl: { type: 'article-journal', title: 'A', DOI: '10.1/old' }, tags: ['x, y'], notes: [{ id: 1, body: 'First' }], files: [], collections: [], extra: {}, check: { state: '', source: '' }, uri: '' }
let host: HTMLElement
let root: Root
let unsaved = false
// The list, which keeps the flag.
function List() {
  const [dirty, setDirty] = useState(false)
  unsaved = dirty
  return <RecordPanel id={4} lib={1} collections={[]} canEdit unsaved={dirty} onDirty={setDirty} onClose={() => {}} onChanged={() => {}} />
}
const press = (find: string | ((b: HTMLButtonElement) => boolean)) => act(async () => {
  const b = typeof find === 'string' ? host.querySelector<HTMLElement>(find) : [...host.querySelectorAll('button')].find(find)
  b!.click()
})
const type = (el: HTMLTextAreaElement, text: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(el, text)
  el.dispatchEvent(new Event('input', { bubbles: true }))
})
beforeEach(async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  had.item.mockReset().mockResolvedValue(record)
  had.ask.mockReset()
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
  await act(async () => root.render(<List />))
})
afterEach(async () => {
  await act(async () => root.unmount())
  host.remove()
})

test('a note being written is asked about before another tab', async () => {
  await press('[data-tab="notes"]')
  await press((b) => b.textContent === 'Add note')
  expect(unsaved).toBe(false)
  await type(host.querySelector('textarea')!, 'Half a thought')
  expect(unsaved).toBe(true)
  had.ask.mockResolvedValueOnce(false)
  await press('[data-tab="files"]')
  expect(had.ask).toHaveBeenCalledTimes(1)
  expect(host.querySelector('textarea')!.value).toBe('Half a thought')
  had.ask.mockResolvedValueOnce(true)
  await press('[data-tab="files"]')
  expect(host.querySelector('textarea')).toBeNull()
  expect(unsaved).toBe(false)
})

test('a note that could not be deleted says so', async () => {
  await press('[data-tab="notes"]')
  had.ask.mockResolvedValueOnce(true)
  had.deleteNote.mockRejectedValueOnce(new Error('no'))
  await press('[aria-label="Delete note"]')
  await vi.waitFor(() => expect(host.querySelector('.error-text')).not.toBeNull())
})

test('a save keeps what someone else changed since the record was opened', async () => {
  await press((b) => b.textContent === 'Edit')
  await type(host.querySelector('textarea')!, 'A title')
  had.item.mockResolvedValue({ ...record, csl: { ...record.csl, DOI: '10.1/right' } })
  had.update.mockResolvedValue(record)
  await press((b) => b.textContent === 'Save')
  await vi.waitFor(() => expect(had.update).toHaveBeenCalled())
  expect(had.update.mock.calls[0][1]).toMatchObject({ csl: { title: 'A title', DOI: '10.1/right' }, setTags: false })
})

test('a note someone else changed meanwhile is shown before it is replaced', async () => {
  await press('[data-tab="notes"]')
  await press('[aria-label="Edit note"]')
  await type(host.querySelector('textarea')!, 'First, mine')
  had.item.mockResolvedValue({ ...record, notes: [{ id: 1, body: 'First, theirs' }] })
  had.editNote.mockResolvedValue({})
  await press((b) => b.textContent === 'Save')
  await vi.waitFor(() => expect(host.querySelector('.error-text')!.textContent).toContain('Someone else'))
  expect(had.editNote).not.toHaveBeenCalled()
  await vi.waitFor(() => expect(host.textContent).toContain('First, theirs'))
  expect(host.querySelector('textarea')!.value).toBe('First, mine')
  await press((b) => b.textContent === 'Save')
  await vi.waitFor(() => expect(had.editNote).toHaveBeenCalledWith(1, 'First, mine'))
})
