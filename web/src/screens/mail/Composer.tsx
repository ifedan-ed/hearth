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
import { DropOverlay } from '../../ui/dropzone'
import { Icon } from '../../ui/icons'
import { captureDrop } from '../files/dropcapture'
import { Button, IconButton } from '../../ui/ui'
import { addHearthFiles, addLocalFiles, addPicture, attachCap, attachLimits, bringPictures, linkTooBig, retry, switchMode } from './core/attachments'
import { takeAddresses } from './core/address'
import { composer, draftSaver, isEmpty, sendLater, sendWithUndo } from './core/composer'
import { fileSize } from './core/format'
import { allIdentities, discardDraft, identityFor } from './core/outgoing'
import { useMailVersion } from './core/reactive'
import { signatureFor } from './core/signatures'
import { account, errorText, isGroup, state } from './core/state'
import { showError } from './core/toast'
import { whenText } from './core/when'
import { Editor, type EditorHandle } from './editor/Editor'
import { FilePicker } from './FilePicker'
import type { Layout } from './Mail'
import { AccountDot, AttachmentChip, LinksNote, useShareGate, WhenDialog } from './parts'
import { Recipients } from './Recipients'
import { takeFiles } from '../../lib/handover'
import '../../ui/shared.css'

const ImmichPicker = lazy(() => import('../immich/Picker').then((m) => ({ default: m.ImmichPicker })))
import './composer.css'

const AUTOSAVE_MS = 3000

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
  const unsaved = useRef(false)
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

  // From: every identity of every account, grouped when there are several.
  const groups = new Map<string, { label: string, options: { value: string, label: string }[] }>()
  for (const { acct, identity } of allIdentities()) {
    const g = groups.get(acct) ?? { label: account(acct)?.username ?? acct, options: [] }
    g.options.push({ value: `${acct}|${identity.id}`, label: identity.name ? `${identity.name} <${identity.email}>` : identity.email })
    groups.set(acct, g)
  }
  const fromCount = [...groups.values()].reduce((n, g) => n + g.options.length, 0)
  const fromValue = `${draft.account}|${identityFor(draft.account, draft.identityId)?.id ?? ''}`
  const setFrom = (value: string) => {
    const [acct, identityId] = value.split('|')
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
  const saver = useRef(draftSaver(draft, () => bringPictures(draft.attachments, draft.html, draft.account), (now) => {
    unsaved.current = now === 'failed'
    setSaveState(now)
  })).current
  const persist = () => { flush(); return saver.save() }
  // Another message took this one's place before it was closed: what was
  // written since the last save goes to Drafts. (A layout effect: the
  // editor is still there to be read.)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useLayoutEffect(() => () => { if (unsaved.current && !settled.current) void persist() }, [])
  // Leave the screen, unless another message has it by now.
  const leave = () => {
    settled.current = true
    if (composer.draft === draft) composer.open = false
  }
  // Everything a save writes, but the text, which `edits` counts.
  const fields = JSON.stringify([draft.to, draft.cc, draft.bcc, draft.subject, draft.account, draft.identityId, draft.attachments.map((a) => a.state + a.mode), edits])
  const opened = useRef(fields)
  useEffect(() => {
    if (fields !== opened.current) unsaved.current = true
    clearTimeout(timer.current)
    timer.current = setTimeout(() => void persist(), AUTOSAVE_MS)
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
    leave()
  }
  const discard = async () => {
    clearTimeout(timer.current)
    await saver.settled()
    try { await discardDraft(draft) } catch (e) { showError(errorText(e)) }
    leave()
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
      if (draft.attachments.some((a) => a.state === 'error')) return false
      await persist()
      return true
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
      if (!(await prepare())) return
      settled.current = true
      if (at) await sendLater(draft, answering, at)
      else sendWithUndo(draft, answering)
    })
  }
  const picked = async (at: Date) => {
    const kind = picking
    setPicking(null)
    if (kind === 'remind') draft.remindAt = at.getTime()
    else await send(at)
  }
  // Open in a window of its own: saved first, then opened there by its
  // reference; this one closes, the mail beside it stays.
  const popOut = async () => {
    flush()
    if (isEmpty(draft)) {
      leave()
      window.open('/mail/compose?window=1', '_blank', 'popup,width=900,height=800')
      return
    }
    const kept = await persist()
    const d = draft
    if (!kept || !d.savedId || !d.savedAccount) {
      showError('The draft could not be saved, so it stays here.')
      return
    }
    window.open(`/mail/compose?window=1&draft=${encodeURIComponent(`${d.savedAccount}:${d.savedId}`)}`, '_blank', 'popup,width=900,height=800')
    leave()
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
  // Files another screen sent here (a photo from Photos).
  useEffect(() => {
    const given = takeFiles()
    if (given.length) addLocalFiles(draft.attachments, given, draft.account)
  }, [])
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
          {fromCount > 1 && (
            <label className="mail-from"><span>From</span>
              {/* Which mailbox it leaves from, in that mailbox's colour. */}
              {groups.size > 1 && account(draft.account) && <AccountDot colour={account(draft.account)!.colour} />}
              <select aria-label="From" value={fromValue} onChange={(e) => setFrom(e.target.value)}>
                {groups.size > 1
                  ? [...groups.values()].map((g) => <optgroup key={g.label} label={g.label}>{g.options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}</optgroup>)
                  : [...groups.values()][0]?.options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
              </select>
            </label>
          )}
          <div className="mail-to-line">
            <Recipients label="To" value={draft.to} typed={typed} onChange={(v) => { draft.to = v }} autoFocus={draft.to.length === 0} />
            {!showCc && <button type="button" className="mail-link" onClick={() => setShowCc(true)}>Cc Bcc</button>}
          </div>
          {showCc && <Recipients label="Cc" value={draft.cc} typed={typed} onChange={(v) => { draft.cc = v }} />}
          {showCc && <Recipients label="Bcc" value={draft.bcc} typed={typed} onChange={(v) => { draft.bcc = v }} />}
          <input className="mail-subject" aria-label="Subject" placeholder="Subject" autoComplete="off" value={draft.subject} onChange={(e) => { draft.subject = e.target.value }} />
        </div>
        <Editor ref={editor} initial={draft.html} defaults={defaults} label="Message" focusStart={draft.to.length > 0}
          onChange={() => setEdits((n) => n + 1)}
          onPicture={async (source) => addPicture(draft.attachments, source, draft.account)}
          tools={(ed) => <DictateButton target={{ current: ed.view.dom as HTMLElement }} makeTarget={() => new EditorTarget(ed)} />} />
        {chips.length > 0 && (
          <ul className="mail-chips">
            {chips.map((a) => <AttachmentChip key={a.key} a={a} onSwitch={() => switchMode(a, draft.account, draft.attachments)} onRetry={() => retry(a, draft.account)} onRemove={() => remove(a.key)} />)}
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
          <span className="mail-save muted" aria-live="polite">{saveState === 'saving' ? 'Saving' : saveState === 'saved' ? 'Draft saved' : saveState === 'failed' ? 'Draft not saved' : ''}</span>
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
        addHearthFiles(draft.attachments, list.map((f) => ({ path: f.path, basename: f.name, size: f.size, mime: f.mime })), mode, draft.account)
      }} />}
    </div>
  )
}
