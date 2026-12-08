import { createElement, Suspense } from 'react'
import { renderToStaticMarkup, renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { ActionView, ToolStep } from '../capi'
import { Confirm } from './Confirm'
import { views } from './index'
import { ViewRegistry, type StepViewProps } from './registry'
import { Step } from './Step'

const step = (over: Partial<ToolStep> = {}): ToolStep =>
  ({ id: 'c1', tool: 'search_files', label: 'Searching files for x', state: 'done', note: '2 found', ...over })

const action = (over: Partial<ActionView> = {}): ActionView =>
  ({ id: 4, tool: 'create_task', summary: 'Add the task "Call Sam"', state: 'pending', fields: [{ label: 'Task', value: 'Call Sam' }], ...over })

describe('the view registry', () => {
  it('has no view for a tool that registered none, and one lazy component per tool', () => {
    const r = new ViewRegistry()
    expect(r.steps.for('search_files')).toBeNull()
    let loaded = 0
    r.steps.add('draw_figure', () => { loaded++; return Promise.resolve({ default: () => null }) })
    const v = r.steps.for('draw_figure')
    expect(v).not.toBeNull()
    expect(r.steps.for('draw_figure')).toBe(v)
    // Nothing is fetched until the view is drawn.
    expect(loaded).toBe(0)
    expect(r.proposals.for('draw_figure')).toBeNull()
  })

  it('refuses a second view for the same tool', () => {
    const r = new ViewRegistry()
    const load = () => Promise.resolve({ default: () => null })
    r.proposals.add('edit_file', load)
    expect(() => r.proposals.add('edit_file', load)).toThrow(/registered twice/)
    // The other kind is separate.
    expect(() => r.steps.add('edit_file', load)).not.toThrow()
  })

  it('loads a view when it is drawn', async () => {
    const r = new ViewRegistry()
    r.steps.add('draw_figure', () => Promise.resolve({ default: ({ step }: StepViewProps) => createElement('figure', null, String((step.view as { n: number }).n)) }))
    const View = r.steps.for('draw_figure')!
    const el = createElement(Suspense, { fallback: 'loading' }, createElement(View, { step: step({ tool: 'draw_figure', view: { n: 7 } }) }))
    // The first draw suspends while the module loads; once it has, the
    // view is drawn.
    expect(renderToString(el)).toContain('loading')
    await Promise.resolve()
    await new Promise((r) => setTimeout(r, 0))
    expect(renderToString(el)).toContain('<figure>7</figure>')
  })

  it('starts with no tool views at all', () => {
    for (const tool of ['search_files', 'list_folder', 'read_file', 'search_mail', 'read_mail', 'list_events', 'search_contacts', 'list_tasks', 'search_spaces', 'read_space_page']) {
      expect(views.steps.for(tool)).toBeNull()
    }
    for (const tool of ['create_file', 'summarise_folder', 'draft_mail', 'create_event', 'create_task']) {
      expect(views.proposals.for(tool)).toBeNull()
    }
  })
})

describe('the generic views', () => {
  it('draws a step as its line, a spinner while it runs', () => {
    const done = renderToStaticMarkup(createElement(Step, { step: step() }))
    expect(done).toContain('cp-step cp-step-done')
    expect(done).toContain('data-tool="search_files"')
    expect(done).toContain('Searching files for x')
    expect(done).toContain('2 found')
    expect(renderToStaticMarkup(createElement(Step, { step: step({ state: 'running', note: undefined }) }))).toContain('cp-spin')
  })

  it('draws a proposal with every field, and the buttons only while it waits and someone may decide', () => {
    const decide = () => {}
    const waiting = renderToStaticMarkup(createElement(Confirm, { a: action(), decide, busy: false }))
    expect(waiting).toContain('aria-label="Add the task &quot;Call Sam&quot;"')
    expect(waiting).toContain('<dt>Task</dt><dd>Call Sam</dd>')
    expect(waiting).toContain('Confirm')
    expect(waiting).toContain('Decline')
    expect(renderToStaticMarkup(createElement(Confirm, { a: action(), readOnly: true, decide, busy: false }))).not.toContain('Confirm</')
    const done = renderToStaticMarkup(createElement(Confirm, { a: action({ state: 'done', link: '/tasks/t/1/x.ics' }), decide, busy: false }))
    expect(done).toContain('>Done<')
    expect(done).not.toContain('Decline')
    expect(done).toContain('href="/tasks/t/1/x.ics"')
    const failed = renderToStaticMarkup(createElement(Confirm, { a: action({ state: 'failed', result: 'you cannot add tasks to that list' }), busy: false }))
    expect(failed).toContain('you cannot add tasks to that list')
  })
})

describe('the edit proposal', () => {
  it('draws the difference line by line under the generic fields', async () => {
    const { default: FileDiff } = await import('./FileDiff')
    const html = renderToStaticMarkup(createElement(FileDiff, { action: action({
      tool: 'edit_file', summary: 'Edit plan.md',
      fields: [{ label: 'File', value: '/plan.md' }, { label: 'Changes', value: '@@ -1,2 +1,2 @@\n same\n-old\n+new\n' }],
    }) }))
    expect(html).toContain('/plan.md')
    expect(html).toContain('<span class="cp-diff-del"><span class="cp-diff-sign">-</span>old')
    expect(html).toContain('<span class="cp-diff-add"><span class="cp-diff-sign">+</span>new')
    expect(html).toContain('class="cp-diff-hunk"')
    expect(views.proposals.for('edit_file')).not.toBeNull()
  })
})

describe('pictures the Copilot made', () => {
  it('fetches a figure in the version for the page and a made picture as it is, by key only', async () => {
    const { pictureSrc } = await import('./Picture')
    const fig = { key: 'k_1-x', kind: 'figure' as const, title: 'T', width: 800, height: 400, id: 3 }
    expect(pictureSrc(fig, false)).toBe('/api/v1/copilot/pictures/k_1-x')
    expect(pictureSrc(fig, true)).toBe('/api/v1/copilot/pictures/k_1-x?theme=dark')
    expect(pictureSrc({ ...fig, kind: 'generated' }, true)).toBe('/api/v1/copilot/pictures/k_1-x')
  })

  it('draws a drawing field as a picture, never inline and never as its text', async () => {
    const { default: Drawing } = await import('./Drawing')
    const svg = '<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>'
    const html = renderToStaticMarkup(createElement(Drawing, { svg, label: 'Drawing' }))
    expect(html).toContain('<img src="data:image/svg+xml;charset=utf-8,%3Csvg')
    expect(html).not.toContain('<circle')
    // On the card: the other fields as written, the drawing's text not
    // even while its picture loads.
    const card = renderToStaticMarkup(createElement(Confirm, { busy: false, a: action({ tool: 'create_file', summary: 'Create the file a.svg',
      fields: [{ label: 'Name', value: 'a.svg' }, { label: 'Drawing', value: svg, picture: true }] }) }))
    expect(card).toContain('a.svg')
    expect(card).toContain('cp-field-picture')
    expect(card).not.toContain('&lt;circle')
    expect(card).not.toContain('<circle')
  })
})
