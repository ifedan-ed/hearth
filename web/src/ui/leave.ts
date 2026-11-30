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

export function useLeaveGuard(dirty: boolean, cancelTo: string, question: string) {
  // Where to go once back has taken the entry away (go's second half).
  const target = useRef<string | null>(null)
  const held = useRef(false)
  held.current = dirty && handheld()
  const go = (to: string) => {
    if (!held.current) return navigate(to, true)
    target.current = to
    history.back()
  }
  useBackCloses(dirty, () => {
    if (target.current !== null) {
      navigate(target.current, true)
      target.current = null
      return true
    }
    void ask(question, 'Discard').then((yes) => { if (yes) go(cancelTo) })
    return false
  })
  const cancel = async () => {
    if (!dirty || (await ask(question, 'Discard'))) go(cancelTo)
  }
  return { go, cancel }
}
