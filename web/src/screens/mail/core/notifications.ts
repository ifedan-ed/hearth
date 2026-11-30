/**
 * Desktop notifications for new mail, as the mail screen controls them:
 * the switch, the permission and the "Turn on" bar. Showing them is the
 * shell's (shell/mailNotify.ts), because Hearth's event stream brings new
 * mail to every screen, not only this one.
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

/** Raise the bar when mail comes in and the browser was never asked. */
export function listenForOffer(): () => void {
  shell.onNotificationOffer(() => { notifications.offer = true })
  return () => shell.onNotificationOffer(null)
}

/** Whether notifications will actually be shown. */
export function active(): boolean {
  return notifications.supported && notifications.enabled && notifications.permission === 'granted'
}

/** Ask the browser (must run from a click). */
export async function askPermission(): Promise<void> {
  notifications.offer = false
  notifications.permission = await shell.askPermission()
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
