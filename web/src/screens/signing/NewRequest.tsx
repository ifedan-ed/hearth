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
//
// The request is kept as a draft from the first change (draftsave.ts):
// leaving and coming back, from the Sent list or a reload, opens it as it
// was left. A draft reaches nobody; Send sends it and removes the draft.
import { useEffect, useMemo, useRef, useState } from 'react'
import { useData } from '../../lib/data'
import { cameFrom, goBack, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { NoAccess } from '../../shell/noaccess'
import { ask, Button, ErrorText, Field, IconButton, Loading, Page, toast, useAction } from '../../ui/ui'
import { BackButton } from '../../ui/BackButton'
import { RowMenu } from '../../ui/rowmenu'
import { Icon, type IconName } from '../../ui/icons'
import { urls } from '../files/fapi'
import { PdfPages } from './PdfPages'
import { PdfPicker } from './Picker'
import { fieldWords, fileRef, sapi, type Box, type Draft, type FieldKind } from './sapi'
import { useDraftSaver } from './draftsave'
import { autoFields, needsApi, type Needs } from '../pdf/needs'
import type { Rules } from '../pdf/rules'
import { blankSigner, fieldSize, PickedField, placeAt, signerBody, signerComplete, signerLabel, SignerFields, type SignerRow } from './SignerForm'

export default function NewRequest({ file, draft }: { file: number; draft: number }) {
  // The draft the screen opened with; the id the first save puts in the
  // address later is the screen's own and opens nothing again.
  // "Request signatures" in the navigation leaves it for a new one, and
  // Back from there opens it again.
  const [opened, setOpened] = useState(draft)
  const [at, setAt] = useState(file)
  if (at !== file) setAt(file)
  if (opened !== draft && (!file || at !== file)) setOpened(draft)
  else if (opened) return <OpenDraft id={opened} />
  if (!file) {
    return (
      <Page title="Request signatures">
        <PdfPicker title="Choose the PDF to send for signing." onPick={(it) => navigate(`/pdf/signing/new?file=${it.id}`)} />
      </Page>
    )
  }
  return <Compose file={file} />
}

// OpenDraft reads a draft and opens the request screen as it was left.
function OpenDraft({ id }: { id: number }) {
  const d = useData(() => sapi.draft(id), [id])
  useUsable(d.error !== null)
  if (d.error) return <NoAccess what="signing" error={d.error} />
  if (!d.data) return <Loading />
  return <Compose file={d.data.fileId} draft={d.data} />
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

// freed is box b moved clear of the fields it grazes, by the smallest
// step each time: a field dragged past another that reaches a point or
// two into its line slides by it, where refusing the move outright
// held it fast (found by pdf-detect.spec: a signature could not be
// dragged sideways under a neighbour's name field). A real overlap,
// more than GRAZE points the shortest way out, is refused (null).
const GRAZE = 6
function freed(b: Box, others: Placed[]): Box | null {
  let out = b
  for (let n = 0; n < 4; n++) {
    const o = others.find((x) => overlapping(out, [x]))
    if (!o) return out
    const right = o.box.x + o.box.w - out.x, left = out.x + out.w - o.box.x
    const down = o.box.y + o.box.h - out.y, up = out.y + out.h - o.box.y
    const m = Math.min(right, left, down, up)
    if (m > GRAZE) return null
    out = m === down ? { ...out, y: out.y + down } : m === up ? { ...out, y: out.y - up } : m === right ? { ...out, x: out.x + right } : { ...out, x: out.x - left }
    if (out.x < 0 || out.y < 0) return null
  }
  return overlapping(out, others) ? null : out
}

// initials are a name's first letters, two at most ("Ada Obi": "AO").
const initials = (name: string) => name.split(/\s+/).filter(Boolean).slice(0, 2).map((w) => [...w][0].toUpperCase()).join('')

// kindIcon is each kind's mark in a narrow field.
const kindIcon: Record<FieldKind, IconName> = { signature: 'signature', initials: 'signature', date: 'calendar', name: 'user', text: 'formField' }

// names writes "Ada", "Ada and Bo", "Ada, Bo and Cy".
const names = (ns: string[]) => (ns.length < 2 ? ns.join('') : `${ns.slice(0, -1).join(', ')} and ${ns[ns.length - 1]}`)

function Compose({ file, draft }: { file: number; draft?: Draft }) {
  const ref = useData(() => fileRef(file), [file])
  const was = draft?.draft
  const [signers, setSignersRaw] = useState<SignerRow[]>(() => (was?.signers?.length ? was.signers.map((s) => ({ ...s, verify: s.verify as SignerRow['verify'] })) : [blankSigner()]))
  const [ordered, setOrderedRaw] = useState(was?.ordered ?? true)
  const [message, setMessageRaw] = useState(was?.message ?? '')
  const [expires, setExpiresRaw] = useState(was?.expiresDays ?? 30)
  const [remind, setRemindRaw] = useState(was?.remindDays ?? 3)
  const [fields, setFieldsRaw] = useState<Placed[]>(() => (was?.fields ?? []).map((f) => ({ ...f, kind: f.kind as FieldKind, label: f.label ?? '', rules: f.rules as Rules | undefined })))
  // edited: the sender changed something (the analysis' own placing is
  // not a change); from then on the screen is kept as a draft. Every
  // change the sender makes goes through these setters.
  const [edited, setEdited] = useState(false)
  const edit = <T,>(set: (v: T) => void) => (v: T) => { setEdited(true); set(v) }
  const setSigners = edit(setSignersRaw), setOrdered = edit(setOrderedRaw), setMessage = edit(setMessageRaw)
  const setExpires = edit(setExpiresRaw), setRemind = edit(setRemindRaw), setFields = edit(setFieldsRaw)
  const body = useMemo(() => ({
    ordered, message, expiresDays: expires, remindDays: remind, signers,
    fields: fields.map((f) => ({ signer: f.signer, kind: f.kind, box: f.box, label: f.label || undefined, role: f.role, auto: f.auto, rules: f.rules, field: f.field })),
  }), [ordered, message, expires, remind, signers, fields])
  const saver = useDraftSaver(file, draft?.id ?? null, body, edited)
  // autoFor: the number of signers the analysis' fields were last placed
  // for (a reopened draft's fields are already placed for its signers).
  const autoFor = useRef<number | null>(was ? signers.length : null)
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
    if (!found || autoFor.current === signers.length || fields.some((f) => !f.auto)) return
    autoFor.current = signers.length
    setFieldsRaw(autoFields(found, signers.length).map((f) => ({ ...f, auto: true })))
  }, [found, signers.length])
  const change = (i: number, patch: Partial<Placed>) => setFields(fields.map((f, j) => (j === i ? { ...f, ...patch, auto: false } : f)))
  const remove = (i: number) => { setFields(fields.filter((_, j) => j !== i)); setPicked(null) }

  // Asked for from the PDF, its folder or its details, Send and Delete
  // draft return there; opened in Signing itself, they show the request.
  const [asked] = useState(() => !!cameFrom() && !cameFrom().startsWith('/pdf/signing'))
  const shown = useRef(true)
  useEffect(() => { shown.current = true; return () => { shown.current = false } }, [])
  const back = () => goBack('/pdf/signing/sent')

  const label = (i: number) => signerLabel(signers[i], i + 1)
  const send = useAction(async () => {
    const draftId = await saver.close()
    try {
      const r = await sapi.create({
        fileId: file, ordered, message: message.trim() || undefined, expiresDays: expires, remindDays: remind,
        signers: signers.map(signerBody), draftId: draftId ?? undefined,
        // Unassigned places are suggestions nobody took: they are not sent.
        fields: fields.filter((f) => f.signer >= 0).map((f) => ({ signer: f.signer, kind: f.kind, box: f.box, label: f.label || undefined, rules: f.kind === 'text' ? f.rules : undefined, field: f.field })),
      })
      // An answer that comes after the person left takes them nowhere.
      if (!shown.current) return
      if (!asked) return navigate(`/pdf/signing/requests/${r.id}`, true)
      back()
      toast('Sent for signing', { label: 'Open', run: () => navigate(`/pdf/signing/requests/${r.id}`) })
    } catch (e) {
      saver.reopen()
      throw e
    }
  })
  const discard = useAction(async () => {
    if (!(await ask('Delete this draft?', 'Delete'))) return
    const id = await saver.close()
    try {
      if (id) await sapi.removeDraft(id)
    } catch (e) {
      saver.reopen()
      throw e
    }
    if (!shown.current) return
    if (asked) back()
    else navigate('/pdf/signing/sent', true)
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
  // centred on the press and moved clear of a field it only grazes;
  // where it would cover another field, nothing is placed (the press
  // was on or against that field).
  const place = (page: number, x: number, y: number, s: { w: number; h: number }) => {
    const box = freed(placeAt(kind, page, x, y, s), fields)
    if (!box) return
    setFields([...fields, { signer: who, kind, label: kind === 'text' ? 'Text' : '', box }])
  }
  const counts = signers.map((_, i) => fields.filter((f) => f.signer === i).length)
  const missing = signers.map((_, i) => i).filter((i) => !fields.some((f) => f.signer === i && f.kind === 'signature'))
  const unassigned = fields.filter((f) => f.signer < 0).length
  const sel = picked !== null ? fields[picked] : undefined
  const incomplete = !signers.every(signerComplete)
  const nobody = signers.every((s) => s.placeholder)
  const colour = (i: number) => (i < 0 ? 'unassigned' : `signer-${i % 6}`)

  if (ref.error) return <NoAccess what="file" error={ref.error} />
  if (!ref.data) return <Loading />
  const wayBack = <BackButton parent="/pdf/signing/sent" />
  // The server refuses the request too (internal/signing Create).
  if (!ref.data.canShare) {
    return <Page title={ref.data.name} back={wayBack}><p className="muted">You may not share this PDF, so you cannot ask others to sign it.</p></Page>
  }
  const open = menu !== null ? fields[menu.i] : undefined
  return (
    <Page title={`Request signatures: ${ref.data.name}`} back={wayBack}>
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
          {nobody && <p className="muted">Name at least one signer.</p>}
        </aside>
        {/* The fields' bar, over the document and kept in view (on a
            phone at the top or the foot of the window, whichever way
            the page scrolls): the person and the kind a press places,
            the screen's one line of instruction (Maintainer, 2026-12-10:
            how to add a field was not to be found), who still needs a
            signature field, what happens to unassigned boxes, and Send. */}
        <div className="sign-bar" data-surface="toolbar" role="toolbar" aria-label="Fields">
          <p className="sign-hint">Pick a person and a field, then click on the page. Click a box to choose who signs it.</p>
          <div className="sign-bar-row">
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
          </div>
          {sel && picked !== null && sel.kind === 'text' && (
            <PickedField kind={sel.kind} role={sel.role} label={sel.label} rules={sel.rules} pick={picked}
              onChange={(patch) => change(picked, patch)} onRemove={() => remove(picked)} />
          )}
          <ErrorText error={send.error ?? discard.error} />
          <div className="sign-bar-row sign-bar-foot">
            <div className="sign-bar-state" role="status">
              {missing.length > 0 && <span className="sign-missing">{names(missing.map(label))} {missing.length === 1 ? 'still needs' : 'still need'} a signature field.</span>}
              {unassigned > 0 && <span className="sign-left-out">{unassigned === 1 ? '1 unassigned box is left out.' : `${unassigned} unassigned boxes are left out.`}</span>}
              {/* The draft's line keeps its room while it says nothing (a
                  save under way): the bar is in the page's flow on a
                  phone, and its line coming and going with each save
                  moved the pages under a finger about to press a field,
                  which then placed a new one (signing-places.spec in
                  Safari's engine, 2026-12-11). */}
              {saver.state === 'failed'
                ? <span className="sign-missing">Draft not saved</span>
                : <span className="muted sign-draft-line" data-quiet={saver.state === 'saved' ? undefined : ''}>Draft saved</span>}
            </div>
            {saver.id !== null && <Button busy={discard.busy} onClick={() => void discard.run()}>Delete draft</Button>}
            <Button kind="primary" busy={send.busy} disabled={missing.length > 0 || incomplete || nobody} onClick={() => void send.run()}>Send</Button>
          </div>
        </div>
        {/* The chosen kind's ghost, in the chosen signer's colour, shows
            where a press puts it and whose it is. */}
        <PdfPages url={urls.content(ref.data.path)} placing onPlace={place}
          ghost={{ w: fieldSize[kind][0], h: fieldSize[kind][1], className: colour(who), children: <span className="sign-box-text">{label(who)} · {fieldWords[kind]}</span> }}
          placed={fields.map((f, i) => {
            const whose = f.signer < 0 ? 'Unassigned' : label(f.signer)
            return {
              key: String(i), box: f.box, className: colour(f.signer) + (picked === i ? ' picked' : ''),
              label: `${whose} · ${fieldWords[f.kind]}${f.role ? ` (${f.role})` : ''}`,
              // Dragged, a field keeps clear of the others: it stays where
              // it last fitted until the pointer reaches free room.
              // (Resized, w or h changed, it is held to the room it has.)
              onMove: (b: Box) => {
                const rest = fields.filter((_, j) => j !== i)
                const to = b.w !== f.box.w || b.h !== f.box.h ? (overlapping(b, rest) ? null : b) : freed(b, rest)
                if (to) change(i, { box: to })
              },
              onSelect: (at: { x: number; y: number }) => { setPicked(i); setMenu({ i, at }) },
              children: <>
                {/* The whole label where the box has room for it; in a
                    narrow one the signer's initials and the kind's icon
                    (an unassigned one shows nothing: its outline says
                    it). Which one shows is the box's own width
                    (signing.css, container queries). */}
                <span className="sign-box-text sign-box-full" aria-hidden>{whose} · {fieldWords[f.kind]}</span>
                <span className="sign-box-short" aria-hidden>
                  {f.signer >= 0 && <><b>{initials(whose)}</b><Icon name={kindIcon[f.kind]} size={12} /></>}
                </span>
                <button className="sign-box-x" aria-label={`Remove ${fieldWords[f.kind]} for ${f.signer < 0 ? 'nobody' : whose}`} onClick={() => remove(i)}>×</button>
              </>,
            }
          })} />
      </div>
      {menu && open && (
        // The signers' colours in this menu are drawn by signing.css from
        // the rows' order (the shared RowMenu stays as it is, and small).
        <div className="sign-menu">
          <RowMenu at={menu.at} close={() => setMenu(null)} actions={[
            ...signers.map((_, i) => ({ label: label(i), checked: open.signer === i, run: () => { change(menu.i, { signer: i }); setWho(i) } })),
            { label: 'Unassigned', checked: open.signer < 0, run: () => change(menu.i, { signer: -1 }) },
            'sep',
            { label: 'Remove', icon: 'trash', danger: true, run: () => remove(menu.i) },
          ]} />
        </div>
      )}
    </Page>
  )
}
