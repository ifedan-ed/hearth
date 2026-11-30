// The models a question can go to: the server's list (GET
// /copilot/models: the chat models LiteLLM offers, and which see
// pictures), never one written here, and the person's own model
// (Settings, Copilot), the default. Models used lately come first in the
// picker (ModelMenu.tsx), remembered in this browser only: a convenience,
// nothing depends on it.
import { lazy, useEffect, useState } from 'react'
import { capi, type ModelInfo, type Settings } from './capi'

/** Models is the list, the person's own model and how their chats show steps (fold.ts reads it). */
export type Models = { info: ModelInfo[]; mine: string; steps: Settings['steps'] }

let cached: Promise<Models> | null = null

/** loadModels fetches the list once per page (the panel and the screen share it). */
export function loadModels(): Promise<Models> {
  cached ??= Promise.all([capi.models(), capi.settings()]).then(([m, s]) => ({
    info: m.info,
    mine: s.model === 'instance' ? s.defaultModel : s.model,
    steps: s.steps,
  }))
  cached.catch(() => { cached = null })
  return cached
}

/** peekModels is the fetch if one was started (fold.ts: never a fetch of its own). */
export const peekModels = () => cached

/** useModels is the list once fetched (null before; it is fetched when the composer first shows). */
export function useModels(): Models | null {
  const [m, setM] = useState<Models | null>(null)
  useEffect(() => {
    let on = true
    loadModels().then((x) => { if (on) setM(x) }, () => {})
    return () => { on = false }
  }, [])
  return m
}

const recentKey = 'hearth.copilot.recent'

export function recent(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(recentKey) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string').slice(0, 5) : []
  } catch {
    return []
  }
}

/** used remembers a model as used lately. */
export function used(model: string) {
  try {
    localStorage.setItem(recentKey, JSON.stringify([model, ...recent().filter((x) => x !== model)].slice(0, 5)))
  } catch {
    // Storage blocked: the list keeps its plain order.
  }
}

/** sees says whether a model sees pictures (unknown: no). */
export function sees(m: Models | null, name: string): boolean {
  return !!m?.info.find((x) => x.name === name)?.vision
}

/** ModelMenu is the picker, loaded when first opened (draw it in a Suspense). */
export const ModelMenu = lazy(() => import('./ModelMenu'))
