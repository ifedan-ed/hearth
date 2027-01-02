// What is typed into a task stays until it is saved.
import { act, createElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Collection } from '../pim/collections'
import { TaskPanel } from './TaskPanel'
import type { Task, TaskEdit } from './tapi'

vi.mock('../../ui/dictate/Dictate', () => ({ DictateButton: () => null }))

globalThis.IS_REACT_ACT_ENVIRONMENT = true
let root: Root
let task: Task
let n = 0
const list = { id: 1, name: 'Inbox', color: '#123456', writable: true } as Collection
const onEdit = vi.fn<(t: Task, e: TaskEdit) => Promise<Task | null>>()
const draw = () => act(async () => root.render(createElement(TaskPanel, {
  task, lists: [list], all: [task], onEdit, onComplete: () => {}, onDelete: () => {}, onMove: () => {}, onAddSub: async () => {}, onClose: () => {},
})))
const mount = () => {
  root = createRoot(document.body.appendChild(document.createElement('div')))
  return draw()
}
const field = (label: string) => document.querySelector<HTMLTextAreaElement>(label === 'Title' ? '.tsummary' : '#t-notes')!
const type = (label: string, v: string) => act(async () => {
  const box = field(label)
  box.focus()
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(box, v)
  box.dispatchEvent(new Event('input', { bubbles: true }))
})
const leave = (label: string) => act(async () => field(label).blur())

beforeEach(async () => {
  task = { list: 1, uri: `${++n}.ics`, etag: 'e', uid: `${n}`, summary: 'Call the bank', description: 'Old notes', status: 'NEEDS-ACTION', priority: 0, percent: 0, categories: [] }
  onEdit.mockReset()
  await mount()
})
afterEach(async () => {
  await act(async () => root.unmount())
  document.body.innerHTML = ''
})

// failing stands for the list: the new text shows at once, then the old
// one is back, as the save failed.
const failing = async (t: Task, e: TaskEdit) => {
  const was = t
  task = { ...t, ...e } as Task
  await draw()
  task = was
  await draw()
  return null
}

it.each([['Title', 'Call both banks'], ['Notes', 'A long new note']])('%s typed stays when its save fails, and is saved at the next try', async (label, text) => {
  let answer!: () => void
  const held = new Promise<void>((r) => { answer = r })
  onEdit.mockImplementationOnce((t, e) => held.then(() => failing(t, e)))
  await type(label, text)
  await leave(label)
  // Not inside an act: each of its two drawings must happen.
  answer()
  await onEdit.mock.results[0].value
  await draw()
  expect(onEdit).toHaveBeenCalledOnce()
  expect(field(label).value).toBe(text)
  // The panel closed and opened again still has it.
  await act(async () => root.unmount())
  await mount()
  expect(field(label).value).toBe(text)
  onEdit.mockImplementationOnce(async (t, e) => (task = { ...t, ...e } as Task))
  await act(async () => field(label).focus())
  await leave(label)
  expect(onEdit).toHaveBeenCalledTimes(2)
  await draw()
  expect(field(label).value).toBe(text)
  // Saved: the field follows the task again.
  task = { ...task, summary: 'From a phone', description: 'From a phone' }
  await draw()
  expect(field(label).value).toBe('From a phone')
})

it('notes being typed stay when another device changes the task', async () => {
  await type('Notes', 'Half a sen')
  task = { ...task, etag: 'f', description: 'From a phone' }
  await draw()
  expect(field('Notes').value).toBe('Half a sen')
  expect(field('Title').value).toBe('Call the bank')
})

it('notes someone else saved meanwhile are shown before anything is saved over them', async () => {
  const button = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === name)
  const press = (name: string) => act(async () => button(name)!.click())
  onEdit.mockImplementation(async (t, e) => (task = { ...t, ...e } as Task))
  const both = async () => {
    await type('Notes', 'Mine')
    task = { ...task, etag: 'f', description: 'Theirs' }
    await draw()
    await leave('Notes')
  }
  await both()
  expect(onEdit).not.toHaveBeenCalled()
  expect(document.querySelector('[role=alert]')!.textContent).toContain('Theirs')
  // The question stands when the task is opened again.
  await act(async () => root.unmount())
  await mount()
  expect(field('Notes').value).toBe('Mine')
  await press('Use theirs')
  expect(field('Notes').value).toBe('Theirs')
  expect(onEdit).not.toHaveBeenCalled()

  task = { ...task, description: 'Old notes' }
  await draw()
  await both()
  await press('Keep mine')
  await draw()
  expect(onEdit.mock.calls.map(([, e]) => e)).toEqual([{ description: 'Mine' }])
  expect(field('Notes').value).toBe('Mine')
  expect(button('Keep mine')).toBeUndefined()
})

it('what is typed on while a save is going is no question', async () => {
  let answer!: () => void
  onEdit.mockImplementationOnce(async (t, e) => {
    task = { ...t, ...e } as Task
    await new Promise<void>((r) => { answer = r })
    return task
  })
  await type('Notes', 'One')
  await leave('Notes')
  await draw()
  await type('Notes', 'One two')
  await act(async () => answer())
  await draw()
  expect(document.querySelector('[role=alert]')).toBeNull()
  onEdit.mockImplementationOnce(async (t, e) => (task = { ...t, ...e } as Task))
  await leave('Notes')
  expect(onEdit).toHaveBeenLastCalledWith(expect.anything(), { description: 'One two' })
})

it('a due date being typed is not taken away on the way', async () => {
  task = { ...task, due: '2027-01-15', rrule: 'FREQ=DAILY' }
  await draw()
  const due = document.querySelector<HTMLInputElement>('[aria-label="Due date"]')!
  for (const v of ['', '0202-01-16', '2027-01-16']) {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(due, v)
      due.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
  expect(onEdit.mock.calls.map(([, e]) => e.due)).toEqual(['2027-01-16'])
})
