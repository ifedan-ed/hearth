// What Hearth Office's add-ins ask this page for: References (searches,
// PubMed, formatting citations), the AI Tools (quick actions, the chat
// beside the document, the model list), Spelling and grammar (Hearth's
// own LanguageTool) and Speech input (Dictate, recorded and recognised
// here). The editor runs in a frame on the engine's own origin, and its
// add-ins in frames inside it; they cannot use Hearth's session, and
// should not. They post requests to this page (the window at the top)
// instead, and this page does the work with the person's own session
// through the ordinary API, so every access rule is the API's, in its one
// place, and the add-ins hold no token.
//
// A request is accepted only from the engine's origin and from a frame
// inside the editor's own frame; anything else is ignored. Answers go back
// to the asking frame, to the engine's origin only. Each add-in has its
// channel (the message's "hearth" field) and its handler module, loaded
// the first time that add-in asks: opening a document loads none of them.
//
// The messages (the add-ins' side: hearth-office-plugins,
// content/hearth-shared/bridge.js):
//   in    { hearth, id, op, args }            a request
//         { hearth, id, op: 'cancel' }        stop request id
//   out   { hearth, id, part }                a piece of a streamed answer
//         { hearth, id, ok, result, error }   the end of request id
import { ApiError } from '../../api/client'
import type { Handler } from './addins/handler'

/** The channels and the module answering each, loaded on first use. */
const handlers: Record<string, () => Promise<{ handle: Handler }>> = {
  references: () => import('./addins/references'),
  assistant: () => import('./addins/assistant'),
  proofing: () => import('./addins/proofing'),
  speech: () => import('./addins/speech'),
}

type Request = { hearth: string; id: number; op: string; args?: Record<string, unknown> }

/** inside says whether w is the frame's window or one of its descendants. */
function inside(w: MessageEventSource | null, frame: Window): boolean {
  let x = w as Window | null
  for (let depth = 0; x && depth < 8; depth++) {
    if (x === frame) return true
    if (x === x.parent) return false
    x = x.parent
  }
  return false
}

/** listen answers the add-ins of the editor in frame, open on file (its
 * id in Files); it returns the way to stop (which also stops every
 * request still running). */
export function listen(frame: () => Window | null | undefined, engineOrigin: string, file: number): () => void {
  // The requests running, by asking frame and id, so a cancel reaches its
  // own request only.
  const running = new Map<MessageEventSource, Map<string, AbortController>>()
  const onMessage = (e: MessageEvent) => {
    const m = e.data as Request
    const f = frame()
    if (!f || e.origin !== engineOrigin || !m || typeof m.hearth !== 'string' || !Object.hasOwn(handlers, m.hearth) ||
      typeof m.id !== 'number' || typeof m.op !== 'string' || !inside(e.source, f)) return
    const source = e.source as Window
    const key = m.hearth + ':' + m.id
    let mine = running.get(source)
    if (!mine) running.set(source, (mine = new Map()))
    if (m.op === 'cancel') {
      mine.get(key)?.abort()
      return
    }
    const post = (msg: Record<string, unknown>) => source.postMessage({ hearth: m.hearth, id: m.id, ...msg }, engineOrigin)
    const ctl = new AbortController()
    mine.set(key, ctl)
    const io = { part: (p: unknown) => { if (!ctl.signal.aborted) post({ part: p }) }, signal: ctl.signal, file }
    handlers[m.hearth]()
      .then((h) => h.handle(m.op, m.args ?? {}, io))
      .then(
        (r) => { if (!ctl.signal.aborted) post({ ok: true, result: r, error: undefined }) },
        (err: unknown) => {
          if (!ctl.signal.aborted) post({ ok: false, result: undefined, error: err instanceof ApiError || err instanceof Error ? err.message : 'Hearth could not do this.' })
        },
      )
      .finally(() => mine.delete(key))
  }
  addEventListener('message', onMessage)
  return () => {
    removeEventListener('message', onMessage)
    for (const m of running.values()) for (const c of m.values()) c.abort()
    running.clear()
  }
}
