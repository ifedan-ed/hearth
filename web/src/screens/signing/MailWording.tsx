// Mail wording (Administration, Signing): each signing mail's subject and
// heading as the admins want them, Hearth's own shown as the placeholder
// of an empty field. The mail is previewed below with sample values, as
// the server renders it (POST /admin/signing/mail-preview), in the mail
// reader's own frame (/mail-frame: no script, its own policy), so the
// preview is the HTML that is sent. Saved with the page's Save.
import { useEffect, useRef, useState } from 'react'
import { prepareHtml, fillFrame } from '../mail/core/html'
import { sapi, type MailKind, type SigningSettings } from './sapi'

type Wording = NonNullable<SigningSettings['settings']['mailWording']>

type Props = {
  mails: SigningSettings['mails']
  placeholders: string[]
  value: Wording
  onChange: (w: Wording) => void
}

export function MailWording({ mails, placeholders, value, onChange }: Props) {
  const [kind, setKind] = useState<MailKind>(mails[0].kind)
  const mail = mails.find((m) => m.kind === kind)!
  const w = value[kind] ?? { subject: '', heading: '' }
  const set = (patch: Partial<typeof w>) => onChange({ ...value, [kind]: { ...w, ...patch } })
  const [preview, setPreview] = useState<{ subject: string; html: string } | null>(null)
  const [bad, setBad] = useState('')
  // The preview follows the typing, a moment after it rests.
  useEffect(() => {
    let gone = false
    const t = setTimeout(() => {
      sapi.previewMail(kind, w).then((p) => { if (!gone) { setPreview(p); setBad('') } }, (e) => { if (!gone) setBad(e instanceof Error ? e.message : String(e)) })
    }, 300)
    return () => { gone = true; clearTimeout(t) }
  }, [kind, w.subject, w.heading])
  const frame = useRef<HTMLIFrameElement>(null)
  const [height, setHeight] = useState(480)
  useEffect(() => {
    const el = frame.current
    if (!el || !preview) return
    const fill = () => {
      const doc = el.contentDocument
      if (!doc?.body) return
      fillFrame(doc, prepareHtml(preview.html), { text: '#242424', muted: '#616161', link: '#0b5c8a', border: '#e1dfdd', font: 'system-ui, sans-serif' })
      setHeight(Math.ceil(doc.documentElement.scrollHeight) + 2)
    }
    if (el.contentDocument?.readyState === 'complete' && el.contentDocument.body) fill()
    el.addEventListener('load', fill)
    return () => el.removeEventListener('load', fill)
  }, [preview])

  return (
    <div className="stack sign-mails">
      <label className="setting">
        <span className="setting-label"><strong>Mail</strong></span>
        <select value={kind} onChange={(e) => setKind(e.target.value as MailKind)}>
          {mails.map((m) => <option key={m.kind} value={m.kind}>{m.label}</option>)}
        </select>
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Subject</strong></span>
        <input value={w.subject} maxLength={200} placeholder={mail.default.subject} onChange={(e) => set({ subject: e.target.value })} />
      </label>
      <label className="setting">
        <span className="setting-label"><strong>Heading</strong></span>
        <input value={w.heading} maxLength={1000} placeholder={mail.default.heading} onChange={(e) => set({ heading: e.target.value })} />
      </label>
      <p className="muted small">Placeholders: {placeholders.map((p) => `{${p}}`).join(' ')}</p>
      {bad && <p className="field-error" role="alert">{bad}</p>}
      {preview && (
        <div className="sign-mail-preview" data-surface="card">
          <div className="sign-mail-subject"><span className="muted">Subject</span> {preview.subject}</div>
          <iframe ref={frame} src="/mail-frame" title="Mail preview" sandbox="allow-same-origin" style={{ height }} />
        </div>
      )}
    </div>
  )
}
