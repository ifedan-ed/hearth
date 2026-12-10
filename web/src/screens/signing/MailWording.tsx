// Mail wording (Administration, Signing): each signing mail's subject and
// heading as the admins want them, Hearth's own shown as the placeholder
// of an empty field. The mail is previewed below with sample values: its
// subject from POST /admin/signing/mail-preview (which also refuses a
// placeholder not on the list), and the mail itself in a frame that loads
// GET /admin/signing/mail-preview, the server's own HTML under a policy
// of its own (no script, inline styles only), so what is shown is what is
// mailed. (The page cannot write the HTML in itself: its own policy and
// Trusted Types forbid it.) The preview is to be read, not used: the
// server leaves the links out of that page (the button and the address
// are drawn, but lead nowhere and take no focus), the frame's sandbox
// allows nothing, and the frame is no stop for Tab; a screen reader
// still reads it, as "Mail preview". Saved with the page's Save.
import { useEffect, useState } from 'react'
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
  // What the preview shows: the subject, and the frame's address, both
  // set only once the server took the wording (as typing rests).
  const [preview, setPreview] = useState<{ subject: string; src: string } | null>(null)
  const [bad, setBad] = useState('')
  // The preview follows the typing, a moment after it rests.
  useEffect(() => {
    let gone = false
    const t = setTimeout(() => {
      sapi.previewMail(kind, w).then((p) => {
        if (gone) return
        setPreview({ subject: p.subject, src: `/api/v1/admin/signing/mail-preview?${new URLSearchParams({ kind, subject: w.subject, heading: w.heading })}` })
        setBad('')
      }, (e) => { if (!gone) setBad(e instanceof Error ? e.message : String(e)) })
    }, 300)
    return () => { gone = true; clearTimeout(t) }
  }, [kind, w.subject, w.heading])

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
          <iframe src={preview.src} title="Mail preview" sandbox="" tabIndex={-1} />
        </div>
      )}
    </div>
  )
}
