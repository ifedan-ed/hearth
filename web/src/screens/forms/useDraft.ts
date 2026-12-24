// The form being edited and its saving (the Questions tab): a moment
// after typing stops, and on leaving the tab, the page or the app. What
// could not be sent is kept and sent again when the server can be
// reached; someone else's change is laid together with one's own
// (merge.ts) instead of either being lost.
import { useCallback, useEffect, useRef, useState, type RefObject } from 'react'
import { ApiError } from '../../api/client'
import { toast } from '../../ui/ui'
import { fapi, type Form } from './fapi'
import { draftOf, forSave, withColumns, type Draft } from './draft'
import type { SaveStatus } from './Forms'

// The pause after the last change before it is saved, and before a save
// that did not reach the server is tried again.
const savePause = 800
const retryPause = 5000

// Changes not on the server yet, by form, over the form they were made
// on: another tab or screen opened meanwhile does not lose them.
type Left = { draft: Draft; base: Draft; version: number }
const left = new Map<number, Left>()

// noConnection is a save that got no answer, in words.
export const noConnection = new ApiError(0, 'offline', 'No connection. Your changes are kept on this page and saved when it is back.')
const refused = new ApiError(403, 'no_longer', 'You can no longer edit this form. What you typed since is not saved.')
/** Whether an error may pass by itself: no answer, or the server unwell. */
export const passing = (e: unknown) => !(e instanceof ApiError) || e.status === 0 || e.status >= 500

export function useDraft(form: Form, onSaved: (f: Form) => void, onStatus: (s: SaveStatus) => void, flusher: RefObject<() => Promise<unknown>>) {
  const id = form.id
  const [draft, setDraft] = useState<Draft>(() => left.get(id)?.draft ?? draftOf(form))
  const [error, setError] = useState<unknown>(null)
  // Outside React's state, so a save that ends reads the latest: the
  // draft, what waits to be saved, and the form it was made on.
  const latest = useRef(draft)
  const pending = useRef<Draft | null>(left.get(id)?.draft ?? null)
  const base = useRef<{ draft: Draft; version: number }>(left.has(id) ? { draft: left.get(id)!.base, version: left.get(id)!.version } : { draft: draftOf(form), version: form.version })
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const running = useRef<Promise<void> | null>(null)
  const gone = useRef(false)

  const put = useCallback((d: Draft) => {
    latest.current = d
    setDraft(d)
  }, [])
  const later = useCallback((ms: number, run: () => void) => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(run, ms)
  }, [])

  const save = useCallback(async (leaving = false): Promise<void> => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
    if (running.current) {
      await running.current
      return save(leaving)
    }
    const d = pending.current
    // After the tab is left, the one open now looks after what is left.
    if (!d || (gone.current && left.get(id)?.draft !== d)) return
    pending.current = null
    onStatus('saving')
    const run = (async () => {
      const sent = forSave(d)
      try {
        const f = await fapi.save(id, { version: base.current.version, title: sent.title, description: sent.description, body: sent.body }, leaving)
        base.current = { draft: sent, version: f.version }
        onSaved(f)
        // The server keeps the columns each question writes: taken back
        // into the draft and into what waits.
        const cols = (x: Draft) => ({ ...x, body: withColumns(x.body, f.body) })
        const waits = pending.current !== null
        put(cols(latest.current))
        if (waits) pending.current = latest.current
      } catch (e) {
        if (!(e instanceof ApiError && e.code === 'form_changed')) throw e
        const [f, { alike, merge }] = await Promise.all([fapi.get(id), import('./parts')])
        const theirs = draftOf(f)
        const mine = latest.current
        put(merge(base.current.draft, mine, theirs))
        base.current = { draft: theirs, version: f.version }
        pending.current = latest.current
        onSaved(f)
        if (!alike(mine, latest.current)) toast('Someone else changed this form too. Their changes were added.')
      }
      setError(null)
    })()
    running.current = run
    let failed: unknown = null
    try {
      await run
    } catch (e) {
      failed = e
      pending.current ??= d
    }
    running.current = null
    if (pending.current) left.set(id, { draft: pending.current, base: base.current.draft, version: base.current.version })
    else left.delete(id)
    if (failed) {
      const lost = failed instanceof ApiError && (failed.status === 403 || failed.status === 404)
      setError(passing(failed) ? noConnection : lost ? refused : failed)
      onStatus('failed')
      if (passing(failed)) later(retryPause, () => void save())
      return
    }
    onStatus(pending.current ? 'saving' : 'saved')
    if (pending.current && !timer.current) return save(leaving)
  }, [id, later, onSaved, onStatus, put])

  // change takes an edit of the draft and saves it after a pause.
  const change = useCallback((next: Draft) => {
    put(next)
    pending.current = next
    left.set(id, { draft: next, base: base.current.draft, version: base.current.version })
    onStatus('saving')
    later(savePause, () => void save())
  }, [id, later, onStatus, put, save])

  useEffect(() => {
    flusher.current = () => save()
    gone.current = false
    // What another visit to this form left unsaved; the bar's status is
    // this tab's from here.
    if (pending.current) void save()
    else onStatus('saved')
    const away = () => { void save(true) }
    const hidden = () => { if (document.visibilityState === 'hidden') away() }
    const online = () => { void save() }
    window.addEventListener('pagehide', away)
    document.addEventListener('visibilitychange', hidden)
    window.addEventListener('online', online)
    return () => {
      window.removeEventListener('pagehide', away)
      document.removeEventListener('visibilitychange', hidden)
      window.removeEventListener('online', online)
      flusher.current = async () => {}
      gone.current = true
      void save()
    }
  }, [flusher, onStatus, save])
  // Closing the page with changes that could not be saved asks first.
  useEffect(() => {
    if (!error) return
    const ask = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', ask)
    return () => window.removeEventListener('beforeunload', ask)
  }, [error])

  return { draft, latest, change, error, save }
}
