// Keyboard shortcuts, in the style most mail apps share. The list is also
// what the shortcuts dialog shows, so the two cannot drift apart.
import { useEffect } from 'react'
import { archive, canSnooze, markJunk, markRead, markUnread, snoozing, stepSelection, toggleFlag, trash } from './core/actions'
import { compose, composer, replyTo } from './core/composer'
import { splitRef, state } from './core/state'
import { closeThread, currentRole, threadEmails } from './core/store'

export const SHORTCUTS: { keys: string[], label: string }[] = [
  { keys: ['c'], label: 'New message' },
  { keys: ['/'], label: 'Search' },
  { keys: ['j'], label: 'Next conversation' },
  { keys: ['k'], label: 'Previous conversation' },
  { keys: ['r'], label: 'Reply' },
  { keys: ['a'], label: 'Reply all' },
  { keys: ['f'], label: 'Forward' },
  { keys: ['e'], label: 'Archive' },
  { keys: ['#'], label: 'Delete' },
  { keys: ['!'], label: 'Junk' },
  { keys: ['b'], label: 'Snooze' },
  { keys: ['s'], label: 'Star' },
  { keys: ['u'], label: 'Mark unread' },
  { keys: ['Shift', 'i'], label: 'Mark read' },
  { keys: ['Esc'], label: 'Close' },
  { keys: ['Ctrl', 'Enter'], label: 'Send' },
  { keys: ['?'], label: 'Shortcuts' },
]

function typing(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  return !!el && (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))
}

/** Listen for the shortcuts while the mail screen is open. */
export function useShortcuts(help: () => void) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || typing(e.target) || composer.open) return
      // Dialogs and menus handle their own keys: Escape closing a menu
      // closed the conversation behind it too.
      if (e.defaultPrevented || document.querySelector('dialog[open], .popover, [role=menu]')) return
      const thread = state.selectedThread
      const latest = thread ? threadEmails(thread).at(-1) : undefined
      const actions: Record<string, () => void> = {
        c: () => void compose(),
        j: () => void stepSelection(1),
        k: () => void stepSelection(-1),
        Escape: () => closeThread(),
        '?': help,
        ...(thread ? {
          e: () => void archive(thread),
          '#': () => void trash(thread),
          Delete: () => void trash(thread),
          '!': () => markJunk(thread),
          s: () => toggleFlag(thread),
          u: () => markUnread(thread),
          I: () => markRead(thread),
          b: () => { if (canSnooze(currentRole(), splitRef(thread).acct)) snoozing.thread = thread },
        } : {}),
        ...(latest ? {
          r: () => void replyTo('reply', latest),
          a: () => void replyTo('replyAll', latest),
          f: () => void replyTo('forward', latest),
        } : {}),
      }
      const action = actions[e.key]
      if (action) {
        e.preventDefault()
        action()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [help])
}
