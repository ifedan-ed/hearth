// The tool views' registry: how a Copilot tool's step and its proposal
// are drawn in the chat. A tool with a look of its own (a figure, a list
// of papers, a difference to confirm) registers a view under its name;
// every other tool is drawn by the generic pieces (Step.tsx: the step
// line; Confirm.tsx: the proposal's fields). Views load when a chat
// first shows their tool, never with the panel, so a new tool costs the
// panel's first load nothing.
//
// Two kinds of view, deliberately different in power:
//   - a step view draws a finished read's result from the data the tool
//     sent (ToolStep.view), under the generic step line (Step.tsx); while
//     the tool runs, or when it sent no data, the line alone. A view
//     imports nothing of Step.tsx or Confirm.tsx: that would split the
//     chat's own code into a chunk the panel then fetches when it opens;
//   - a proposal view draws only the body of the confirmation card (what
//     will be done). The card itself (its summary, its state, Confirm and
//     Decline) is the same for every action, so no view can change how a
//     person confirms.
import { lazy, type ComponentType, type LazyExoticComponent } from 'react'
import type { ActionView, ToolStep } from '../capi'

export type StepViewProps = { step: ToolStep }
export type ProposalViewProps = { action: ActionView }

/** Loader imports a view's module: `() => import('./Figure')`. */
export type Loader<P> = () => Promise<{ default: ComponentType<P> }>

/** Views are one kind of view, by tool name. */
export class Views<P> {
  private loaders = new Map<string, Loader<P>>()
  // Each view is made lazy once, so React keeps one component per tool
  // and its code is fetched once.
  private made = new Map<string, LazyExoticComponent<ComponentType<P>>>()

  constructor(private readonly kind: string) {}

  /** add registers a tool's view. One per tool: a second is a mistake, never an override. */
  add(tool: string, load: Loader<P>): this {
    if (this.loaders.has(tool)) throw new Error(`a ${this.kind} view for ${tool} is registered twice`)
    this.loaders.set(tool, load)
    return this
  }

  /** has says whether a tool has a view of its own. */
  has(tool: string): boolean {
    return this.loaders.has(tool)
  }

  /** for is a tool's view, or null when the generic one draws it. */
  for(tool: string): LazyExoticComponent<ComponentType<P>> | null {
    const have = this.made.get(tool)
    if (have) return have
    const load = this.loaders.get(tool)
    if (!load) return null
    const v = lazy(load)
    this.made.set(tool, v)
    return v
  }
}

/** ViewRegistry holds both kinds (the app has one: views/index.ts). */
export class ViewRegistry {
  readonly steps = new Views<StepViewProps>('step')
  readonly proposals = new Views<ProposalViewProps>('proposal')
}
