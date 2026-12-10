// Requesting signatures: who signs (Hearth people by username, anyone by
// email), in which order, a message, when it closes and how often to
// remind; then each signer's fields placed on the pages (signature,
// initials, date, name, text). Sending adds the fields to the document
// and mails the first signers their links.
//
// The fields start where the document's analysis found places to sign,
// date, initial or name (internal/pdfneeds), and at the document's own
// empty signature fields: given to the signers when the layout says
// whose they are (as many parties or signature blocks as signers; a
// table's rows one to each signer in order), otherwise unassigned:
// grey, dashed and labelled so, and not sent. A click on any field opens
// a menu of the signers, each in their colour, to give it to one; a
// field shows its signer's name in their colour. Each can be moved
// (never onto another field), resized or removed before sending. Send
// waits until every signer has a signature field, and says who has not.
import { useEffect, useState } from 'react'
import { useData } from '../../lib/data'
import { navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, IconButton, Loading, Page, useAction } from '../../ui/ui'
import { RowMenu } from '../../ui/rowmenu'
import { urls } from '../files/fapi'
import { PdfPages } from './PdfPages'
import { PdfPicker } from './Picker'
import { fieldWords, fileRef, sapi, type Box, type FieldKind } from './sapi'
import { autoFields, needsApi, type Needs } from '../pdf/needs'
import type { Rules } from '../pdf/rules'
import { blankSigner, fieldSize, PickedField, placeAt, signerBody, signerComplete, signerLabel, SignerFields, type SignerRow } from './SignerForm'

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

// signer is -1 for a field found in the document that nobody has yet
// (unassigned: drawn grey and dashed, and not sent); role is the party
// the layout named for it ("Tenant"); auto: placed from the analysis and
// not changed since (it follows the number of signers). rules: a text
// field's rules (RequestRules), sent with the request. field: the
// document's own signature field it stands at, which it replaces.
type Placed = { signer: number; kind: FieldKind; box: Box; label: string; role?: string; auto?: boolean; rules?: Rules; field?: string }

// overlapping says whether box b shares room with another field on its
// page (half a point or more each way): fields are never stacked.
const overlapping = (b: Box, others: Placed[]) =>
  others.some((o) => o.box.page === b.page && Math.min(b.x + b.w, o.box.x + o.box.w) - Math.max(b.x, o.box.x) > 0.5 && Math.min(b.y + b.h, o.box.y + o.box.h) - Math.max(b.y, o.box.y) > 0.5)

// names writes "Ada", "Ada and Bo", "Ada, Bo and Cy".
const names = (ns: string[]) => (ns.length < 2 ? ns.join('') : `${ns.slice(0, -1).join(', ')} and ${ns[ns.length - 1]}`)

function Compose({ file }: { file: number }) {
  const ref = useData(() => fileRef(file), [file])
  const [signers, setSigners] = useState<SignerRow[]>([blankSigner()])
  const [ordered, setOrdered] = useState(true)
  const [message, setMessage] = useState('')
  const [expires, setExpires] = useState(30)
  const [remind, setRemind] = useState(3)
  const [fields, setFields] = useState<Placed[]>([])
  const [who, setWho] = useState(0)
  const [kind, setKind] = useState<FieldKind>('signature')
  const [found, setFound] = useState<Needs | null>(null)
  const [picked, setPicked] = useState<number | null>(null)
  // menu: the field whose signer menu is open, and where (the window's pixels).
  const [menu, setMenu] = useState<{ i: number; at: { x: number; y: number } } | null>(null)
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
  const remove = (i: number) => { setFields(fields.filter((_, j) => j !== i)); setPicked(null) }

  const label = (i: number) => signerLabel(signers[i], i + 1)
  const send = useAction(async () => {
    const r = await sapi.create({
      fileId: file, ordered, message: message.trim() || undefined, expiresDays: expires, remindDays: remind,
      signers: signers.map(signerBody),
      // Unassigned places are suggestions nobody took: they are not sent.
      fields: fields.filter((f) => f.signer >= 0).map((f) => ({ signer: f.signer, kind: f.kind, box: f.box, label: f.label || undefined, rules: f.kind === 'text' ? f.rules : undefined, field: f.field })),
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
    if (who === i) setWho(j)
    else if (who === j) setWho(i)
  }
  // A press on the page places the chosen kind for the chosen signer,
  // centred on the press; where that would cover another field, nothing
  // is placed (the press was on or against that field).
  const place = (page: number, x: number, y: number, s: { w: number; h: number }) => {
    const box = placeAt(kind, page, x, y, s)
    if (overlapping(box, fields)) return
    setFields([...fields, { signer: who, kind, label: kind === 'text' ? 'Text' : '', box }])
  }
  const counts = signers.map((_, i) => fields.filter((f) => f.signer === i).length)
  const missing = signers.map((_, i) => i).filter((i) => !fields.some((f) => f.signer === i && f.kind === 'signature'))
  const unassigned = fields.filter((f) => f.signer < 0).length
  const sel = picked !== null ? fields[picked] : undefined
  const incomplete = !signers.every(signerComplete)
  const nobody = signers.every((s) => s.placeholder)
  const colour = (i: number) => (i < 0 ? 'unassigned' : `signer-${i % 6}`)

  if (ref.error) return <Page title="Request signatures"><ErrorText error={ref.error} /></Page>
  if (!ref.data) return <Loading />
  const open = menu !== null ? fields[menu.i] : undefined
  return (
    <Page title={`Request signatures: ${ref.data.name}`}>
      <div className="sign-work sign-compose">
        <aside className="sign-panel stack" aria-label="Request">
          <h2>Signers</h2>
          <ol className="sign-signer-edit">
            {signers.map((s, i) => (
              <li key={i} className={colour(i)}>
                <div className="row between">
                  <span className="sign-signer-head">
                    <strong>{i + 1}.</strong>
                    <span className="sign-count" data-testid={`fields-of-${i + 1}`}>{counts[i] === 1 ? '1 field' : `${counts[i]} fields`}</span>
                  </span>
                  <span className="row">
                    {ordered && <IconButton icon="arrowUp" label="Earlier" disabled={i === 0} onClick={() => move(i, -1)} />}
                    {ordered && <IconButton icon="arrowDown" label="Later" disabled={i === signers.length - 1} onClick={() => move(i, 1)} />}
                    <IconButton icon="trash" label={`Remove signer ${i + 1}`} disabled={signers.length === 1} onClick={() => removeSigner(i)} />
                  </span>
                </div>
                <SignerFields row={s} n={i + 1} canWait onChange={(patch) => set(i, patch)} />
              </li>
            ))}
          </ol>
          <Button icon="plus" disabled={signers.length >= 20} onClick={() => setSigners([...signers, blankSigner()])}>Add a signer</Button>
          <label className="sign-radio"><input type="checkbox" checked={ordered} onChange={(e) => setOrdered(e.target.checked)} /><span>Sign one after another, in this order</span></label>
          <label className="field"><span>Message</span><textarea rows={3} maxLength={4000} value={message} onChange={(e) => setMessage(e.target.value)} /></label>
          <div className="field-pair">
            <Field label="Closes after (days)" type="number" min={0} max={365} value={expires} onChange={(e) => setExpires(Number(e.target.value))} />
            <Field label="Remind every (days)" type="number" min={0} max={60} value={remind} onChange={(e) => setRemind(Number(e.target.value))} />
          </div>
          <h2>Fields</h2>
          {/* The one line of instruction on this screen (Maintainer,
              2026-12-10: how to add a field was not to be found). */}
          <p className="sign-hint">Pick a person and a field, then click on the page. Click a box to choose who signs it.</p>
          <div className="sign-who" role="radiogroup" aria-label="For">
            {signers.map((_, i) => (
              <button key={i} type="button" role="radio" aria-checked={who === i} className={`sign-who-chip ${colour(i)}`} onClick={() => setWho(i)}>
                <span className="sign-dot" aria-hidden />{label(i)}
              </button>
            ))}
          </div>
          <div className="segmented sign-kinds" role="radiogroup" aria-label="Field">
            {(Object.keys(fieldWords) as FieldKind[]).map((k) => (
              <button key={k} type="button" role="radio" aria-checked={kind === k} onClick={() => setKind(k)}>{fieldWords[k]}</button>
            ))}
          </div>
          {sel && picked !== null && sel.kind === 'text' && (
            <PickedField kind={sel.kind} role={sel.role} label={sel.label} rules={sel.rules} pick={picked}
              onChange={(patch) => change(picked, patch)} onRemove={() => remove(picked)} />
          )}
          {unassigned > 0 && <p className="muted">{unassigned === 1 ? '1 place is unassigned and' : `${unassigned} places are unassigned and`} will not be sent.</p>}
          {missing.length > 0 && <p className="sign-missing" role="status">{names(missing.map(label))} {missing.length === 1 ? 'still needs' : 'still need'} a signature field.</p>}
          {nobody && <p className="muted">Name at least one signer.</p>}
          <ErrorText error={send.error} />
          <Button kind="primary" busy={send.busy} disabled={missing.length > 0 || incomplete || nobody} onClick={() => void send.run()}>Send</Button>
        </aside>
        {/* The chosen kind's ghost, in the chosen signer's colour, shows
            where a press puts it and whose it is. */}
        <PdfPages url={urls.content(ref.data.path)} placing onPlace={place}
          ghost={{ w: fieldSize[kind][0], h: fieldSize[kind][1], className: colour(who), children: <span className="sign-box-text">{label(who)}<span className="sign-box-kind"> · {fieldWords[kind]}</span></span> }}
          placed={fields.map((f, i) => ({
            key: String(i), box: f.box, className: colour(f.signer) + (picked === i ? ' picked' : ''),
            title: `${fieldWords[f.kind]}: ${f.signer < 0 ? 'unassigned' : label(f.signer)}${f.role ? ` (${f.role})` : ''}`,
            // Dragged, a field keeps clear of the others: it stays where
            // it last fitted until the pointer reaches free room.
            onMove: (b) => { if (!overlapping(b, fields.filter((_, j) => j !== i))) change(i, { box: b }) },
            onSelect: (at) => { setPicked(i); setMenu({ i, at }) },
            children: <>
              <span className="sign-box-text">{f.signer < 0 ? 'Unassigned' : label(f.signer)}<span className="sign-box-kind"> · {fieldWords[f.kind]}</span></span>
              <button className="sign-box-x" aria-label={`Remove ${fieldWords[f.kind]} for ${f.signer < 0 ? 'nobody' : label(f.signer)}`} onClick={() => remove(i)}>×</button>
            </>,
          }))} />
      </div>
      {menu && open && (
        <RowMenu at={menu.at} close={() => setMenu(null)} actions={[
          ...signers.map((_, i) => ({ label: label(i), swatch: colour(i), checked: open.signer === i, run: () => { change(menu.i, { signer: i }); setWho(i) } })),
          { label: 'Unassigned', swatch: 'unassigned', checked: open.signer < 0, run: () => change(menu.i, { signer: -1 }) },
          'sep',
          { label: 'Remove', icon: 'trash', danger: true, run: () => remove(menu.i) },
        ]} />
      )}
    </Page>
  )
}
