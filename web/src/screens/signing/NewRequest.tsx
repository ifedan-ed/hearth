// Requesting signatures: who signs (Hearth people by username, anyone by
// email), in which order, a message, when it closes and how often to
// remind; then each signer's fields placed on the pages (signature,
// initials, date, name, text). Sending adds the fields to the document
// and mails the first signers their links.
//
// The fields start where the document's analysis found places to sign,
// date, initial or name (internal/pdfneeds): given to the signers when
// the layout names as many parties (or has as many signature blocks) as
// there are signers, otherwise left for the sender to assign. Each can be
// moved, resized, given to another signer or removed before sending.
import { useEffect, useState } from 'react'
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, IconButton, Loading, Page, useAction } from '../../ui/ui'
import { urls } from '../files/fapi'
import { PdfPages } from './PdfPages'
import { PdfPicker } from './Picker'
import { currentBoot } from '../../lib/boot'
import { fieldWords, fileRef, sapi, verifyWords, type Box, type FieldKind } from './sapi'
import { autoFields, needsApi, type Needs } from '../pdf/needs'
import type { Rules } from '../pdf/rules'
import { RequestRules } from './RequestRules'

export default function NewRequest({ file }: { file: number }) {
  if (!file) {
    return (
      <Page title="Request signatures">
        <PdfPicker title="Choose the PDF to send for signing." onPick={(it) => navigate(`/pdf/signing/new?file=${it.id}`)} />
      </Page>
    )
  }
  return <Compose file={file} />
}

type Verify = 'link' | 'email_code' | 'account'
type SignerRow = { hearth: boolean; username: string; name: string; email: string; verify: Verify }
// signer is -1 for a field found in the document that nobody has yet;
// role is the party the layout named for it ("Tenant"); auto: placed from
// the analysis and not changed since (it follows the number of signers).
// rules: a text field's rules (RequestRules), sent with the request.
type Placed = { signer: number; kind: FieldKind; box: Box; label: string; role?: string; auto?: boolean; rules?: Rules }

// Field sizes in points, as each kind usually needs.
const size: Record<FieldKind, [number, number]> = { signature: [170, 50], initials: [60, 30], date: [110, 22], name: [160, 22], text: [160, 22] }

// Each signer's identity check starts as the strongest that works for
// them: a Hearth sign-in for an account, an email code for anyone else
// (when this server can send mail), else the link alone.
const firstCheck = (hearth: boolean): Verify => (hearth ? 'account' : currentBoot()?.pdf?.codes ? 'email_code' : 'link')
const blank = (): SignerRow => ({ hearth: false, username: '', name: '', email: '', verify: firstCheck(false) })

function Compose({ file }: { file: number }) {
  const ref = useData(() => fileRef(file), [file])
  const [signers, setSigners] = useState<SignerRow[]>([blank()])
  const [ordered, setOrdered] = useState(true)
  const [message, setMessage] = useState('')
  const [expires, setExpires] = useState(30)
  const [remind, setRemind] = useState(3)
  const [fields, setFields] = useState<Placed[]>([])
  const [who, setWho] = useState(0)
  const [kind, setKind] = useState<FieldKind>('signature')
  const [found, setFound] = useState<Needs | null>(null)
  const [picked, setPicked] = useState<number | null>(null)
  useUsable(ref.data !== null || ref.error !== null)
  // The document's places, once: an analysis that fails leaves placing by
  // hand, as before.
  useEffect(() => {
    let gone = false
    needsApi.get(file).then((n) => { if (!gone) setFound(n) }, () => {})
    return () => { gone = true }
  }, [file])
  // Fields from the analysis follow the number of signers while the
  // sender has not touched them.
  useEffect(() => {
    if (!found || fields.some((f) => !f.auto)) return
    setFields(autoFields(found, signers.length).map((f) => ({ ...f, auto: true })))
  }, [found, signers.length])
  const change = (i: number, patch: Partial<Placed>) => setFields(fields.map((f, j) => (j === i ? { ...f, ...patch, auto: false } : f)))

  const label = (i: number) => {
    const s = signers[i]
    return (s?.hearth ? s.username : s?.name) || `Signer ${i + 1}`
  }
  const send = useAction(async () => {
    const r = await sapi.create({
      fileId: file, ordered, message: message.trim() || undefined, expiresDays: expires, remindDays: remind,
      signers: signers.map((s) => (s.hearth ? { username: s.username.trim(), verify: s.verify } : { name: s.name.trim(), email: s.email.trim(), verify: s.verify })),
      fields: fields.map((f) => ({ signer: f.signer, kind: f.kind, box: f.box, label: f.label || undefined, rules: f.kind === 'text' ? f.rules : undefined })),
    })
    navigate(`/pdf/signing/requests/${r.id}`)
  })
  const set = (i: number, patch: Partial<SignerRow>) => setSigners(signers.map((s, j) => (j === i ? { ...s, ...patch } : s)))
  const removeSigner = (i: number) => {
    setSigners(signers.filter((_, j) => j !== i))
    setFields(fields.filter((f) => f.signer !== i).map((f) => (f.signer > i ? { ...f, signer: f.signer - 1 } : f)))
    setPicked(null)
    setWho(0)
  }
  const move = (i: number, d: -1 | 1) => {
    const j = i + d
    if (j < 0 || j >= signers.length) return
    const next = [...signers]
    ;[next[i], next[j]] = [next[j], next[i]]
    setSigners(next)
    setFields(fields.map((f) => (f.signer === i ? { ...f, signer: j } : f.signer === j ? { ...f, signer: i } : f)))
  }
  const place = (page: number, x: number, y: number, s: { w: number; h: number }) => {
    const [w, h] = size[kind]
    setFields([...fields, { signer: who, kind, label: kind === 'text' ? 'Text' : '', box: { page, x: Math.max(0, Math.min(s.w - w, x - w / 2)), y: Math.max(0, Math.min(s.h - h, y - h / 2)), w, h } }])
  }
  const missing = signers.findIndex((_, i) => !fields.some((f) => f.signer === i && f.kind === 'signature'))
  const unassigned = fields.filter((f) => f.signer < 0).length
  const sel = picked !== null ? fields[picked] : undefined
  const incomplete = signers.some((s) => (s.hearth ? !s.username.trim() : !s.name.trim() || !/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(s.email.trim())))

  if (ref.error) return <Page title="Request signatures"><ErrorText error={ref.error} /></Page>
  if (!ref.data) return <Loading />
  return (
    <Page title={`Request signatures: ${ref.data.name}`}>
      <div className="sign-work">
        <aside className="sign-panel stack" aria-label="Request">
          <h2>Signers</h2>
          <ol className="sign-signer-edit">
            {signers.map((s, i) => (
              <li key={i} className={`signer-${i % 6}`}>
                <div className="row between">
                  <strong>{i + 1}.</strong>
                  <span className="row">
                    {ordered && <IconButton icon="arrowUp" label="Earlier" disabled={i === 0} onClick={() => move(i, -1)} />}
                    {ordered && <IconButton icon="arrowDown" label="Later" disabled={i === signers.length - 1} onClick={() => move(i, 1)} />}
                    <IconButton icon="trash" label={`Remove signer ${i + 1}`} disabled={signers.length === 1} onClick={() => removeSigner(i)} />
                  </span>
                </div>
                <label className="sign-radio"><input type="checkbox" checked={s.hearth} onChange={(e) => set(i, { hearth: e.target.checked, verify: firstCheck(e.target.checked) })} /><span>Has a Hearth account</span></label>
                {s.hearth
                  ? <Field label="Username" value={s.username} onChange={(e) => set(i, { username: e.target.value })} />
                  : <>
                    <Field label="Name" value={s.name} onChange={(e) => set(i, { name: e.target.value })} />
                    <Field label="Email" type="email" value={s.email} onChange={(e) => set(i, { email: e.target.value })} />
                  </>}
                <label className="field"><span>Identity check</span>
                  <select aria-label={`Identity check for signer ${i + 1}`} value={s.verify} onChange={(e) => set(i, { verify: e.target.value as Verify })}>
                    {(['email_code', 'account', 'link'] as Verify[])
                      .filter((v) => (v === 'account' ? s.hearth : v === 'email_code' ? !!currentBoot()?.pdf?.codes : true))
                      .map((v) => <option key={v} value={v}>{verifyWords[v]}</option>)}
                  </select>
                </label>
              </li>
            ))}
          </ol>
          <Button icon="plus" disabled={signers.length >= 20} onClick={() => setSigners([...signers, blank()])}>Add a signer</Button>
          <label className="sign-radio"><input type="checkbox" checked={ordered} onChange={(e) => setOrdered(e.target.checked)} /><span>Sign one after another, in this order</span></label>
          <label className="field"><span>Message</span><textarea rows={3} maxLength={4000} value={message} onChange={(e) => setMessage(e.target.value)} /></label>
          <div className="field-pair">
            <Field label="Closes after (days)" type="number" min={0} max={365} value={expires} onChange={(e) => setExpires(Number(e.target.value))} />
            <Field label="Remind every (days)" type="number" min={0} max={60} value={remind} onChange={(e) => setRemind(Number(e.target.value))} />
          </div>
          <h2>Fields</h2>
          <div className="field-pair">
            <label className="field"><span>For</span>
              <select aria-label="For" value={who} onChange={(e) => setWho(Number(e.target.value))}>{signers.map((_, i) => <option key={i} value={i}>{i + 1}. {label(i)}</option>)}</select>
            </label>
            <label className="field"><span>Field</span>
              <select aria-label="Field" value={kind} onChange={(e) => setKind(e.target.value as FieldKind)}>{(Object.keys(fieldWords) as FieldKind[]).map((k) => <option key={k} value={k}>{fieldWords[k]}</option>)}</select>
            </label>
          </div>
          <p className="muted">{fields.length} placed.</p>
          {sel && picked !== null && (
            <div className="sign-picked stack" aria-label="Selected field">
              <div className="field-pair">
                <label className="field"><span>{fieldWords[sel.kind]}{sel.role ? ` · ${sel.role}` : ''}</span>
                  <select aria-label="Field for" value={sel.signer} onChange={(e) => change(picked, { signer: Number(e.target.value) })}>
                    {sel.signer < 0 && <option value={-1}>Choose a signer</option>}
                    {signers.map((_, i) => <option key={i} value={i}>{i + 1}. {label(i)}</option>)}
                  </select>
                </label>
                <Button icon="trash" onClick={() => { setFields(fields.filter((_, j) => j !== picked)); setPicked(null) }}>Remove</Button>
              </div>
              {sel.kind === 'text' && (
                <>
                  <Field label="Name" value={sel.label} maxLength={100} onChange={(e) => change(picked, { label: e.target.value })} />
                  <RequestRules key={picked} rules={sel.rules} onChange={(rules) => change(picked, { rules })} />
                </>
              )}
            </div>
          )}
          {unassigned > 0 && <p className="muted">{unassigned === 1 ? '1 field has' : `${unassigned} fields have`} no signer yet.</p>}
          {missing >= 0 && <p className="muted">{label(missing)} still needs a signature field.</p>}
          <ErrorText error={send.error} />
          <Button kind="primary" busy={send.busy} disabled={missing >= 0 || incomplete || unassigned > 0} onClick={() => void send.run()}>Send</Button>
        </aside>
        {/* The chosen kind's ghost shows where a press puts it: no sentence says so. */}
        <PdfPages url={urls.content(ref.data.path)} placing onPlace={place}
          ghost={{ w: size[kind][0], h: size[kind][1], children: <span>{fieldWords[kind]}</span> }}
          placed={fields.map((f, i) => ({
            key: String(i), box: f.box, className: (f.signer < 0 ? 'unassigned' : `signer-${f.signer % 6}`) + (picked === i ? ' picked' : ''),
            title: f.signer < 0 ? `${fieldWords[f.kind]}, no signer yet` : `${fieldWords[f.kind]} for ${label(f.signer)}`,
            onMove: (b) => change(i, { box: b }), onSelect: () => setPicked(i),
            children: <>
              <span>{fieldWords[f.kind]} · {f.signer < 0 ? '?' : f.signer + 1}{f.role ? ` · ${f.role}` : ''}</span>
              <button className="sign-box-x" aria-label={`Remove ${fieldWords[f.kind]} for ${f.signer < 0 ? 'nobody' : label(f.signer)}`} onClick={() => { setFields(fields.filter((_, j) => j !== i)); setPicked(null) }}>×</button>
            </>,
          }))} />
      </div>
    </Page>
  )
}
