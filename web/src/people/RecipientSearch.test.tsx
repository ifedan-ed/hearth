// The people search (RecipientSearch): Enter never takes someone found for
// earlier words.
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RecipientSearch, type Recipient } from './RecipientSearch'

const answers = new Map<string, (people: { id: number; name: string }[]) => void>()
vi.mock('../api/client', async (real) => ({
  ...(await real<object>()),
  api: (_: string, path: string) => new Promise((done) => { answers.set(new URLSearchParams(path.split('?')[1]).get('q')!, (people) => done({ people })) }),
}))
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers(); document.body.replaceChildren(); answers.clear() })

describe('Enter in the people search', () => {
  it('waits for the answer to the words in the field', async () => {
    const picked: Recipient[] = []
    const host = document.body.appendChild(document.createElement('div'))
    const root = createRoot(host)
    await act(async () => root.render(<RecipientSearch label="Share with" placeholder="" kinds={['user']} onPick={async (r) => { picked.push(r); return true }} />))
    const input = host.querySelector('input')!
    const type = async (words: string) => {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, words)
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    const answer = async (words: string, people: { id: number; name: string }[]) => {
      await act(async () => { await vi.advanceTimersByTimeAsync(200) })
      await act(async () => answers.get(words)!(people))
    }
    const enter = () => act(async () => { input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })) })

    await type('jo')
    await answer('jo', [{ id: 1, name: 'Joan' }, { id: 2, name: 'Jonas' }])
    expect(host.querySelectorAll('[role=option]')).toHaveLength(2)
    await type('jona')
    await enter()
    expect(picked).toEqual([])
    await answer('jona', [{ id: 2, name: 'Jonas' }])
    await enter()
    expect(picked.map((r) => r.id)).toEqual([2])
    await act(async () => root.unmount())
  })
})
