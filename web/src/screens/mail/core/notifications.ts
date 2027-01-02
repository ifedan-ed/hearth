/**
 * This browser's notifications, as the mail screen controls them: the
 * switch, the permission and the "Turn on" bar (shell/mailNotify.ts keeps
 * them; the service worker shows what Hearth sends, public/sw.js). While
 * the mail screen is open it answers the worker's question whether new
 * mail is in the mailbox on screen, which then shows it in the list alone.
 */
import * as shell from '../../../shell/mailNotify'
import { observable } from './reactive'

export const notifications = observable({
  supported: shell.supported,
  permission: shell.permission(),
  /** The switch in Settings (on unless turned off). */
  enabled: shell.enabled(),
  /** The "Turn on" bar above the list. */
  offer: false,
})

/** Raise the bar when mail comes in and the browser was never asked; answer the worker while open. */
export function listenForOffer(): () => void {
  shell.onNotificationOffer(() => { notifications.offer = true })
  const sw = shell.supported ? navigator.serviceWorker : null
  sw?.addEventListener('message', answerInView)
  return () => {
    shell.onNotificationOffer(null)
    sw?.removeEventListener('message', answerInView)
  }
}

// answerInView says whether the mailbox new mail arrived in is the one on
// screen (the worker asks only a tab in front).
function answerInView(e: MessageEvent<{ type?: string; account?: number; mailbox?: string }>) {
  if (e.data?.type !== 'hearth-mail-in-view') return
  const v = shell.mailInView()
  e.ports[0]?.postMessage(!!v && v.account === String(e.data.account) && v.mailbox === e.data.mailbox)
}

/** Whether notifications will actually be shown. */
export function active(): boolean {
  return notifications.supported && notifications.enabled && notifications.permission === 'granted'
}

/** Ask the browser and subscribe this browser (must run from a click). */
export async function askPermission(): Promise<void> {
  notifications.offer = false
  shell.markAsked()
  if (shell.supported) await import('../../../shell/webPush').then((m) => m.subscribe()).catch(() => {})
  notifications.permission = shell.permission()
}

export async function setEnabled(on: boolean) {
  notifications.enabled = on
  shell.setEnabled(on)
  if (on && notifications.permission === 'default') await askPermission()
  if (!on) notifications.offer = false
}

export function dismissOffer() {
  shell.markAsked()
  notifications.offer = false
}
