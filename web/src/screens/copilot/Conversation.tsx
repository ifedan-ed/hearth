// One conversation's column, the same in the full screen and the panel:
// the thread, the composer over its foot, and what the turn controls do
// (Thread.tsx's TurnActions, wired to the store). The screen and the
// panel add only their frame (a header, the history).
//
// Phones: the column stops above the on-screen keyboard (the shared
// --kb, lib/viewport.ts), so the composer stays in sight while typing;
// safe areas are kept clear by the style sheet.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode, type RefObject } from 'react'
import { whenIdle } from '../../lib/idle'
import { Icon } from '../../ui/icons'
import { Button, ErrorText } from '../../ui/ui'
import { Composer, type Question } from './Composer'
import { ModelMenu, useModels } from './models'
import { useStore, type ChatStore, type Where } from './store'
import { loadStream } from './stream'
import { shownRun } from './thread'
import { ThreadView, type TurnActions } from './Thread'

// The answer's "Save as" menu: its own chunk, fetched on first use.
const SaveAs = lazy(() => import('./SaveAs'))

type Props = {
  store: ChatStore
  // page: what the person has open, told to the Copilot with each question.
  page: () => Where
  // empty: what a new chat shows.
  empty: ReactNode
  autoFocus?: boolean
  // field: the composer's text field (the screen's keys focus it).
  field?: RefObject<HTMLTextAreaElement | null>
  children?: ReactNode
}

/** Conversation is the column; children (a header) go above the thread. */
export function Conversation({ store, page, empty, autoFocus, field, children }: Props) {
  const zone = useRef<HTMLDivElement>(null)
  const online = useOnline()
  const failed = useStore(store, (s) => s.failed)
  const loading = useStore(store, (s) => s.loading)
  const writing = useStore(store, (s) => (s.live ? !s.live.done : s.thread.busy))
  const settled = useStore(store, (s) => s.live === null && !s.thread.busy)
  const opened = useStore(store, () => store.opened)
  const [branching, setBranching] = useState<number | null>(null)
  const [again, setAgain] = useState<{ key: number; anchor: HTMLElement } | null>(null)
  const models = useModels()
  const closeAgain = useCallback(() => setAgain(null), [])
  const [saving, setSaving] = useState<{ run: number; anchor: HTMLElement } | null>(null)
  const closeSaving = useCallback(() => setSaving(null), [])
  const own = useRef<HTMLTextAreaElement>(null)
  const text = field ?? own
  useComposerRoom(zone)

  // What drawing answers needs beyond the first use, fetched once the
  // page is idle: the hold-back of an answer being written and the
  // sources' list (Thread.tsx).
  useEffect(() => whenIdle(() => {
    void loadStream()
    void import('./Sources')
  }), [])

  // A new chat (or another one) forgets a branch point.
  const id = useStore(store, (s) => s.thread.info?.id)
  useEffect(() => setBranching(null), [id])

  const index = useCallback((key: number) => store.state.thread.turns.findIndex((t) => t.key === key), [store])
  const actions = useMemo<TurnActions>(() => ({
    resend: (key, t) => {
      const i = index(key)
      const run = shownRun(store.state.thread.turns[i])
      return store.send({ text: t, edit: i, model: run?.model, ...page() })
    },
    again: (key, anchor) => {
      if (anchor) return setAgain({ key, anchor })
      const i = index(key)
      void store.again(i, shownRun(store.state.thread.turns[i])?.model)
    },
    show: (to) => void store.show(to),
    branchFrom: (key) => {
      setBranching(key)
      text.current?.focus()
    },
    decide: (key, action, yes) => void store.decide(index(key), action, yes),
    cont: (key) => void store.cont(index(key)),
    saveAs: (run, anchor) => setSaving({ run, anchor }),
  }), [store, index, page, text])

  const send = async (q: Question) => {
    const after = branching === null ? -1 : index(branching)
    const why = await store.send({ ...q, after: after < 0 ? undefined : after, ...page() })
    if (!why) setBranching(null)
    return why
  }

  // ArrowUp in an empty composer: the last question's Edit.
  const editLast = () => {
    const turns = zone.current?.querySelectorAll<HTMLButtonElement>('.cp-turn button[aria-label="Edit"]')
    turns?.[turns.length - 1]?.click()
  }

  return (
    <div className="cp-main" ref={zone}>
      {children}
      {failed ? (
        <div className="cp-unopened">
          <ErrorText error={failed} />
          <Button icon="refresh" onClick={() => void store.open(store.id)}>Try again</Button>
        </div>
      ) : (
        <ThreadView store={store} actions={actions} empty={empty} branching={branching} />
      )}
      <div className="cp-bottom">
        <Composer onSend={send} onStop={() => void store.stop()} writing={writing} settled={settled} disabled={loading || !!failed} offline={!online} chat={opened}
          dropZone={zone} branching={branching !== null} onUnbranch={() => setBranching(null)} onEditLast={settled ? editLast : undefined}
          autoFocus={autoFocus} field={text} />
      </div>
      <div className="cp-drop-hint" aria-hidden><Icon name="paperclip" size={28} /></div>
      {saving && id && (
        <Suspense fallback={null}>
          <SaveAs chat={id} run={saving.run} anchor={saving.anchor} onClose={closeSaving} />
        </Suspense>
      )}
      {again && models && (
        <Suspense fallback={null}>
          <ModelMenu models={models} value={shownRun(store.state.thread.turns[index(again.key)])?.model ?? ''} anchor={again.anchor}
            onPick={(m) => void store.again(index(again.key), m)} onClose={closeAgain} />
        </Suspense>
      )}
    </div>
  )
}

/** useOnline says whether the browser thinks it is online. */
function useOnline(): boolean {
  return useSyncExternalStore((fn) => {
    addEventListener('online', fn)
    addEventListener('offline', fn)
    return () => { removeEventListener('online', fn); removeEventListener('offline', fn) }
  }, () => navigator.onLine)
}

// useComposerRoom keeps --cp-compose, the room the composer takes over
// the thread's foot, so the last words are never under it. Measured only
// when the composer's height changes (a line more, files added), and the
// thread kept at its end if it was there.
function useComposerRoom(el: RefObject<HTMLElement | null>) {
  useEffect(() => {
    const main = el.current
    const bottom = main?.querySelector<HTMLElement>('.cp-bottom')
    if (!main || !bottom) return
    const ro = new ResizeObserver(() => {
      const box = main.querySelector<HTMLElement>('.cp-scroll')
      const atEnd = !!box && box.scrollHeight - box.scrollTop - box.clientHeight <= 40
      main.style.setProperty('--cp-compose', `${Math.ceil(bottom.offsetHeight) + 12}px`)
      if (box && atEnd) box.scrollTop = box.scrollHeight
    })
    ro.observe(bottom)
    return () => ro.disconnect()
  }, [el])
}

/** Suggestions on an empty chat: a tap sends them. */
export const suggestions = ['What is on my calendar this week?', 'Find my most recent documents', 'Which of my tasks are due soon?', 'Search my mail for invoices']

/** Welcome is an empty chat: a greeting and a few things to ask. */
export function Welcome({ onPick }: { onPick: (text: string) => void }) {
  return (
    <div className="cp-welcome">
      <Icon name="sparkles" size={36} />
      <h2>How can I help?</h2>
      <div className="cp-suggestions">
        {suggestions.map((s) => <button key={s} type="button" className="cp-suggestion" onClick={() => onPick(s)}>{s}</button>)}
      </div>
    </div>
  )
}
