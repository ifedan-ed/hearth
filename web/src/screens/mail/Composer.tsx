// The composer: From (every identity of every mailbox), To, Cc, Bcc,
// subject, the rich editor (editor/Editor.tsx), attachments (from the
// computer or Hearth Files, as files or share links), Send with five
// seconds to undo, Send later, and Remind me if no reply. Drafts save
// themselves three seconds after the last change.
//
// Three ways to sit on the screen: a window in the corner (the mail
// stays readable beside it), the full window (all of Mail's space), and
// a browser window of its own ("Open in a new window": the draft is
// saved and opened there, so the person can read other mail in the first
// one while writing). On a phone it is the whole screen.
import { lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { currentBoot } from '../../lib/boot'
import { DictateButton } from '../../ui/dictate/Dictate'
import { EditorTarget } from '../../ui/dictate/editor'
import { useFileDrop } from '../../lib/filedrop'
import { holdPage } from '../../lib/stale'
import { DropOverlay } from '../../ui/dropzone'
import { Icon } from '../../ui/icons'
import { captureDrop } from '../files/dropcapture'
import { Button, IconButton } from '../../ui/ui'
import { addHearthFiles, addLocalFiles, addPicture, attachCap, attachLimits, bringPictures, limitBroken, linkTooBig, retry, switchMode } from './core/attachments'
import { takeAddresses } from './core/address'
import { composer, draftSaver, isEmpty, keepsOpen, openWindow, sendLater, sendWithUndo } from './core/composer'
import { fileSize } from './core/format'
import { discardDraft, identityFor } from './core/outgoing'
import { useMailVersion } from './core/reactive'
import { signatureFor } from './core/signatures'
import { errorText, isGroup, state } from './core/state'
import { showError } from './core/toast'
import { whenText } from './core/when'
import { Editor, type EditorHandle } from './editor/Editor'
import { FilePicker } from './FilePicker'
import type { Layout } from './Mail'
import { AttachmentChip, FromField, LinksNote, useShareGate, WhenDialog } from './parts'
import { Recipients } from './Recipients'
import { cameFrom, goBack } from '../../lib/router'
import type { Item } from '../files/fapi'
import '../../ui/shared.css'

const ImmichPicker = lazy(() => import('../immich/Picker').then((m) => ({ default: m.ImmichPicker })))
import './composer.css'

const AUTOSAVE_MS = 3000
// Typed without a pause, it is saved this often all the same.
const AUTOSAVE_MOST_MS = 10_000
const SAVE_TEXT = { '': '', saving: 'Saving', saved: 'Draft saved', failed: 'Draft not saved' }

/** Where the composer sits: the corner, all of Mail, or a browser window of its own. */
type Place = 'corner' | 'full' | 'window'

export default function Composer({ layout, own = false }: { layout: Layout, own?: boolean }) {
  useMailVersion()
  // The message this window was opened with. Another one can take the
  // composer's place while this one still saves or gets its files ready
  // (a reply begun meanwhile), and that one is then composer.draft: read
  // from there, the other message was sent in this one's stead, or took
  // its place in Drafts.
  const draft = useRef(composer.draft).current
  const answering = useRef(composer.answering).current
  const [place, setPlace] = useState<Place>(own ? 'window' : 'corner')
  const [sending, setSending] = useState(false)
  const [saveState, setSaveState] = useState<'' | 'saving' | 'saved' | 'failed'>('')
  const [showCc, setShowCc] = useState(draft.cc.length > 0 || draft.bcc.length > 0)
  const [edits, setEdits] = useState(0)
  const [picking, setPicking] = useState<'send' | 'remind' | null>(null)
  const [files, setFiles] = useState(false)
  const [immich, setImmich] = useState(false)
  const editor = useRef<EditorHandle>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  // Something was changed since the last save; closed, sent or discarded:
  // nothing is left to save when the window goes.
  const unsaved = useRef(!!draft.unsaved)
  const settled = useRef(false)
  const typed = useRef<Record<string, string>>({})
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  // The person's font and size when the composer opened (a change in
  // settings applies to the next message).
  const defaults = useMemo(() => ({ font: state.composeFont, size: state.composeSize }), [])

  const uploading = draft.attachments.some((a) => a.state === 'uploading')
  const failed = draft.attachments.some((a) => a.state === 'error')
  const recipients = draft.to.length + draft.cc.length + draft.bcc.length
  const canSend = !sending && !uploading && !failed && recipients > 0 && !!draft.account
  const phone = layout === 'phone'
  const limits = attachLimits(draft.account)
  const cap = attachCap(limits)
  // A picture in the text is no chip, unless it failed: it holds Send back,
  // and must be there to try again or take out.
  const chips = draft.attachments.filter((a) => !a.cid || a.state === 'error')

  const setFrom = (acct: string, identityId: string) => {
    draft.account = acct
    draft.identityId = identityId
    // No reminder from a group mailbox (it is not offered there).
    if (isGroup(acct)) draft.remindAt = null
    // The new address's signature takes the old one's place (or none).
    const sig = signatureFor(acct, identityFor(acct, identityId)?.email, draft.kind)
    editor.current?.setSignature(sig?.html ?? null, sig?.position ?? 'above')
  }

  /** The editor's text into the draft: done before anything reads it, never per keystroke. */
  const flush = () => {
    const v = editor.current?.value()
    if (!v) return
    draft.html = v.html
    draft.text = v.text
  }

  // Autosave: a few seconds after the last change, once there is something
  // (core/composer.ts draftSaver).
  // A change made while a save is on its way is not in it: it stays
  // unsaved when that save is done.
  const saver = useRef(draftSaver(draft, () => {
    flush()
    return bringPictures(draft.attachments, draft.html, draft.account)
  }, (now) => {
    if (now !== 'saved') unsaved.current = now === 'failed'
    setSaveState(now)
  })).current
  const persist = () => {
    // A draft opened and not changed stays as it is: another mail
    // program's may hold what this editor does not.
    if (draft.savedId && !unsaved.current) return saver.settled()
    flush()
    return saver.save()
  }
  // True once all that was written is in Drafts, or needs no saving.
  const keep = async () => {
    flush()
    await saver.settled()
    return settled.current || !unsaved.current || saver.save()
  }
  // Before another message takes this one's place, it is saved
  // (core/composer.ts open). Mail left with it open: saved too, and what
  // could not be is known when Mail is opened again. (A layout effect: the
  // editor is still there to be read.)
  useLayoutEffect(() => {
    const over = keepsOpen(keep)
    return () => {
      over()
      if (settled.current) return
      draft.unsaved = unsaved.current
      void keep().then((ok) => { draft.unsaved = !ok })
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  // The page closed or loaded again with words not in Drafts yet: the
  // browser asks first.
  useEffect(() => holdPage(() => {
    if (settled.current || !unsaved.current) return false
    flush()
    return !isEmpty(draft)
  }, true), []) // eslint-disable-line react-hooks/exhaustive-deps
  // Leave the screen, unless another message has it by now.
  const leave = () => {
    settled.current = true
    if (composer.draft === draft) composer.open = false
  }
  // Closed without sending: back to the open file it was begun from.
  const leaveUnsent = () => {
    leave()
    if (draft.sentFrom && draft.sentFrom === cameFrom()) goBack(draft.sentFrom)
  }
  // Everything a save writes, but the text, which `edits` counts.
  const fields = JSON.stringify([draft.to, draft.cc, draft.bcc, draft.subject, draft.account, draft.identityId, draft.attachments.map((a) => a.state + a.mode), edits])
  const seen = useRef(fields)
  const since = useRef(0)
  useEffect(() => {
    if (fields !== seen.current) unsaved.current = true
    since.current ||= Date.now()
    seen.current = fields
    clearTimeout(timer.current)
    timer.current = setTimeout(() => {
      since.current = 0
      void persist()
    }, Math.max(0, Math.min(AUTOSAVE_MS, since.current + AUTOSAVE_MOST_MS - Date.now())))
    return () => clearTimeout(timer.current)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fields])

  const close = async () => {
    clearTimeout(timer.current)
    // Also while a file is still being attached: it would be left out.
    if (!(await persist())) {
      showError('The draft could not be saved, so it stays here.')
      return
    }
    const left = draft.attachments.filter((a) => a.state === 'error' || a.state === 'tooBig').map((a) => a.name)
    if (left.length) showError(`Not in the saved draft: ${left.join(', ')}`)
    leaveUnsent()
  }
  const discard = async () => {
    clearTimeout(timer.current)
    settled.current = true
    await saver.settled()
    try { await discardDraft(draft) } catch (e) { showError(errorText(e)) }
    leaveUnsent()
  }
  // Too-big files become links, pictures from elsewhere become parts, then
  // the draft is saved; false when something failed.
  const prepare = async () => {
    clearTimeout(timer.current)
    setSending(true)
    try {
      flush()
      if (draft.attachments.some((a) => a.state === 'tooBig')) await linkTooBig(draft.attachments, draft.account)
      await bringPictures(draft.attachments, draft.html, draft.account)
      // Closed or discarded meanwhile: not saved again, and not sent.
      if (settled.current || draft.attachments.some((a) => a.state === 'error')) return false
      await saver.save()
      return !settled.current
    } catch (e) {
      showError(errorText(e))
      return false
    } finally {
      setSending(false)
    }
  }
  // Before a send: linked Hearth files offered for sharing (parts.tsx).
  const [shares, offerShares] = useShareGate(flush, () => draft)
  // An address typed and not yet made a chip is a recipient all the same;
  // text that is none stops the send, or it went without that person.
  const takeTyped = () => {
    const wrong = takeAddresses(draft, typed.current)
    if (wrong) showError(wrong)
    return !wrong
  }
  // The draft is on the server before the Undo pause starts, so closing
  // the tab meanwhile leaves it in Drafts rather than losing it.
  const send = async (at?: Date) => {
    if (canSend && takeTyped()) await offerShares(async () => {
      if (settled.current || !(await prepare())) return
      settled.current = true
      if (at) await sendLater(draft, answering, at)
      else sendWithUndo(draft, answering)
    })
  }
  const picked = async (at: Date) => {
    setPicking(null)
    if (picking === 'remind') draft.remindAt = at.getTime()
    else await send(at)
  }
  // Open in a window of its own: saved first, then opened there by its
  // reference; this one closes, the mail beside it stays.
  const popOut = async () => {
    flush()
    if (await openWindow(draft, persist)) leave()
  }
  const onKey = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault()
      void send()
    } else if (e.key === 'Escape' && !document.querySelector('.mail-pop') && !(e.target as HTMLElement).closest('.mail-rcpt-menu, .mail-link-form, dialog')) {
      e.preventDefault()
      if (place === 'full' && !phone) setPlace('corner')
      else void close()
    }
  }
  // Files dropped on the message are attached (pictures dropped on the
  // text were taken by the editor); a folder cannot be, and says so.
  const zone = useFileDrop((dt) => {
    const dropped = captureDrop(dt)
    if (dropped.some((d) => d.entry?.isDirectory)) showError('Folders cannot be attached')
    const files = dropped.flatMap((d) => (d.entry?.isDirectory || !d.file ? [] : [d.file]))
    if (files.length) addLocalFiles(draft.attachments, files, draft.account)
  })
  // Files another screen sent here (a photo from Photos, an open document).
  const given = draft.given
  useEffect(() => {
    draft.given = undefined
    if (given?.files) addLocalFiles(draft.attachments, given.files, draft.account)
    if (given?.item) attach([given.item], 'attach')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [given])
  const attach = (list: Item[], mode: 'attach' | 'link') =>
    addHearthFiles(draft.attachments, list.map((f) => ({ path: f.path, basename: f.name, size: f.size, mime: f.mime })), mode, draft.account)
  const remove = (key: string) => {
    const i = draft.attachments.findIndex((a) => a.key === key)
    if (i !== -1) draft.attachments.splice(i, 1)
  }

  const where = phone ? 'full' : place
  return (
    <div className={`mail-compose-layer ${where}`}>
      <section className={`mail-compose ${where}`} role="dialog" aria-label="New message" onKeyDown={onKey} {...zone.area}>
        {zone.over !== null && <DropOverlay text="Attach" />}
        <header className="mail-compose-head">
          {phone && <IconButton icon="back" label="Close" onClick={() => void close()} />}
          <h2>{draft.subject.trim() || 'New message'}</h2>
          {!phone && place !== 'window' && <IconButton icon="openInNew" label="Open in a new window" onClick={() => void popOut()} />}
          {!phone && place !== 'window' && (
            <IconButton icon={place === 'full' ? 'minimize' : 'maximize'} label={place === 'full' ? 'Exit full window' : 'Full window'} onClick={() => setPlace(place === 'full' ? 'corner' : 'full')} />
          )}
          {!phone && <IconButton icon="x" label="Close" onClick={() => void close()} />}
        </header>
        <div className="mail-compose-fields">
          <FromField acct={draft.account} identityId={draft.identityId} onChange={setFrom} />
          <div className="mail-to-line">
            <Recipients label="To" value={draft.to} typed={typed} onChange={(v) => { draft.to = v }} autoFocus={draft.to.length === 0} />
            {!showCc && <button type="button" className="mail-link" onClick={() => setShowCc(true)}>Cc Bcc</button>}
          </div>
          {showCc && <Recipients label="Cc" value={draft.cc} typed={typed} onChange={(v) => { draft.cc = v }} />}
          {showCc && <Recipients label="Bcc" value={draft.bcc} typed={typed} onChange={(v) => { draft.bcc = v }} />}
          <input className="mail-subject" aria-label="Subject" placeholder="Subject" autoComplete="off" value={draft.subject} onChange={(e) => { draft.subject = e.target.value }}
            // Past the toolbar, into the message.
            onKeyDown={(e) => { if (e.key === 'Tab' && !e.shiftKey) { e.preventDefault(); editor.current?.focus() } }} />
        </div>
        <Editor ref={editor} initial={draft.html} defaults={defaults} label="Message" focusStart={draft.to.length > 0}
          onChange={() => { unsaved.current = true; setEdits((n) => n + 1) }}
          onPicture={async (source) => addPicture(draft.attachments, source, draft.account)}
          tools={(ed) => <DictateButton target={{ current: ed.view.dom as HTMLElement }} makeTarget={() => new EditorTarget(ed)} />} />
        {chips.length > 0 && (
          <ul className="mail-chips">
            {chips.map((a) => <AttachmentChip key={a.key} a={a} fits={limitBroken(a.size, draft.attachments.filter((o) => o !== a), limits) === null} onSwitch={() => switchMode(a, draft.account, draft.attachments)} onRetry={() => retry(a, draft.account)} onRemove={() => remove(a.key)} />)}
          </ul>
        )}
        <LinksNote list={chips} cap={cap} />
        <footer className="mail-compose-foot">
          <div className="mail-send-group">
            <Button kind="primary" icon="send" disabled={!canSend} busy={sending} onClick={() => void send()} title="Send (Ctrl+Enter)">Send</Button>
            {/* Timed work is Hearth's, with the person's own sign-in, in their own mailbox: not offered from a group mailbox. */}
            {!isGroup(draft.account) && <IconButton icon="scheduled" label="Send later" disabled={!canSend} onClick={() => setPicking('send')} />}
          </div>
          <input ref={fileInput} type="file" multiple hidden onChange={(e) => {
            if (e.target.files?.length) addLocalFiles(draft.attachments, e.target.files, draft.account)
            e.target.value = ''
          }} />
          <IconButton icon="paperclip" label={Number.isFinite(cap) ? `Attach files (up to ${fileSize(cap)})` : 'Attach files'} onClick={() => fileInput.current?.click()} />
          <IconButton icon="folder" label="Attach from Files" onClick={() => setFiles(true)} />
          {currentBoot()?.immich && <IconButton icon="photos" label="Attach from Immich" onClick={() => setImmich(true)} />}
          {!isGroup(draft.account) && (
            <button type="button" className={`icon-btn${draft.remindAt ? ' on' : ''}`} aria-label="Remind me if no reply" title={draft.remindAt ? `Remind me if no reply: ${whenText(draft.remindAt)}` : 'Remind me if no reply'}
              onClick={() => (draft.remindAt ? (draft.remindAt = null) : setPicking('remind'))}>
              <Icon name="bell" size={19} />
            </button>
          )}
          <span className="mail-save muted" aria-live="polite">{SAVE_TEXT[saveState]}</span>
          <IconButton icon="trash" label="Discard" onClick={() => void discard()} />
        </footer>
      </section>
      {picking && <WhenDialog kind={picking} open onClose={() => setPicking(null)} onPick={(at) => void picked(at)} />}
      {shares}
      {immich && <Suspense fallback={null}><ImmichPicker action="Attach" onClose={() => setImmich(false)} onPick={(list) => {
        setImmich(false)
        addLocalFiles(draft.attachments, list, draft.account)
      }} /></Suspense>}
      {files && <FilePicker onClose={() => setFiles(false)} onPick={(list, mode) => {
        setFiles(false)
        attach(list, mode)
      }} />}
    </div>
  )
}
