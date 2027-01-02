// An interviewer's score sheet on its way to the server. It is kept here and
// not in the component: the sheet closes with the call, and what was just
// typed is still sent then, and sent again until it arrives.
import { api, ApiError, type Schemas } from '../../api/client'

export type SheetView = Schemas['InterviewSheet']
export type Draft = Schemas['InterviewSheetChange']

// PAUSE: how long after the last change it is saved; AGAIN: how long after a
// save that did not reach the server it is tried again.
const PAUSE = 600
const AGAIN = 3000

export type State = 'saved' | 'saving' | 'failed'

export class Keeper {
  private draft: Draft | null = null
  private sending: Draft | null = null
  private timer: ReturnType<typeof setTimeout> | undefined
  private busy: Promise<void> | null = null
  // told hears each answer and state while the sheet is on the screen.
  told: ((state: State, view?: SheetView, error?: unknown) => void) | null = null
  // keepalive: a sheet closed and the page left at once still arrives.
  constructor(readonly url: string, private readonly send = (d: Draft) => api<SheetView>('PUT', url, d, { keepalive: true })) {}

  // waiting is what was filled in and has not reached the server yet: newer
  // than the sheet the server answers with.
  get waiting(): Draft | null {
    return this.draft ?? this.sending
  }

  put(d: Draft, wait = PAUSE) {
    // A Done still waiting is not lost to what is typed after it.
    this.draft = { ...d, done: d.done || !!this.draft?.done }
    this.told?.('saving')
    clearTimeout(this.timer)
    this.timer = setTimeout(() => void this.flush(), wait)
  }

  // flush sends what waits, one save after another.
  flush(): Promise<void> {
    clearTimeout(this.timer)
    this.busy ??= this.run().finally(() => { this.busy = null })
    return this.busy
  }

  private async run() {
    while (this.draft) {
      const d = this.draft
      this.draft = null
      this.sending = d
      try {
        const view = await this.send(d)
        this.sending = null
        this.told?.(this.draft ? 'saving' : 'saved', view)
      } catch (e) {
        this.sending = null
        // Refused (scoring closed, taken off the day): it will not be taken
        // later either. Anything else is tried again.
        const refused = e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 429
        if (!refused) {
          const later: Draft | null = this.draft
          this.draft = later ? { ...later as Draft, done: (later as Draft).done || d.done } : d
        }
        this.told?.('failed', undefined, e)
        if (refused) return
        clearTimeout(this.timer)
        this.timer = setTimeout(() => void this.flush(), AGAIN)
        return
      }
    }
  }
}

const keepers = new Map<string, Keeper>()

// keeperOf is the one keeper of a sheet, so a sheet opened again finds what
// was still on its way.
export function keeperOf(url: string): Keeper {
  let k = keepers.get(url)
  if (!k) keepers.set(url, k = new Keeper(url))
  return k
}
