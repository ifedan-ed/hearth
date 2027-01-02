// The editor can hold a few seconds of local changes. Ask it to send
// those before the host removes its frame. A reply is for one visit to
// one document. The Office server still writes to Files on last close.
// When the editor does not confirm (no answer in time, a refusal, or no
// frame to ask), the navigation is held and the person chooses: Keep
// editing, or Leave without saving (leave), which goes where they were
// going. Nothing is dropped without that choice while the editor is
// there; with its frame gone there is nothing left to save, and the
// navigation goes ahead.
import { beforeRoute } from '../../lib/router'

declare global {
  interface Window {
    // Embedded clients own their Back button and do the navigation.
    // go: what to do then, kept for Leave without saving.
    hearthOfficeClose?: (go?: () => void) => Promise<boolean>
  }
}

export type ExitState = 'waiting' | 'failed' | null
let serial = 0

const nothing = () => Promise.resolve(true)
/** sendChanges has the open editor send its last changes to the Office
 * server, and stays (Send in the bar, saveOpen.ts): false when it did not
 * confirm, which the caller says. */
export let sendChanges = nothing

export function officeExit(frame: () => HTMLIFrameElement | null, origin: string, notice: (state: ExitState) => void) {
  let supported = false
  let pending: { id: number; pop: boolean; finish: (ok: boolean, warn?: boolean) => void } | undefined
  let stopped = false
  // The navigation held by a failed confirmation, for leave().
  let refused: (() => void) | undefined
  const address = location.href
  const previous = history.state

  // quiet: the person is not leaving, so there is no choice to offer.
  const check = (pop = false, quiet = false) => {
    if (pending || stopped) return Promise.resolve(false)
    if (!supported) return Promise.resolve(true)
    const target = frame()
    // No editor left to hold changes or answer: nothing to wait for.
    if (!target?.contentWindow) return Promise.resolve(true)
    const id = ++serial
    return new Promise<boolean>((resolve) => {
      // Blur commits an active text input. A second edit must not land
      // between the last check and the reply, including in a kept frame.
      target.inert = true
      const show = setTimeout(() => { if (!quiet) notice('waiting') }, 250)
      const timeout = setTimeout(() => finish(false, true), 13500)
      const finish = (ok: boolean, warn = false) => {
        clearTimeout(timeout)
        clearTimeout(show)
        target.inert = false
        pending = undefined
        if (!stopped) notice(warn && !quiet ? 'failed' : null)
        resolve(ok)
      }
      pending = { id, pop, finish }
      try {
        target.contentWindow!.postMessage(JSON.stringify({
          MessageId: 'Hearth_PrepareClose', Values: { Request: id }, SendTime: Date.now(),
        }), origin)
      } catch {
        finish(false, true)
      }
    })
  }

  const close = async (go?: () => void) => {
    const ok = await check()
    if (!ok && go) refused = go
    return ok
  }
  const send = () => check(false, true)
  const stop = () => {
    stopped = true
    if (sendChanges === send) sendChanges = nothing
    pending?.finish(false)
    if (window.hearthOfficeClose === close) {
      delete window.hearthOfficeClose
      if (supported) beforeRoute()
    }
  }

  window.hearthOfficeClose = close
  sendChanges = send
  return {
    enable() {
      if (supported) return
      supported = true
      beforeRoute((go, pop) => {
        // Closing a menu can consume a history entry at the same address.
        if (pop && location.href === address) { go(); return }
        if (pending) {
          // Back already changed the address. A native or in-page close
          // owns the pending save and will not commit this pop.
          if (pop && !pending.pop) history.pushState(previous, '', address)
          return
        }
        void check(pop).then((ok) => {
          if (stopped) return
          if (ok) { go(); return }
          // Leaving after Back goes back again from the editor's entry
          // put back below, unguarded by then.
          refused = pop ? () => history.back() : go
          // Back has already changed the address. Restore it on failure
          // while keeping the open document and all edits in place.
          if (location.href !== address) history.pushState(previous, '', address)
        })
      })
    },
    reply(request: unknown, ready: unknown) {
      if (pending && pending.id === request) pending.finish(ready === true, ready !== true)
    },
    cancel() {
      refused = undefined
      if (pending) pending.finish(false)
      else notice(null)
    },
    // The person's choice after a failed confirmation: stop guarding and
    // go where the held navigation was going (Back's address included).
    leave() {
      const go = refused
      refused = undefined
      notice(null)
      stop()
      go?.()
    },
    stop,
  }
}
