// What is folded under an answer, remembered in this browser: whether an
// answer's sources list ("s:<answer>") and its activity ("a:<run>": the
// thoughts and tool steps above it; "h:<run>" while steps are hidden)
// are open, as the person last left
// them, and how their chats show the activity (Settings, Copilot, "Show
// steps": the server's choice, kept here too so a chat opened before
// the settings have come draws it right at once).
//
// One choice per answer, never forced on the others; a private window, or
// storage refused, keeps a choice for as long as the page lasts. The
// store is one object in localStorage, newest choices last, at most KEEP
// of them, read once per page.
import { useSyncExternalStore } from 'react'
import { peekModels } from './models'

/** Steps is how the activity above an answer is shown (user_copilot.steps). */
export type Steps = 'collapsed' | 'expanded' | 'hidden'

const KEY = 'hearth.copilot.folds'
const KEEP = 300
// STEPS is the key the settings page writes too (Settings.tsx: that page
// shares no code with the chat, so it names the key itself), and EVENT
// what it fires on the window after saving, for a chat open beside it.
// The server's choice otherwise comes with the person's settings, read
// with the models (models.ts) whenever a composer is shown: this module
// takes it from that read and never asks itself, so a shared chat's page
// makes no request for it.
export const STEPS = 'hearth.copilot.steps'
export const EVENT = 'hearth-copilot-steps'

let folds: Map<string, boolean> | null = null
let steps: Steps | null = null
let asked = false
const listeners = new Set<() => void>()
const tell = () => listeners.forEach((f) => f())

function read<T>(f: () => T, none: T): T {
  try {
    return f()
  } catch {
    return none
  }
}

function load(): Map<string, boolean> {
  folds ??= read(() => new Map(Object.entries(JSON.parse(localStorage.getItem(KEY) ?? '{}') as Record<string, boolean>)), new Map())
  return folds
}

function subscribe(f: () => void) {
  listeners.add(f)
  return () => { listeners.delete(f) }
}

/**
 * useFold is one fold's state: the person's choice for it, or open when
 * none was made; and the setter, which remembers the choice.
 */
export function useFold(id: string, open: boolean): [boolean, (to: boolean) => void] {
  const kept = useSyncExternalStore(subscribe, () => load().get(id))
  const set = (to: boolean) => {
    const m = load()
    m.delete(id)
    m.set(id, to)
    while (m.size > KEEP) m.delete(m.keys().next().value!)
    read(() => localStorage.setItem(KEY, JSON.stringify(Object.fromEntries(m))), undefined)
    tell()
  }
  return [kept ?? open, set]
}

const choices: Steps[] = ['collapsed', 'expanded', 'hidden']
const stepsNow = (): Steps => {
  if (!asked) {
    const m = peekModels()
    if (m) {
      asked = true
      m.then((x) => learnSteps(x.steps), () => { asked = false })
    }
  }
  if (steps) return steps
  const kept = read(() => localStorage.getItem(STEPS), null) as Steps | null
  steps = kept && choices.includes(kept) ? kept : 'collapsed'
  return steps
}

// learnSteps takes the server's choice (the person's settings, models.ts).
function learnSteps(v: Steps | undefined) {
  if (!v || v === stepsNow()) return
  steps = v
  read(() => localStorage.setItem(STEPS, v), undefined)
  tell()
}

// The settings page saved a new choice (it wrote STEPS first).
if (typeof window !== 'undefined') addEventListener(EVENT, () => { steps = null; tell() })

/** useSteps is how the person's chats show the activity. */
export function useSteps(): Steps {
  return useSyncExternalStore(subscribe, stepsNow)
}
