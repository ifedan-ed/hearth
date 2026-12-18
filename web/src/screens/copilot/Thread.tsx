// A conversation as drawn, in the full screen and in the panel alike:
// each turn's question (its attachments, its versions with arrows, edit
// and copy) and the run answering it (Markdown with code, maths, tables
// and citations; the tool steps and proposed actions through the tool
// views; the answer's other versions with arrows; copy, answer again,
// with another model, branch from here; which model answered and how
// fast). The turn being written is drawn apart and alone, so a streamed
// word costs one turn's drawing however long the chat is.
//
// Scrolling: a chat opens at its newest turn; older turns are fetched as
// the person nears the top and put above without the page moving (the
// scroll position is kept by hand, the same in every browser: Safari
// has no scroll anchoring); while an answer is written the thread
// follows it only while the person is at the bottom (within 40 px). Any
// move up (wheel, touch, keys, the scroll bar) stops following, until
// they come back to the bottom or press "Jump to latest", shown while
// new words arrive below; a question sent is gone to once.
import { lazy, memo, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useLinkedFile } from '../files/useLinkedFile'
import { Link } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { Markdown } from '../../ui/markdown'
import { Button, IconButton, Loading, toast } from '../../ui/ui'
import { capi, type ChatAttachment, type ChatItem, type ChatSource, type RunInfo } from './capi'
import { code, math } from './Rich'
import { useStore, type ChatStore } from './store'
import { external } from './reveal'
import { ActivityView, blocksOf, numbered, readyText, references, revealed, ConfirmView, StepsMenu, StepView } from './stream'
import { answersOf, shownRun, versionsOf, type Position, type Turn } from './thread'

/**
 * TurnActions are what a turn's controls do. Turns are named by their
 * question's key, not their index: an index changes as older turns
 * arrive, and would redraw every turn.
 */
export type TurnActions = {
  resend: (key: number, text: string) => Promise<string>
  // again: answer again; with an anchor, pick another model there first.
  again: (key: number, anchor: HTMLElement | null) => void
  show: (to: { message: number } | { run: number }) => void
  branchFrom: (key: number) => void
  // saveAs: the answer's "Save as" menu at the button (SaveAs.tsx).
  saveAs: (run: number, anchor: HTMLElement) => void
  decide: (key: number, action: number, yes: boolean) => void
  // cont: go on with an answer that ended before it had finished.
  cont: (key: number) => void
}

type ThreadProps = {
  store: ChatStore
  actions?: TurnActions
  // readOnly: a shared chat; no controls that change anything.
  readOnly?: boolean
  // empty: what an empty chat shows (the welcome).
  empty?: ReactNode
  // branching: the turn whose answer the next question follows.
  branching?: number | null
}

/** ThreadView is the scrolling thread. */
export function ThreadView({ store, actions, readOnly, empty, branching }: ThreadProps) {
  const thread = useStore(store, (s) => s.thread)
  const cut = useStore(store, (s) => s.live?.cut ?? -1)
  const live = useStore(store, (s) => s.live !== null)
  const older = useStore(store, (s) => s.older)
  const loading = useStore(store, (s) => s.loading)
  const box = useRef<HTMLDivElement>(null)
  // stick: follow the newest words (the person is at the bottom); away
  // draws its opposite, the "Jump to latest" button.
  const stick = useRef(true)
  const [away, setAway] = useState(false)
  const setStick = (on: boolean) => setAway(!(stick.current = on))
  // seen: the scroll position as last left here. Lower now (and not a
  // shorter thread's clamp to its bottom) means the person moved up,
  // whatever with: caught here before the thread is pulled down again,
  // as a scroll event may come only after the next word is drawn.
  const seen = useRef(0)
  const down = (el: HTMLElement) => {
    if (el.scrollTop < seen.current - 1 && el.scrollHeight - el.scrollTop - el.clientHeight > 1) setStick(false)
    else if (stick.current) el.scrollTop = el.scrollHeight
    seen.current = el.scrollTop
  }
  // The first turn and the height after the last drawing: a new first
  // turn with the old one still there means older turns came in above.
  const before = useRef<{ first?: number; height: number }>({ height: 0 })
  const shown = cut >= 0 ? thread.turns.slice(0, cut) : thread.turns
  const sources = useMemo(() => new Map(thread.sources.map((s) => [s.n, s])), [thread.sources])
  const shownActions = readOnly ? undefined : actions

  // Opening another chat starts at its newest turn.
  const id = thread.info?.id
  useLayoutEffect(() => {
    setStick(true)
    before.current = { height: 0 }
  }, [id])
  // So does a new answer (a question sent, answer again), once.
  useLayoutEffect(() => {
    if (live) setStick(true)
  }, [live])

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const first = shown[0]?.key
    const prev = before.current
    if (first !== prev.first && prev.first !== undefined && shown.some((t) => t.key === prev.first)) {
      el.scrollTop += el.scrollHeight - prev.height
    } else down(el)
    before.current = { first, height: el.scrollHeight }
    // Still near the top after drawing (a short window on a tall
    // screen): the next window now, not on the next scroll.
    if (thread.more && el.scrollTop < 400) void store.loadOlder()
  })

  // The live turn grows below the drawn ones and re-renders alone; its
  // effect keeps the thread at the bottom through this.
  const follow = useRef(() => {})
  follow.current = () => {
    const el = box.current
    if (!el) return
    down(el)
    before.current.height = el.scrollHeight
  }

  useEffect(() => {
    const el = box.current
    if (!el) return
    const on = () => {
      // Within 40 px of the bottom: follow again, unless this was a
      // move up (down then stops it).
      if (el.scrollHeight - el.scrollTop - el.clientHeight <= 40) setStick(true)
      down(el)
      if (el.scrollTop < 400) void store.loadOlder()
    }
    el.addEventListener('scroll', on, { passive: true })
    // What is drawn after its turn (an answer's list of sources, from
    // its own chunk; a picture arriving) grows the thread with no
    // drawing here: the thread stays at the bottom while the person is.
    const grew = new ResizeObserver(() => {
      down(el)
      before.current.height = el.scrollHeight
    })
    if (el.firstElementChild) grew.observe(el.firstElementChild)
    return () => {
      el.removeEventListener('scroll', on)
      grew.disconnect()
    }
  }, [store])

  const nothing = !loading && thread.turns.length === 0 && !live
  return (
    <>
    <div className="cp-scroll" ref={box}>
      <div className="cp-thread" role="log" aria-live="polite" aria-busy={live || loading}>
        {/* Older turns being fetched: a spinner that takes no room, so
            nothing moves when it comes and goes. */}
        <div className="cp-older">{older && <Loading />}</div>
        {loading && <Loading />}
        {nothing && empty}
        {shown.map((t, i) => (
          <TurnView key={t.key} turn={t} sources={sources} actions={shownActions}
            last={cut < 0 && i === shown.length - 1} marked={branching === t.key} />
        ))}
        {live && <LiveTurn store={store} sources={sources} actions={shownActions} follow={follow} />}
        <Problem store={store} />
      </div>
    </div>
    {/* Over the thread's foot, taking no room: nothing moves. */}
    {away && live && <Button className="cp-jump" onClick={() => box.current!.scrollTop = 1e9}>Jump to latest</Button>}
    </>
  )
}

// LiveTurn is the turn being written: the only part redrawn per word,
// drawn as far as its reveal has come (store.ts paces it).
function LiveTurn({ store, sources, actions, follow }: { store: ChatStore; sources: Map<number, ChatSource>; actions?: TurnActions; follow: { current: () => void } }) {
  const live = useStore(store, (s) => s.live)
  const turn = useMemo(() => live && revealed(live), [live])
  useLayoutEffect(() => follow.current())
  if (!live || !turn) return null
  return <TurnView turn={turn} sources={sources} actions={actions} live={!live.done} last marked={false} />
}

function Problem({ store }: { store: ChatStore }) {
  const error = useStore(store, (s) => s.error || s.live?.error || '')
  if (!error) return null
  return (
    <div className="cp-error" role="alert">
      <Icon name="alert" size={18} />
      <span>{error}</span>
      <IconButton icon="x" label="Dismiss" onClick={() => store.dismiss()} />
    </div>
  )
}

type TurnProps = {
  turn: Turn
  sources: Map<number, ChatSource>
  actions?: TurnActions
  // live: being written now; last: the newest turn shown.
  live?: boolean
  last: boolean
  marked: boolean
}

// A settled turn is drawn again only when it changed, or when the
// sources changed and it cites any (a new source can only matter to
// words that cite one).
const citing = new WeakMap<Turn, boolean>()
const CITE = /\[\d{1,3}\](?!\()/
function cites(t: Turn): boolean {
  let c = citing.get(t)
  if (c === undefined) {
    c = t.items.some((it) => it.kind === 'answer' && CITE.test(it.text ?? ''))
    citing.set(t, c)
  }
  return c
}

// EditQuestion: its own chunk, fetched when Edit is pressed.
const EditQuestion = lazy(() => import('./EditQuestion'))

// Sources: its own chunk, fetched when idle (Conversation.tsx) or with the
// first answer that cites anything.
const Sources = lazy(() => import('./Sources'))
// Read aloud under an answer: its button and player (aloud.tsx), loaded
// with the first finished answer, off the chat's first-use code.
const ReadAloud = lazy(() => import('./aloud'))

const TurnView = memo(function TurnView({ turn, sources, actions, live, last, marked }: TurnProps) {
  const run = shownRun(turn)
  // The answer as read aloud and as copied, once written: each part
  // numbered as it is drawn (Answer); the copy ends with each part's
  // numbered sources.
  const parts = live ? [] : turn.items.filter((it) => it.kind === 'answer').map((it) => it.text ?? '').filter(Boolean)
    .map((t) => numbered(t, sources))
  const answer = parts.map((p) => p.text).join('\n\n')
  const copy = parts.map((p) => [p.text, references(p.shown, location.origin)].filter(Boolean).join('\n\n')).join('\n\n')
  const end = turn.items[turn.items.length - 1]
  // The activity (activity.ts, drawn by Activity.tsx from the stream
  // helpers' chunk, which opening a chat waits for): runs of thoughts and
  // steps, folded as the person chose, one fold per answer.
  const blocks = useMemo(() => blocksOf(turn.items), [turn.items])
  const tail = blocks[blocks.length - 1]
  // A live activity at the end has its own live line.
  const thinking = live && tail?.kind !== 'activity' && (!end || end.kind === 'user' || (end.kind === 'answer' && !end.text && !end.reasoning) || end.kind === 'action')
  return (
    <section className={`cp-turn${marked ? ' cp-turn-marked' : ''}`}>
      <Question turn={turn} actions={live ? undefined : actions} />
      {blocks.map((b) => b.kind === 'activity'
        ? <ActivityView key={b.items[0].id + 'a'} turn={turn} items={b.items} now={!!live && b === tail} writing={!!live} />
        : <Item key={b.it.id} it={b.it} sources={sources} readOnly={!actions} writing={!!live} tail={!!live && b.it === end}
            decide={actions && ((a, yes) => actions.decide(turn.key, a, yes))} />)}
      {thinking && <div className="cp-thinking" aria-label="Thinking"><span /><span /><span /></div>}
      {!live && run?.state === 'stopped' && <p className="cp-run-note">Stopped</p>}
      {!live && run?.state === 'failed' && run.error && <p className="cp-run-note cp-run-failed">{run.error}</p>}
      {!live && last && actions && run && unfinished(run) && (
        <div className="cp-continue"><Button onClick={() => actions.cont(turn.key)}>Continue</Button></div>
      )}
      {!live && turn.meta && <AnswerTools turn={turn} text={answer} copy={copy} actions={actions} last={last} more={<StepsMenu turn={turn} />} />}
    </section>
  )
}, (a, b) => a.turn === b.turn && a.actions === b.actions && a.live === b.live && a.last === b.last && a.marked === b.marked && (a.sources === b.sources || !cites(b.turn)))

// unfinished: the answer ended before it had finished (at a limit, stopped
// or failed), so it can be continued from what the server stored.
function unfinished(r: RunInfo): boolean {
  return r.state === 'stopped' || r.state === 'failed' || !!r.unfinished
}

// Named for web/e2e/copilot-speed.spec.ts, which reads which components a
// commit drew in the minified build (function names do not survive it).
TurnView.displayName = 'TurnView'
ThreadView.displayName = 'ThreadView'
LiveTurn.displayName = 'LiveTurn'

// Question is the person's words, their attachments and their controls.
function Question({ turn, actions }: { turn: Turn; actions?: TurnActions }) {
  const [editing, setEditing] = useState(false)
  const text = turn.question.text ?? ''
  const pos = versionsOf(turn)
  const files = turn.meta?.attachments ?? []
  if (editing && actions) {
    const send = async (t: string) => {
      const why = await actions.resend(turn.key, t)
      if (!why) setEditing(false)
      return why
    }
    return <Suspense fallback={null}><EditQuestion text={text} onCancel={() => setEditing(false)} onSend={send} /></Suspense>
  }
  return (
    <div className="cp-user">
      {files.length > 0 && <Attached files={files} />}
      <div className="cp-bubble">{text}</div>
      <div className="cp-user-tools">
        {pos && actions && <Arrows label="Version" pos={pos} go={(m) => actions.show({ message: m })} />}
        <IconButton icon="copy" label="Copy question" onClick={() => copyText(text)} />
        {actions && <IconButton icon="pencil" label="Edit" onClick={() => setEditing(true)} />}
      </div>
    </div>
  )
}


/** Attached are a question's files: pictures as small previews that open in the
 * picture viewer (a link for the keyboard; the viewer has the picture's own
 * address), documents by name. */
function Attached({ files }: { files: ChatAttachment[] }) {
  const linked = useLinkedFile()
  return (
    <ul className="cp-attached" aria-label="Attachments">
      {linked.viewer}
      {files.map((f) => (
        <li key={f.id} className={`cp-file cp-file-${f.kind}`} title={f.name}>
          {f.kind === 'picture'
            ? <a href="" onClick={(e) => { e.preventDefault(); import('./views/Lightbox').then((m) => m.showAttached(f)) }}>
                <img src={capi.preview(f.id, 256)} alt={f.name} loading="lazy" decoding="async" width={88} height={88} />
              </a>
            : <><Icon name="file" size={18} /><button type="button" className="cp-file-name" onClick={() => void linked.open(f.file)}>{f.name}</button></>}
        </li>
      ))}
    </ul>
  )
}

/** Arrows move between a question's versions or an answer's: "‹ 2 / 3 ›". */
function Arrows({ label, pos, go }: { label: string; pos: Position; go: (id: number) => void }) {
  return (
    <span className="cp-arrows" role="group" aria-label={`${label} ${pos.at} of ${pos.of}`}>
      <IconButton icon="chevronLeft" label={`Previous ${label.toLowerCase()}`} disabled={pos.prev === undefined} onClick={() => pos.prev !== undefined && go(pos.prev)} />
      <span className="cp-arrows-at" aria-hidden>{pos.at} / {pos.of}</span>
      <IconButton icon="chevron" label={`Next ${label.toLowerCase()}`} disabled={pos.next === undefined} onClick={() => pos.next !== undefined && go(pos.next)} />
    </span>
  )
}

// AnswerTools are under a finished answer: its versions, copy (with its
// numbered sources), read aloud (the text alone), save as, answer again
// (or with another model), branch from here, and who answered.
// more: the answer's ⋯ menu, when it has one (Show steps while the
// person keeps steps hidden: Activity.tsx).
function AnswerTools({ turn, text, copy, actions, last, more }: { turn: Turn; text: string; copy: string; actions?: TurnActions; last: boolean; more: ReactNode }) {
  const pos = answersOf(turn)
  const run = shownRun(turn)
  const timing = run?.firstMs ? `First word after ${(run.firstMs / 1000).toFixed(1)} s` : undefined
  return (
    <div className="cp-answer-tools">
      {pos && actions && <Arrows label="Answer" pos={pos} go={(r) => actions.show({ run: r })} />}
      {text && <IconButton icon="copy" label="Copy answer" onClick={() => copyText(copy)} />}
      {text && <Suspense fallback={null}><ReadAloud text={text} /></Suspense>}
      {text && actions && run && <IconButton icon="save" label="Save as" onClick={(e) => actions.saveAs(run.id, e.currentTarget)} />}
      {actions && <IconButton icon="refresh" label="Answer again" onClick={() => actions.again(turn.key, null)} />}
      {actions && <IconButton icon="sparkles" label="Answer with another model" onClick={(e) => actions.again(turn.key, e.currentTarget)} />}
      {actions && !last && <IconButton icon="branch" label="Branch from here" onClick={() => actions.branchFrom(turn.key)} />}
      {more}
      {run?.model && <span className="cp-model" title={timing}>{run.model}</span>}
    </div>
  )
}

function copyText(t: string) {
  void navigator.clipboard?.writeText(t).then(() => toast('Copied'), () => {})
}

// writing: the turn is being written; tail: this is its last item, the
// one words are going into.
type ItemProps = { it: ChatItem; sources: Map<number, ChatSource>; readOnly: boolean; decide?: (a: number, yes: boolean) => void; writing: boolean; tail: boolean }

function Item({ it, sources, readOnly, decide, writing, tail }: ItemProps) {
  switch (it.kind) {
    case 'answer':
      return <Answer it={it} sources={sources} writing={writing && it.id.startsWith('live-')} tail={writing && tail} />
    case 'step':
      return <StepView step={it.step!} />
    case 'action':
      return <ConfirmView a={it.action!} readOnly={readOnly} decide={decide} busy={writing} />
  }
  return null
}

// Answer is the model's words: the text as Markdown with citations, code
// and maths, and the sources it cites once written (its reasoning is
// the activity's, Activity.tsx).
//
// While words go into it (tail), only its finished part is drawn
// (stream/ready.ts: no half table, open fence or "**" on screen), and
// each block or table row it gains fades in (copilot.css, .cp-md-live).
// Once written, the whole text is drawn, without the fade.
//
// Its citations are numbered in the order it cites them (citeorder.ts),
// chips and list alike; the chat's own numbers stay in what is stored.
// What is drawn only grows, so a number once shown never changes. A
// number opens its source at the passage cited, as its row in the list
// does (a web page in a new tab); the list's chunk previews it on hover
// (Sources.tsx).
function Answer({ it, sources, writing, tail }: { it: ChatItem; sources: Map<number, ChatSource>; writing: boolean; tail: boolean }) {
  const full = it.text ?? ''
  const { text, shown } = useMemo(() => numbered(tail ? readyText(full) : full, sources), [tail, full, sources])
  const used = writing ? [] : shown
  const cite = (n: number, key: string) => {
    const s = shown[n - 1]
    if (!s) return null
    return <Link key={key} href={s.link} className="cp-cite" data-n={n} aria-label={`Source ${n}: ${s.title}`}
      {...(external(s.link) ? { target: '_blank', rel: 'noopener noreferrer' } : {})}>{n}</Link>
  }
  return (
    <div className="cp-answer">
      {text && <Markdown className={tail ? 'cp-md cp-md-live' : 'cp-md'} text={text} cite={cite} code={code} math={math} />}
      {used.length > 0 && <Suspense fallback={null}><Sources id={it.id} used={used} /></Suspense>}
    </div>
  )
}
