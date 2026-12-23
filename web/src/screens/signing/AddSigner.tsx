// Add signer: a signer added to a request already sent (a co-author who
// joins late), from the request under Signing > Sent (one known when
// sending can instead be a placeholder, named later on the request). The same signer
// form as Request signatures, their place in the order when the request
// is signed one after another (never before someone whose turn has
// come), then their fields placed on the document as it stands, the
// other signers' fields shown where they are. Once someone has signed,
// only signature fields can be added (internal/signing addsigner.go: a
// new text field would count as a change to what they signed).
import { useState, type ReactNode } from 'react'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { NoAccess } from '../../shell/noaccess'
import { Button, ErrorText, Loading, Page, toast, useAction } from '../../ui/ui'
import type { Rules } from '../pdf/rules'
import { PdfPages } from './PdfPages'
import { fieldWords, requestDocURL, sapi, type Box, type FieldKind, type Request } from './sapi'
import { blankSigner, fieldSize, PickedField, placeAt, signerBody, signerComplete, signerLabel, SignerFields } from './SignerForm'

type Placed = { kind: FieldKind; box: Box; label: string; rules?: Rules }

export default function AddSigner({ id }: { id: number }) {
  const { data: r, error } = useData(() => sapi.request(id), [id])
  useUsable(r !== null || error !== null)
  const back = <Link href={`/pdf/signing/requests/${id}`} className="icon-btn" aria-label="Back to the request">‹</Link>
  if (error) return <NoAccess what="signing" error={error} />
  if (!r) return <Loading />
  if (r.status !== 'active') return <Page title="Add signer" back={back}><p className="error-text" role="alert">This signing request is no longer open</p></Page>
  return <Compose r={r} back={back} />
}

function Compose({ r, back }: { r: Request; back: ReactNode }) {
  const others = r.signers ?? []
  const last = others.reduce((m, s) => Math.max(m, s.position), 0)
  // Nobody may go before a signer whose turn has come.
  const earliest = others.reduce((m, s) => (s.status === 'waiting' || s.status === 'unassigned' ? m : Math.max(m, s.position)), 0) + 1
  const signed = others.some((s) => s.status === 'signed')
  const kinds = (Object.keys(fieldWords) as FieldKind[]).filter((k) => !signed || k === 'signature')
  const [row, setRow] = useState(blankSigner())
  const [position, setPosition] = useState(last + 1)
  const [fields, setFields] = useState<Placed[]>([])
  const [kind, setKind] = useState<FieldKind>('signature')
  const [picked, setPicked] = useState<number | null>(null)
  const n = r.ordered ? position : last + 1
  const name = signerLabel(row, n)
  // A colour none of the others has (up to six signers).
  const colour = `signer-${last % 6}`

  const send = useAction(async () => {
    await sapi.addSigner(r.id, {
      signer: signerBody(row), position: r.ordered ? position : 0,
      fields: fields.map((f) => ({ signer: 0, kind: f.kind, box: f.box, label: f.label || undefined, rules: f.kind === 'text' ? f.rules : undefined })),
    })
    toast('Signer added')
    navigate(`/pdf/signing/requests/${r.id}`)
  })
  const change = (i: number, patch: Partial<Placed>) => setFields(fields.map((f, j) => (j === i ? { ...f, ...patch } : f)))
  const remove = (i: number) => { setFields(fields.filter((_, j) => j !== i)); setPicked(null) }
  const sel = picked !== null ? fields[picked] : undefined
  const noSignature = !fields.some((f) => f.kind === 'signature')
  // Each other signer's colour follows their place in the order; their
  // number is the one they will have once the new signer is in.
  const pos = new Map(others.map((s) => [s.id, s]))
  const after = (p: number) => (r.ordered && p >= n ? p + 1 : p)

  return (
    <Page title={`Add signer: ${r.name}`} back={back}>
      <div className="sign-work">
        <aside className="sign-panel stack" aria-label="New signer">
          <h2>New signer</h2>
          <div className={`sign-signer-edit-one stack ${colour}`}>
            <SignerFields row={row} n={n} onChange={(patch) => setRow({ ...row, ...patch })} />
            {r.ordered && (
              <label className="field"><span>Signs</span>
                <select aria-label="Signs" value={position} onChange={(e) => setPosition(Number(e.target.value))}>
                  {others.filter((s) => s.position >= earliest).map((s) => <option key={s.id} value={s.position}>Before {s.name}</option>)}
                  <option value={last + 1}>Last</option>
                </select>
              </label>
            )}
          </div>
          <h2>Fields</h2>
          <label className="field"><span>Field</span>
            <select aria-label="Field" value={kind} onChange={(e) => setKind(e.target.value as FieldKind)}>
              {kinds.map((k) => <option key={k} value={k}>{fieldWords[k]}</option>)}
            </select>
          </label>
          {signed && <p className="muted small">Signed already: signature fields only.</p>}
          {sel && picked !== null && (
            <PickedField kind={sel.kind} label={sel.label} rules={sel.rules} pick={picked}
              onChange={(patch) => change(picked, patch)} onRemove={() => remove(picked)} />
          )}
          {noSignature && <p className="muted">{name} still needs a signature field.</p>}
          <ErrorText error={send.error} />
          <Button kind="primary" busy={send.busy} disabled={noSignature || !signerComplete(row)} onClick={() => void send.run()}>Send</Button>
        </aside>
        <PdfPages url={requestDocURL(r.id)} placing
          onPlace={(page, x, y, s) => setFields([...fields, { kind, label: kind === 'text' ? 'Text' : '', box: placeAt(kind, page, x, y, s) }])}
          ghost={{ w: fieldSize[kind][0], h: fieldSize[kind][1], children: <span>{fieldWords[kind]}</span> }}
          placed={[
            ...(r.fields ?? []).map((f) => {
              const s = pos.get(f.signerId)
              const k = f.kind as FieldKind
              return {
                key: `o${f.id}`, box: f.box, className: `signer-${((s?.position ?? 1) - 1) % 6} fixed`,
                title: `${fieldWords[k]} for ${s?.name ?? ''}`, children: <span>{fieldWords[k]} · {after(s?.position ?? 1)}</span>,
              }
            }),
            ...fields.map((f, i) => ({
              key: String(i), box: f.box, className: colour + (picked === i ? ' picked' : ''), title: `${fieldWords[f.kind]} for ${name}`,
              onMove: (b: Box) => change(i, { box: b }), onSelect: () => setPicked(i),
              children: <>
                <span>{fieldWords[f.kind]} · {n}</span>
                <button className="sign-box-x" aria-label={`Remove ${fieldWords[f.kind]} for ${name}`} onClick={() => remove(i)}>×</button>
              </>,
            })),
          ]} />
      </div>
    </Page>
  )
}
