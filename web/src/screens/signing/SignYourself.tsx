// Signing a PDF oneself: place the signature (its ghost follows the
// pointer, or stands on the first page on a touch screen), pick one's
// signature, choose a certificate or none (then the signature is a
// picture only, as Fill & Sign), and sign. The signed file replaces the
// original (which stays as a version) or is saved beside it.
//
// The document's own empty signature fields stand on the pages as dashed
// places; a press inside one puts the signature in that field (the
// request names it: field), with a certificate or as a picture. That is
// filling the field, which a form that refuses changes to its content
// still allows, and earlier signatures stay valid. A press on a field
// signed already says so and places nothing; anywhere else the signature
// is placed freely, as before.
//
// On phones the document comes first, full width, under a header with a
// back arrow and the file's name; the steps are a sheet at the bottom,
// folded to a bar (the signature, the certificate, Sign) and opened by a
// tap on it, so Sign is always in reach and nothing has to be scrolled
// past to reach the page.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { Link, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Button, ErrorText, Field, Loading, Page, toast, useAction } from '../../ui/ui'
import { urls } from '../files/fapi'
import { parent, routeOf } from '../files/paths'
import { AddMark } from './Marks'
import { NameDateSwitch, useNameDate } from './NameDate'
import { PdfPages } from './PdfPages'
import { PdfPicker } from './Picker'
import { needsApi } from '../pdf/needs'
import { fileRef, markURL, sapi, type Box } from './sapi'

export default function SignYourself({ file }: { file: number }) {
  if (!file) {
    return (
      <Page title="Sign a PDF">
        <PdfPicker title="Choose the PDF to sign." onPick={(it) => navigate(`/pdf/signing/sign?file=${it.id}`)} />
      </Page>
    )
  }
  return <Signer file={file} />
}

// The size a signature is placed at, in points (about 6 by 2 cm).
const W = 170
const H = 56

function Signer({ file }: { file: number }) {
  const ref = useData(() => fileRef(file), [file])
  const marks = useData(() => sapi.marks())
  const certs = useData(() => sapi.certs())
  // The document's signature fields (its analysis, as Fill & Sign reads
  // it); without one the signature is placed freely.
  const needs = useData(() => needsApi.get(file), [file])
  const [box, setBox] = useState<Box | null>(null)
  // field: the document's own signature field the signature goes in.
  const [field, setField] = useState('')
  const [markId, setMarkId] = useState(0)
  const [cert, setCert] = useState<'none' | 'hearth' | 'own' | ''>('')
  const [reason, setReason] = useState('')
  const [copy, setCopy] = useState(false)
  // Name and date on a certificate signature's box (NameDate.tsx).
  const [nameDate, setNameDate] = useNameDate()
  const [adding, setAdding] = useState(false)
  // The phone's step sheet: folded to its bar, or open.
  const [open, setOpen] = useState(false)
  useUsable(ref.data !== null || ref.error !== null)

  const sigs = (marks.data ?? []).filter((m) => m.role === 'signature')
  const chosen = markId || sigs.find((m) => m.default)?.id || 0
  const c = certs.data
  const certChoice = cert || (c?.own ? 'own' : c?.hearth ? 'hearth' : 'none')
  const sign = useAction(async () => {
    const out = await sapi.sign({ fileId: file, box: box!, field: field || undefined, markId: chosen, certificate: certChoice, reason: reason || undefined, hideDetails: certChoice !== 'none' && !nameDate ? true : undefined, copy: copy || !ref.data!.canUpdate })
    toast(out.level === 'picture' ? 'Signed' : `Signed (${out.level})`)
    navigate(out.level === 'picture' ? routeOf(parent(out.path)) : `/pdf/signing/verify?file=${out.fileId}`)
  })

  if (ref.error) return <Page title="Sign a PDF"><ErrorText error={ref.error} /></Page>
  if (!ref.data) return <Loading />
  // The empty signature fields, each a place a press signs in.
  const fields = (needs.data?.signatures ?? []).filter((s) => s.page > 0)
  const spots = fields.filter((s) => !s.signed)
  // A press inside an empty signature field puts the signature in it, in
  // the field's own size; anywhere else on a page it goes there, in the
  // size it was given by its corner (the default size the first time).
  const place = (page: number, x: number, y: number, size: { w: number; h: number }) => {
    const spot = fields.find((s) => s.page === page && x >= s.box[0] && x <= s.box[2] && y >= s.box[1] && y <= s.box[3])
    // A field signed already, with a certificate or by hand, is taken.
    if (spot?.signed) {
      toast('This box is already signed')
      return
    }
    if (spot) {
      // (The box is still sent, at least the 8 points the API asks of one.)
      setField(spot.field)
      setBox({ page, x: spot.box[0], y: spot.box[1], w: Math.max(8, spot.box[2] - spot.box[0]), h: Math.max(8, spot.box[3] - spot.box[1]) })
      return
    }
    setField('')
    const w = Math.min(box?.w ?? W, size.w)
    const h = Math.min(box?.h ?? H, size.h)
    setBox({ page, x: Math.max(0, Math.min(size.w - w, x - w / 2)), y: Math.max(0, Math.min(size.h - h, y - h / 2)), w, h })
  }
  const folder = routeOf(parent(ref.data.path))
  // Back where the person came from (the file's PDF editor, its folder),
  // or to its folder when the page was opened directly.
  const back = () => (history.length > 1 ? history.back() : navigate(folder))
  const certName = { own: 'Own certificate', hearth: 'Hearth certificate', none: 'Picture only' }[certChoice]
  const where = box ? (field ? `Page ${box.page}, field` : `Page ${box.page}`) : 'Not placed'
  // What stands on the pages: the empty fields not signed in (dashed),
  // and the signature, movable unless it fills a field.
  const mine = chosen ? <img src={markURL(chosen)} alt="Your signature here" /> : <span>Signature</span>
  const shown = [
    ...spots.filter((s) => s.field !== field).map((s) => ({ key: 'f:' + s.field, className: 'unassigned spot', children: <span>Signature</span>,
      box: { page: s.page, x: s.box[0], y: s.box[1], w: s.box[2] - s.box[0], h: s.box[3] - s.box[1] } })),
    ...(box ? [{ key: 'me', box, className: 'mine', children: mine, onMove: field ? undefined : setBox, keep: true }] : []),
  ]
  const signButton = <Button kind="primary" busy={sign.busy} disabled={!box || !chosen} onClick={() => void sign.run()}>Sign</Button>

  return (
    <Page title={ref.data.name} back={<button type="button" className="back" aria-label="Back" title="Back" onClick={back}><Icon name="back" /></button>}>
      <div className={`sign-work sign-self${open ? ' sheet-open' : ''}`}>
        <aside id="sign-steps" className="sign-panel stack" aria-label="Signing">
          <div className="sign-sheet-head">
            <h2>Sign</h2>
            <button type="button" className="icon-btn" aria-label="Close" title="Close" onClick={() => setOpen(false)}><Icon name="x" /></button>
          </div>
          <div className="stack">
            <h2>1. Where</h2>
            <p className="muted">{where}</p>
          </div>
          <div className="stack">
            <h2>2. Your signature</h2>
            {sigs.length === 0 && <p className="muted">You have no saved signature yet.</p>}
            <div className="sign-mark-choice" role="radiogroup" aria-label="Signature">
              {sigs.map((m) => (
                <button key={m.id} role="radio" aria-checked={chosen === m.id} className={chosen === m.id ? 'on' : ''} onClick={() => setMarkId(m.id)}>
                  <img src={markURL(m.id)} alt="Signature" />
                </button>
              ))}
            </div>
            <Button icon="plus" onClick={() => setAdding(true)}>New signature</Button>
          </div>
          <div className="stack">
            <h2>3. Certificate</h2>
            <label className="sign-radio"><input type="radio" name="cert" checked={certChoice === 'own'} disabled={!c?.own} onChange={() => setCert('own')} />
              <span>My own certificate{c?.own ? '' : ' (none added)'}</span></label>
            <label className="sign-radio"><input type="radio" name="cert" checked={certChoice === 'hearth'} disabled={!c?.hearth} onChange={() => setCert('hearth')} />
              <span>My certificate from Hearth{c?.hearth ? '' : ' (none yet)'}</span></label>
            <label className="sign-radio"><input type="radio" name="cert" checked={certChoice === 'none'} onChange={() => setCert('none')} />
              <span>None: the picture only</span></label>
            <Link href="/pdf/signing/certificates" className="small">Manage certificates</Link>
            {certChoice !== 'none' && <Field label="Reason (optional)" value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} />}
            {certChoice !== 'none' && <NameDateSwitch on={nameDate} onChange={setNameDate} />}
          </div>
          <label className="sign-radio">
            <input type="checkbox" checked={copy || !ref.data.canUpdate} disabled={!ref.data.canUpdate} onChange={(e) => setCopy(e.target.checked)} />
            <span>Save as a copy{ref.data.canUpdate ? '' : ' (you may not change this file)'}</span>
          </label>
          <ErrorText error={sign.error || marks.error || certs.error} />
          <div className="sign-act-wide">{signButton}</div>
        </aside>
        {/* The phone's bar: what will be signed with, opening the steps, and Sign. */}
        <div className="sign-self-bar">
          <button type="button" className="sign-self-summary" aria-expanded={open} aria-controls="sign-steps" onClick={() => setOpen(!open)}>
            {chosen ? <img src={markURL(chosen)} alt="Your signature" /> : <span className="sign-self-none">No signature</span>}
            <span className="sign-self-text">
              <span>{where}</span>
              <span className="muted small">{certName}</span>
            </span>
            <Icon name={open ? 'chevronDown' : 'chevronUp'} />
          </button>
          {signButton}
        </div>
        {/* Until it is placed, the signature (or its word) stands on the page
            as a faint ghost where a press would put it: no sentence says so. */}
        <PdfPages url={urls.content(ref.data.path)} placing onPlace={place}
          ghost={box ? undefined : { w: W, h: H, children: chosen ? <img src={markURL(chosen)} alt="" /> : <span>Signature</span> }}
          placed={shown} />
      </div>
      <AddMark role={adding ? 'signature' : null} onClose={() => setAdding(false)} onDone={(m) => { setAdding(false); setMarkId(m.id); void marks.reload() }} />
    </Page>
  )
}
