// The composer: the question being written, the files going with it, the
// model that will answer, and Send (Stop while an answer is written and
// the field is empty; with words, Send queues them for when it ends).
//
// - Enter sends and Shift+Enter starts a new line; on a touch screen
//   Enter is a new line and the button sends, as phone chat apps do.
// - Files come by the button, pasted, or dropped anywhere on the chat;
//   each is uploaded at once (the server reads it while the question is
//   still being written), with a preview made by the picture engine.
// - The model is chosen per question; the server's list, the person's own
//   model first by default. Its menu also turns the image model's
//   pictures on or off for this chat (the person's setting until then).
// - A question the server refused (or could not be reached for) comes
//   back into the field with its files, so nothing typed is lost.
//
// Typing redraws nothing: the field keeps its own text (React is told only
// when it turns empty or not, which Send needs), it grows by CSS
// (field-sizing) where the browser has it and by one measure per input
// elsewhere, and the box sits over the foot of the thread (copilot.css),
// so a line more or less never lays out the thread again.
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type ClipboardEvent, type KeyboardEvent, type RefObject } from 'react'
import { ApiError } from '../../api/client'
import { Icon } from '../../ui/icons'
import { IconButton } from '../../ui/ui'
import { capi, type ChatAttachment } from './capi'
import { later, touchScreen } from './keys'
import { ModelMenu, sees, useModels, used } from './models'

/** Question is what the composer sends. */
export type Question = { text: string; model: string; pictures?: boolean; attachments: number[] }

// Draft is a file on its way: uploading, attached, or refused.
export type Draft = { key: number; name: string; picture: boolean; local: string; sent: number; size: number; att?: ChatAttachment; error?: string }

// Pictures the browser itself draws from the device's bytes while the
// upload runs; others wait for the server's preview.
const drawable = /^image\/(png|jpeg|gif|webp|avif|bmp)$/

const MAX_FILES = 10

// sizesItself: the browser grows the field to its text (field-sizing).
const sizesItself = typeof CSS !== 'undefined' && CSS.supports('field-sizing', 'content')

// Dictation's button, fetched after the composer is drawn (it is not
// needed for the first word typed, and it weighs as much as the rest of
// the composer).
// The files to send and the lines above the field, with the watch for
// dropped files, which every composer fetches once drawn.
const Chip = lazy(() => later().then((m) => ({ default: m.Chip })))
const Drafts = lazy(() => later().then((m) => ({ default: m.Drafts })))

const DictateButton = lazy(() => import('../../ui/dictate/Dictate'))

type Props = {
  // onSend: resolves with '' once taken, or why not.
  onSend: (q: Question) => Promise<string>
  onStop: () => void
  // writing: an answer is being written (Send becomes Stop).
  writing: boolean
  // settled: the last answer is in the chat as the server keeps it (its
  // words end a moment before): a queued question waits for this, so it
  // follows that answer rather than the chat as it was.
  settled: boolean
  disabled?: boolean
  offline?: boolean
  // chat: changes when another chat is opened (or a new one), not when a
  // new chat gets its id.
  chat?: number
  // dropZone: where dropped files are taken (the whole chat column).
  dropZone: RefObject<HTMLElement | null>
  // branching: the question will follow an earlier answer; onUnbranch
  // goes back to the end of the chat.
  branching?: boolean
  onUnbranch?: () => void
  // onEditLast: ArrowUp in an empty field edits the last question.
  onEditLast?: () => void
  autoFocus?: boolean
  // field: the text field, for the keys that focus it.
  field?: RefObject<HTMLTextAreaElement | null>
}

let drafts = 0

export function Composer({ onSend, onStop, writing, settled, disabled, offline, chat, dropZone, branching, onUnbranch, onEditLast, autoFocus, field: given }: Props) {
  // hasText: the field holds more than spaces (its text is the field's).
  const [hasText, setHasText] = useState(false)
  const [files, setFiles] = useState<Draft[]>([])
  const [model, setModel] = useState('')
  // pictures: this chat's choice in the model menu (undefined: the
  // person's setting).
  const [pictures, setPictures] = useState<boolean>()
  const [picking, setPicking] = useState<HTMLElement | null>(null)
  // queued: a question written while an answer is written, sent as soon
  // as that answer ends (one at a time; its chip takes it back).
  const [queued, setQueued] = useState<{ q: Question; kept: { text: string; files: Draft[] }; chat?: number } | null>(null)
  const own = useRef<HTMLTextAreaElement>(null)
  const field = given ?? own
  const input = useRef<HTMLInputElement>(null)
  const models = useModels()
  const closePicker = useCallback(() => setPicking(null), [])
  const effective = model || models?.mine || ''

  // The field grows with its text, up to a third of the visible height:
  // by CSS where the browser sizes fields to their content, else here.
  const fit = useCallback(() => {
    const el = field.current
    if (!el || sizesItself) return
    el.style.height = 'auto'
    el.style.height = Math.min(el.scrollHeight, (visualViewport?.height ?? innerHeight) / 3) + 'px'
  }, [field])
  const setText = useCallback((t: string) => {
    const el = field.current
    if (!el) return
    el.value = t
    setHasText(t.trim() !== '')
    fit()
  }, [field, fit])

  // upload sends one file and keeps its progress and outcome on its chip.
  const upload = useCallback((key: number, f: File) => {
    const set = (patch: Partial<Draft>) => setFiles((xs) => xs.map((x) => (x.key === key ? { ...x, ...patch } : x)))
    capi.upload(f, (sent) => set({ sent })).then(
      (att) => set({ att, picture: att.kind === 'picture' }),
      (e) => set({ error: e instanceof ApiError ? e.message : 'Not uploaded' }),
    )
  }, [])

  const count = useRef(0)
  count.current = files.length
  const add = useCallback((list: File[]) => {
    const take = list.slice(0, Math.max(0, MAX_FILES - count.current))
    const made = take.map((f): Draft => ({
      key: ++drafts, name: f.name || 'Pasted picture', picture: f.type.startsWith('image/'),
      local: drawable.test(f.type) ? URL.createObjectURL(f) : '', sent: 0, size: f.size,
    }))
    count.current += made.length
    setFiles((have) => [...have, ...made])
    made.forEach((d, i) => upload(d.key, take[i]))
  }, [upload])

  const drop = (d: Draft) => {
    if (d.local) URL.revokeObjectURL(d.local)
    if (d.att) void capi.unattach(d.att.id).catch(() => {})
    setFiles((xs) => xs.filter((x) => x.key !== d.key))
  }

  // Files dropped anywhere on the chat (dropzone.ts, fetched after the
  // composer is drawn: nobody drops a file in its first moment).
  useEffect(() => {
    const zone = dropZone.current
    if (!zone) return
    let off: (() => void) | undefined
    let live = true
    void later().then((m) => { if (live) off = m.watchDrops(zone, add) })
    return () => { live = false; off?.() }
  }, [dropZone, add])

  const paste = (e: ClipboardEvent) => {
    const list = [...e.clipboardData.files]
    if (list.length === 0) return
    e.preventDefault()
    add(list)
  }

  const uploading = files.some((f) => !f.att && !f.error)
  const blind = files.some((f) => f.picture && !f.error) && !!models && !sees(models, effective)
  // While an answer is written, a question can wait its turn (queued).
  const ready = hasText && !uploading && !blind && !disabled && !offline && !(writing && queued) && files.every((f) => !f.error)

  const send = async () => {
    if (!ready) return
    const text = field.current?.value ?? ''
    const q: Question = { text: text.trim(), model, pictures, attachments: files.flatMap((f) => (f.att ? [f.att.id] : [])) }
    const kept = { text, files }
    setText('')
    setFiles([])
    if (model) used(model)
    if (writing) return setQueued({ q, kept, chat })
    await ask(q, kept)
  }

  // giveBack puts a question's words and files back in the field, above
  // what was written meanwhile.
  const giveBack = (kept: { text: string; files: Draft[] }) => {
    setText([kept.text, field.current?.value].filter(Boolean).join('\n'))
    setFiles((xs) => [...kept.files, ...xs])
  }

  // ask sends a question; refused, its words and files come back.
  const ask = async (q: Question, kept: { text: string; files: Draft[] }) => {
    const why = await onSend(q)
    if (why) return giveBack(kept)
    kept.files.forEach((f) => f.local && URL.revokeObjectURL(f.local))
  }
  // The answer ended and is settled in the chat: the queued question goes now.
  // Another chat opened meanwhile: it was not asked there, and its words
  // and files are back in the field.
  useEffect(() => {
    if (!queued) return
    if (queued.chat !== chat) {
      setQueued(null)
      return giveBack(queued.kept)
    }
    if (writing || !settled) return
    setQueued(null)
    void ask(queued.q, queued.kept)
  }, [writing, settled, queued, chat])

  const touch = useRef(touchScreen())
  const key = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Enter' && !e.shiftKey && !touch.current) {
      e.preventDefault()
      void send()
    } else if (e.key === 'Escape' && writing) {
      e.preventDefault()
      onStop()
    } else if (e.key === 'ArrowUp' && !e.currentTarget.value && onEditLast) {
      e.preventDefault()
      onEditLast()
    }
  }

  const placeholder = 'Ask the Copilot'
  return (
    <div className={`cp-composer${branching ? ' cp-composer-branching' : ''}`} data-surface="card">
      {branching && (
        <Suspense fallback={null}><Chip icon="branch" text="Branch from here" label="Back to the end" off={onUnbranch} /></Suspense>
      )}
      {queued && (
        <Suspense fallback={null}><Chip icon="clock" text={queued.q.text} label="Take back" queued off={() => {
          setQueued(null)
          giveBack(queued.kept)
        }} /></Suspense>
      )}
      {files.length > 0 && (
        <Suspense fallback={null}><Drafts files={files} drop={drop} /></Suspense>
      )}
      {blind && <p className="cp-composer-note" role="alert">{effective} does not see pictures</p>}
      <textarea ref={field} rows={1} placeholder={placeholder} aria-label={placeholder} disabled={disabled}
        enterKeyHint={touch.current ? 'enter' : 'send'}
        onInput={(e) => { setHasText(e.currentTarget.value.trim() !== ''); fit() }} onKeyDown={key} onPaste={paste} autoFocus={autoFocus} />
      <div className="cp-composer-tools">
        <IconButton icon="paperclip" label="Attach files" disabled={files.length >= MAX_FILES} onClick={() => input.current?.click()} />
        <input ref={input} type="file" multiple hidden onChange={(e) => { add([...(e.target.files ?? [])]); e.target.value = '' }} />
        <button type="button" className="cp-model-pick" aria-label={`Model: ${effective || 'loading'}`} aria-haspopup="dialog" aria-expanded={!!picking}
          disabled={!models} onClick={(e) => setPicking(picking ? null : e.currentTarget)}>
          <span>{effective || ' '}</span>
          <Icon name="chevronDown" size={16} />
        </button>
        <span className="cp-composer-gap" />
        {offline && <span className="cp-offline" role="status">Offline</span>}
        <Suspense fallback={null}><DictateButton target={field} small /></Suspense>
        {writing && !hasText
          ? <IconButton icon="stop" label="Stop" className="icon-btn cp-stop" onClick={onStop} />
          : <IconButton icon="send" label="Send" className="icon-btn cp-send" disabled={!ready} onClick={() => void send()} />}
      </div>
      {picking && models && <Suspense fallback={null}><ModelMenu models={models} value={model} anchor={picking} onPick={(m) => setModel(m === models.mine ? '' : m)} onClose={closePicker}
        pictures={[pictures, setPictures]} /></Suspense>}
    </div>
  )
}

// Named for the speed spec (see Thread.tsx).
Composer.displayName = 'Composer'
