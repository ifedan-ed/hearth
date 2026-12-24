// useLeaveGuard keeps an editor on an address of its own (a contact being
// written) from being left with changes not saved without a word, as
// Calendar's editor (Dialog's guard) is kept: Cancel asks first, and on a
// touch screen the back gesture does too. While there are changes the
// editor holds a history entry (useBackCloses), so back lands on the
// editor itself and asks; No keeps everything typed.
//
// Leaving after Save goes through go(), which hands that entry back
// first: otherwise the next back would return to the editor the person
// just left. Cancel, and Discard, go back to where the person came from
// (lib/router.tsx, goBack), cancelTo when that was outside Hearth.
import { useRef } from 'react'
import { goBack, navigate } from '../lib/router'
import { handheld, useBackCloses } from '../lib/viewport'
import { ask } from './ui'

// An editor that is also a viewer guards a computer's Back too (viewer);
// busy: a save is under way, and Back waits for it. back goes on with the
// browser's Back, once the page no longer asks about leaving itself.
type Viewer = { busy: boolean; back: () => void }

export function useLeaveGuard(dirty: boolean, cancelTo: string, question: string, viewer?: Viewer) {
  // Where to go once back has taken the entry away (go's second half).
  const target = useRef<string | null>(null)
  const held = useRef(false)
  held.current = dirty && (!!viewer || handheld())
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
    if (viewer && (viewer.busy || document.querySelector('dialog[open]'))) return false
    void ask(question, 'Discard').then((yes) => {
      if (yes) viewer ? viewer.back() : goBack(cancelTo, true)
    })
    return false
  }, !!viewer)
  return { go, cancel }
}

/** closePanel closes what is open beside its list at an address of its own
 * (a task, a card): to the list, on a computer; on a phone, where it covers
 * the list as a page does, its close is Back. */
export const closePanel = (list: string) => handheld() ? goBack(list) : navigate(list, true)
