import { describe, expect, it } from 'vitest'
import type { ChatItem, ToolStep } from './capi'
import { blocksOf, lineOf, nowOf } from './activity'

const step = (id: string, tool: string, extra: Partial<ToolStep> = {}): ChatItem =>
  ({ kind: 'step', id, step: { id, tool, label: `Doing ${tool}`, state: 'done', ...extra } })
const answer = (id: string, text: string, reasoning?: string): ChatItem => ({ kind: 'answer', id, text, reasoning })
const pubmed = { did: 'searched PubMed' }
const paper = { did: 'read a paper', dids: 'read # papers' }

describe("an answer's activity", () => {
  it('groups thoughts and plain steps before the words, the words apart', () => {
    const items = [answer('1', '', 'Hmm'), step('a', 'pubmed_search', pubmed), step('b', 'pubmed_read', paper), answer('2', 'The answer', 'So')]
    const b = blocksOf(items)
    expect(b.map((x) => x.kind)).toEqual(['activity', 'item'])
    expect(b[0].kind === 'activity' && b[0].items.map((x) => x.id)).toEqual(['1', 'a', 'b', '2'])
  })

  it('keeps a step with a view of its own (a figure) and an action in sight', () => {
    const fig = step('f', 'draw_figure', { did: 'drew a figure', view: { svg: '' } })
    const act: ChatItem = { kind: 'action', id: '9', action: { id: 9, tool: 'create_event', summary: 'Add', fields: [], state: 'pending' } }
    const b = blocksOf([step('a', 'search_files', { did: 'searched files' }), fig, act, answer('3', 'Done')])
    expect(b.map((x) => (x.kind === 'item' ? x.it.id : 'activity'))).toEqual(['activity', 'f', '9', '3'])
    // A figure still being drawn is activity.
    expect(blocksOf([step('f', 'draw_figure', { state: 'running' })])[0].kind).toBe('activity')
  })

  it('says what was done, each tool once, counted, with the time', () => {
    const items = [step('a', 'pubmed_search', { ...pubmed, at: 2000 }), step('b', 'pubmed_read', { ...paper, at: 9000 }),
      step('c', 'pubmed_read', { ...paper, at: 11600 }), step('d', 'pubmed_read', paper), step('e', 'pubmed_read', paper),
      step('l', 'load_tools', {})]
    expect(lineOf(items, false, true)).toBe('Searched PubMed, read 4 papers · 12 s')
    expect(lineOf(items, false, false)).toBe('Searched PubMed, read 4 papers')
  })

  it('leaves failed steps out of the line, unless the answer failed', () => {
    const items = [step('a', 'web_search', { did: 'searched the web' }), step('b', 'web_read', { did: 'read web pages', state: 'failed', note: 'did not open' })]
    expect(lineOf(items, false, true)).toBe('Searched the web')
    expect(lineOf(items, true, true)).toBe('Searched the web, 1 failed')
  })

  it('falls back to "Thought" or the count', () => {
    expect(lineOf([answer('1', 'x', 'Hmm')], false, true)).toBe('Thought')
    expect(lineOf([step('l', 'load_tools', {})], false, true)).toBe('1 step')
  })

  it('shows one live line: the step running, or Thinking', () => {
    expect(nowOf([step('a', 'pubmed_search', { state: 'running', label: 'Searching PubMed' })])).toBe('Searching PubMed')
    expect(nowOf([step('a', 'x', { label: 'Done one' }), answer('2', '', 'Hmm')])).toBe('Thinking')
  })
})
