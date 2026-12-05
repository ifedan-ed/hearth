/**
 * The mail screen's toast notices. Hearth's own toasts carry text only;
 * mail's carry one action (Undo) and an error tone.
 */
import { observable } from './reactive'

export interface Toast {
  id: number
  kind: 'error' | 'success' | 'info'
  text: string
  action?: { label: string, run: () => void }
}

export const toasts = observable<Toast[]>([])
let next = 0

function push(kind: Toast['kind'], text: string, ms: number, action?: Toast['action']): number {
  const id = ++next
  toasts.push({ id, kind, text, action })
  setTimeout(() => dismiss(id), ms)
  return id
}

export function dismiss(id: number) {
  const i = toasts.findIndex((t) => t.id === id)
  if (i !== -1) toasts.splice(i, 1)
}

export const showError = (text: string) => push('error', text, 7000)
export const showSuccess = (text: string) => push('success', text, 2500)
/** A plain notice: something happened that is nobody's mistake (a group mailbox went). */
export const showNotice = (text: string) => push('info', text, 6000)
/** A notice with one action, e.g. "Sending" with Undo. Returns its id. */
export const showAction = (text: string, label: string, run: () => void, ms: number) => push('info', text, ms, { label, run })
