// The editor can hold a few seconds of local changes. Ask it to send
// those before the host removes its frame. A reply is for one visit to
// one document. The Office server still writes to Files on last close.
import { beforeRoute } from '../../lib/router'

declare global {
  interface Window {
    // Embedded clients own their Back button and do the navigation.
    hearthOfficeClose?: () => Promise<boolean>
  }
}

export type ExitState = 'waiting' | 'failed' | null
let serial = 0

export function officeExit(frame: () => HTMLIFrameElement | null, origin: string, notice: (state: ExitState) => void) {
  let supported = false
  let pending: { id: number; pop: boolean; finish: (ok: boolean, warn?: boolean) => void } | undefined
  let stopped = false
  const address = location.href
  const previous = history.state

  const check = (pop = false) => {
    if (pending || stopped) return Promise.resolve(false)
    if (!supported) return Promise.resolve(true)
    const target = frame()
    if (!target?.contentWindow) {
      notice('failed')
      return Promise.resolve(false)
    }
    const id = ++serial
    return new Promise<boolean>((resolve) => {
      // Blur commits an active text input. A second edit must not land
      // between the last check and the reply, including in a kept frame.
      target.inert = true
      const show = setTimeout(() => notice('waiting'), 250)
      const timeout = setTimeout(() => finish(false, true), 13500)
      const finish = (ok: boolean, warn = false) => {
        clearTimeout(timeout)
        clearTimeout(show)
        target.inert = false
        pending = undefined
        if (!stopped) notice(warn ? 'failed' : null)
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

  window.hearthOfficeClose = check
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
          if (ok) go()
          // Back has already changed the address. Restore it on failure
          // while keeping the open document and all edits in place.
          else if (location.href !== address) history.pushState(previous, '', address)
        })
      })
    },
    reply(request: unknown, ready: unknown) {
      if (pending && pending.id === request) pending.finish(ready === true, ready !== true)
    },
    cancel() {
      if (pending) pending.finish(false)
      else notice(null)
    },
    stop() {
      stopped = true
      pending?.finish(false)
      if (window.hearthOfficeClose === check) {
        delete window.hearthOfficeClose
        if (supported) beforeRoute()
      }
    },
  }
}
