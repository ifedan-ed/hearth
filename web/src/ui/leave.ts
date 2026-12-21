// useLeaveGuard keeps an editor on an address of its own (a contact being
// written) from being left with changes not saved without a word, as
// Calendar's editor (Dialog's guard) is kept: Cancel asks first, and on a
// touch screen the back gesture does too. While there are changes the
// editor holds a history entry (useBackCloses), so back lands on the
// editor itself and asks; No keeps everything typed.
//
// Leaving (after Save, or Discard) goes through go(), which hands that
// entry back first: otherwise the next back would return to the editor
// the person just left.
import { useRef } from 'react'
import { navigate } from '../lib/router'
import { handheld, useBackCloses } from '../lib/viewport'
import { ask } from './ui'

// An editor that is also a viewer can opt into guarding desktop Back
// and returning through actual history after confirmation. Its own
// Back button still returns to cancelTo.
type HistoryGuard = { busy: boolean; back: () => void }

export function useLeaveGuard(dirty: boolean, cancelTo: string, question: string, browser?: HistoryGuard) {
  // Where to go once back has taken the entry away (go's second half).
  const target = useRef<string | null>(null)
  const held = useRef(false)
  held.current = dirty && (!!browser || handheld())
  const go = (to: string) => {
    if (!held.current) return navigate(to, true)
    target.current = to
    history.back()
  }
  useBackCloses(dirty, () => {
    if (target.current !== null) {
      const to = target.current
      target.current = null
      // An editor opening another screen leaves its own page on the
      // stack. Wait until Back has consumed the guard and the dialogs
      // above it. Otherwise a phone's Forward lands on a closed dialog.
      if (browser && to !== cancelTo) queueMicrotask(() => navigate(to))
      else navigate(to, true, !!browser)
      return true
    }
    // A desktop dialog has no history entry of its own. Never replace
    // its question with another while a save or a decision is pending.
    if (browser && (browser.busy || document.querySelector('dialog[open]'))) return false
    void ask(question, 'Discard').then((yes) => {
      if (yes) browser ? browser.back() : go(cancelTo)
    })
    return false
  }, !!browser)
  const cancel = async () => {
    if (!dirty || (await ask(question, 'Discard'))) go(cancelTo)
  }
  return { go, cancel }
}
