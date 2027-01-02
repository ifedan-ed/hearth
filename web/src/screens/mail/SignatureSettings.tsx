// Mail settings, Signatures (/mail/settings/signatures): one signature per
// sending address, written in the composer's own editor (fonts, colours,
// links, tables, a picture from the device or from Files), with when it
// is added (new messages; replies and forwards) and where in an answer
// (above or below the quoted message). Loaded on its own, with the
// editor, only when this page opens.
//
// Pictures are stored in Hearth (POST /mail/signature-pictures), scaled
// down first to the size a signature shows them at, and every message
// carries them as inline parts (core/attachments.ts bringPictures).
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { navigate } from '../../lib/router'
import { ask, Button } from '../../ui/ui'
import { urls as filesUrls } from '../files/fapi'
import * as nc from './core/api'
import { pictureBlob } from './core/html'
import { allIdentities } from './core/outgoing'
import { useMailVersion } from './core/reactive'
import { savedSignature, serverSignatureHtml } from './core/signatures'
import { connOf, errorText, state } from './core/state'
import { showSuccess } from './core/toast'
import { Editor, type EditorHandle, type PictureSource } from './editor/Editor'

/** The widest a signature picture is kept: twice a logo's usual 300 px, for sharp screens. */
const PICTURE_WIDTH = 600

/**
 * A picture made small enough for a signature: wider ones are scaled to
 * PICTURE_WIDTH (as PNG, or JPEG for photographs); small ones are kept
 * as they are, so a GIF keeps its frames.
 */
async function shrink(blob: Blob): Promise<Blob> {
  const bitmap = await createImageBitmap(blob)
  if (bitmap.width <= PICTURE_WIDTH && blob.size <= 512 * 1024) return blob
  const scale = Math.min(1, PICTURE_WIDTH / bitmap.width)
  const canvas = document.createElement('canvas')
  canvas.width = Math.round(bitmap.width * scale)
  canvas.height = Math.round(bitmap.height * scale)
  canvas.getContext('2d')!.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
  const type = blob.type === 'image/jpeg' ? 'image/jpeg' : 'image/png'
  return new Promise((done, fail) => canvas.toBlob((b) => (b ? done(b) : fail(new Error('The picture could not be read.'))), type, 0.88))
}

/** Store a picked picture in Hearth; its address. */
async function storePicture(source: PictureSource): Promise<string> {
  const blob = 'file' in source ? source.file : await pictureBlob(filesUrls.content(source.path))
  return nc.addSignaturePicture(await shrink(blob))
}

export default function SignatureSettings() {
  useMailVersion()
  const ids = allIdentities()
  const [which, setWhich] = useState(() => ids[0] ? `${ids[0].acct}|${ids[0].identity.email.toLowerCase()}` : '')
  const [acct, email] = which.split('|')
  const saved = acct ? savedSignature(acct, email) : null
  const identity = ids.find((x) => x.acct === acct && x.identity.email.toLowerCase() === email)?.identity
  const [form, setForm] = useState({ onNew: true, onReply: true, position: 'above' as 'above' | 'below' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const editor = useRef<EditorHandle>(null)
  const changed = useRef(false)
  useEffect(() => {
    changed.current = false
    setForm({ onNew: saved?.onNew ?? true, onReply: saved?.onReply ?? true, position: saved?.position ?? 'above' })
    setError('')
    // A new address chosen: its own choices.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [which])

  if (!ids.length) return <section className="mail-settings-section"><p className="muted">No mailbox to send from</p></section>

  const save = async (e: FormEvent) => {
    e.preventDefault()
    const v = editor.current?.value()
    if (!v) return
    setBusy(true)
    setError('')
    changed.current = false
    try {
      // An editor with no words and no picture is no signature.
      const html = v.text.trim() || /<img /.test(v.html) ? v.html : ''
      const sig = await nc.saveSignature({ account: Number(connOf(acct)), email, html, ...form })
      state.signatures = [...state.signatures.filter((s) => !(String(s.account) === connOf(acct) && s.email === email)), sig]
      showSuccess('Signature saved')
    } catch (err) {
      changed.current = true
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  const decide = (part: Partial<typeof form>) => {
    changed.current = true
    setForm({ ...form, ...part })
  }
  const choose = async (address: string) => {
    if (!changed.current || await ask('Discard your changes?', 'Discard')) setWhich(address)
  }

  return (
    <form className="mail-settings-section stack mail-signature-form" onSubmit={save}>
      {ids.length > 1 && (
        <div className="field">
          <label htmlFor="mail-sig-from">Address</label>
          <select id="mail-sig-from" value={which} onChange={(e) => void choose(e.target.value)}>
            {ids.map(({ acct: a, identity: i }) => (
              <option key={`${a}|${i.id}`} value={`${a}|${i.email.toLowerCase()}`}>
                {i.name ? `${i.name} <${i.email}>` : i.email}
              </option>
            ))}
          </select>
        </div>
      )}
      {/* Keyed by the address: each has its own text. Its server's own
          signature is the start until one is saved here. */}
      <Editor key={which} ref={editor} kind="signature" label="Signature" initial={saved ? saved.html : identity ? serverSignatureHtml(identity) : ''}
        defaults={{ font: state.composeFont, size: state.composeSize }} onChange={() => { changed.current = true }}
        onPicture={async (source) => {
          try {
            return await storePicture(source)
          } catch (err) {
            setError(errorText(err))
            return null
          }
        }} />
      <div className="mail-set-row">
        <span className="mail-set-text"><span className="mail-set-name">New messages</span></span>
        <button type="button" role="switch" className="switch" aria-checked={form.onNew} aria-label="Add to new messages" onClick={() => decide({ onNew: !form.onNew })}><span /></button>
      </div>
      <div className="mail-set-row">
        <span className="mail-set-text"><span className="mail-set-name">Replies and forwards</span></span>
        <button type="button" role="switch" className="switch" aria-checked={form.onReply} aria-label="Add to replies and forwards" onClick={() => decide({ onReply: !form.onReply })}><span /></button>
      </div>
      <div className="field">
        <label htmlFor="mail-sig-position">In replies</label>
        <select id="mail-sig-position" value={form.position} disabled={!form.onReply} onChange={(e) => decide({ position: e.target.value as 'above' | 'below' })}>
          <option value="above">Above the quoted message</option>
          <option value="below">Below the quoted message</option>
        </select>
      </div>
      {error && <p className="error-text" role="alert">{error}</p>}
      <div className="actions">
        <Button kind="ghost" type="button" onClick={() => navigate('/mail/settings', true)}>Cancel</Button>
        <Button kind="primary" type="submit" busy={busy}>Save</Button>
      </div>
    </form>
  )
}
