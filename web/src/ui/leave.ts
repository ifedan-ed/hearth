// useLeaveGuard keeps an editor on an address of its own (a contact being
// written) from being left with changes not saved without a word, as
// Calendar's editor (Dialog's guard) is kept: Cancel, Back and a link
// beside it (a list, a navigation) ask first. While there are changes the
// editor holds a history entry (useBackCloses), so back lands on the
// editor itself and asks; No keeps everything typed.
//
// Leaving after Save goes through go(), which hands that entry back
// first: otherwise the next back would return to the editor the person
// just left. Cancel, and Discard, go back to where the person came from
// (lib/router.tsx, goBack), cancelTo when that was outside Hearth.
import { useEffect, useRef } from 'react'
import { goBack, navigate } from '../lib/router'
import { handheld, useBackCloses } from '../lib/viewport'
import { ask } from './ui'

// An editor that is also a viewer asks about its links itself (viewer);
// busy: a save is under way, and Back waits for it. back goes on with the
// browser's Back, once the page no longer asks about leaving itself.
type Viewer = { busy: boolean; back: () => void }

export function useLeaveGuard(dirty: boolean, cancelTo: string, question: string, viewer?: Viewer) {
  // Where to go once back has taken the entry away (go's second half).
  const target = useRef<string | null>(null)
  const held = useRef(false)
  held.current = dirty
  const go = (to: string) => {
    if (!held.current) return navigate(to, true)
    target.current = to
    history.back()
  }
  const cancel = async () => {
    if (!dirty || (await ask(question, 'Discard'))) goBack(cancelTo)
  }
  useBackCloses(dirty, () => {
    if (target.current !== null) {
      const to = target.current
      target.current = null
      // A viewer opening another screen leaves its own page on the
      // stack. Wait until Back has consumed the guard and the dialogs
      // above it. Otherwise a phone's Forward lands on a closed dialog.
      if (viewer) queueMicrotask(() => navigate(to))
      else navigate(to, true)
      return true
    }
    // A desktop dialog has no history entry of its own. Never replace
    // its question with another while a save or a decision is pending.
    if (viewer?.busy || (!handheld() && document.querySelector('dialog[open]'))) return false
    void ask(question, 'Discard').then((yes) => {
      if (yes) viewer ? viewer.back() : goBack(cancelTo, true)
    })
    return false
  }, true)
  useLinksAsk(dirty && !viewer, (to) => void ask(question, 'Discard').then((yes) => { if (yes) go(to) }))
  return { go, cancel }
}

// What asks about links now, for a button beside an editor (leaveTo).
let asks: ((to: string, press: () => void) => void) | null = null

/** leaveTo opens another screen from a button beside an editor, as a link
 * there would: it asks first while something typed is not saved. */
export const leaveTo = (to: string) => asks ? asks(to, () => navigate(to)) : navigate(to)

/** useLinksAsk is for an editor with links beside it (a navigation, a
 * tree): while dirty, a link of Hearth pressed anywhere is
 * leaveTo's to ask about, with its address and press, which follows it as
 * pressed. */
export function useLinksAsk(dirty: boolean, leaveTo: (to: string, press: () => void) => void) {
  const asking = useRef(leaveTo)
  asking.current = leaveTo
  useEffect(() => {
    if (!dirty) return
    let agreed = false
    const press = (e: MouseEvent) => {
      const a = (e.target as Element).closest('a')
      if (agreed || !a || a.target || a.hasAttribute('download') || a.origin !== location.origin || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
      e.preventDefault()
      e.stopPropagation()
      asking.current(a.pathname + a.search + a.hash, () => {
        agreed = true
        a.click()
        agreed = false
      })
    }
    asks = (to, press) => asking.current(to, press)
    document.addEventListener('click', press, true)
    return () => {
      asks = null
      document.removeEventListener('click', press, true)
    }
  }, [dirty])
}

/** closePanel closes what is open beside its list at an address of its own
 * (a task, a card): to the list, on a computer; on a phone, where it covers
 * the list as a page does, its close is Back. */
export const closePanel = (list: string) => handheld() ? goBack(list) : navigate(list, true)
