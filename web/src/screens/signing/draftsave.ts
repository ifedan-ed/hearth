// Saving the request screen as a draft as the sender works (internal/
// signing drafts.go): nothing is saved until they change something; then
// each change is saved a moment after the last, the first save making
// the draft and putting its id in the address (so a reload reopens it),
// the later ones replacing it. What is still waiting is saved when the
// screen is left or the page hidden. Saves go one after another, so a
// slow first save never makes two drafts. Once the request is sent or
// the draft deleted (close), nothing is saved again.
import { useEffect, useRef, useState } from 'react'
import { navigate } from '../../lib/router'
import { sapi, type DraftBody } from './sapi'

// How long after the last change a draft is saved.
const QUIET_MS = 600

export type DraftState = 'idle' | 'saving' | 'saved' | 'failed'

export function useDraftSaver(file: number, initial: number | null, body: DraftBody, edited: boolean) {
  const [id, setId] = useState(initial)
  const [state, setState] = useState<DraftState>(initial ? 'saved' : 'idle')
  const idRef = useRef(initial)
  const latest = useRef(body)
  latest.current = body
  const chain = useRef<Promise<void>>(Promise.resolve())
  const timer = useRef<number | undefined>(undefined)
  const closed = useRef(false)
  const live = useRef(true)

  // save queues a save of the state as it is now (the timer's, if any,
  // is taken over by it).
  const save = () => {
    window.clearTimeout(timer.current)
    timer.current = undefined
    const draft = latest.current
    chain.current = chain.current.then(async () => {
      if (closed.current) return
      if (live.current) setState('saving')
      try {
        if (idRef.current) await sapi.updateDraft(idRef.current, draft)
        else {
          const d = await sapi.saveDraft({ fileId: file, draft })
          idRef.current = d.id
          if (live.current) {
            setId(d.id)
            if (location.pathname === '/pdf/signing/new') {
              // The rest of the address stays (from, the way back).
              const q = new URLSearchParams(location.search)
              q.set('draft', String(d.id))
              navigate(`/pdf/signing/new?${q}`, true, false, true)
            }
          }
        }
        if (live.current) setState('saved')
      } catch {
        if (live.current) setState('failed')
      }
    })
    return chain.current
  }

  useEffect(() => {
    if (!edited || closed.current) return
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => void save(), QUIET_MS)
  }, [body, edited])

  // Leaving the screen or hiding the page saves what is waiting.
  useEffect(() => {
    live.current = true
    const hide = () => { if (timer.current !== undefined) void save() }
    window.addEventListener('pagehide', hide)
    return () => {
      window.removeEventListener('pagehide', hide)
      live.current = false
      hide()
    }
  }, [])

  // close stops saving for good and gives the draft's id once every save
  // has landed (null: none was made); reopen undoes it when sending
  // failed, saving the screen as it is (close dropped a waiting save).
  const close = async () => {
    window.clearTimeout(timer.current)
    timer.current = undefined
    closed.current = true
    await chain.current
    return idRef.current
  }
  const reopen = () => {
    closed.current = false
    void save()
  }
  return { id, state, close, reopen }
}
