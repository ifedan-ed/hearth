// One signer as a sender describes them, shared by Request signatures,
// Add signer (a co-author joining a request already sent) and naming a
// placeholder: a Hearth account by username or anyone by name and email,
// and how they confirm who they are; or, when sending, a placeholder for
// someone not known yet (a label only; internal/signing placeholders.go). Also the field sizes both screens place, and the
// selected field's details (a text field's name and rules).
import type { ReactNode } from 'react'
import { currentBoot } from '../../lib/boot'
import { Button, Field } from '../../ui/ui'
import type { Rules } from '../pdf/rules'
import { RequestRules } from './RequestRules'
import type { Schemas } from '../../api/client'
import { fieldWords, verifyWords, type Box, type FieldKind } from './sapi'

export type Verify = 'link' | 'email_code' | 'account'
export type SignerRow = { placeholder: boolean; hearth: boolean; username: string; name: string; email: string; verify: Verify }

// Field sizes in points, as each kind usually needs.
export const fieldSize: Record<FieldKind, [number, number]> = { signature: [170, 50], initials: [60, 30], date: [110, 22], name: [160, 22], text: [160, 22] }

// Each signer's identity check starts as the strongest that works for
// them: a Hearth sign-in for an account, an email code for anyone else
// (when this server can send mail), else the link alone.
export const firstCheck = (hearth: boolean): Verify => (hearth ? 'account' : currentBoot()?.pdf?.codes ? 'email_code' : 'link')
export const blankSigner = (): SignerRow => ({ placeholder: false, hearth: false, username: '', name: '', email: '', verify: firstCheck(false) })

// What the API takes for a signer.
export const signerBody = (s: SignerRow): Schemas['NewRequestSigner'] =>
  s.placeholder ? { placeholder: true, name: s.name.trim() || undefined }
    : s.hearth ? { username: s.username.trim(), verify: s.verify } : { name: s.name.trim(), email: s.email.trim(), verify: s.verify }

// Whether a signer is described enough to send.
export const signerComplete = (s: SignerRow) => s.placeholder || (s.hearth ? !!s.username.trim() : !!s.name.trim() && /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(s.email.trim()))

// A signer's name as the screens show it before sending.
export const signerLabel = (s: SignerRow | undefined, n: number) => (s?.hearth && !s.placeholder ? s.username : s?.name) || `Signer ${n}`

// A field placed centred on a press, kept on its page.
export function placeAt(kind: FieldKind, page: number, x: number, y: number, s: { w: number; h: number }): Box {
  const [w, h] = fieldSize[kind]
  return { page, x: Math.max(0, Math.min(s.w - w, x - w / 2)), y: Math.max(0, Math.min(s.h - h, y - h / 2)), w, h }
}

// SignerFields: the account box, name and email or username, and the
// identity check. n is the signer's number, for the labels. canWait
// offers Not known yet (a placeholder: a label only).
export function SignerFields({ row, n, onChange, canWait }: { row: SignerRow; n: number; onChange: (patch: Partial<SignerRow>) => void; canWait?: boolean }) {
  const wait = canWait && <label className="sign-radio"><input type="checkbox" checked={row.placeholder} onChange={(e) => onChange({ placeholder: e.target.checked })} /><span>Not known yet</span></label>
  if (row.placeholder) {
    return <>{wait}<Field label="Label" placeholder={`Signer ${n}`} value={row.name} onChange={(e) => onChange({ name: e.target.value })} /></>
  }
  return (
    <>
      {wait}
      <label className="sign-radio"><input type="checkbox" checked={row.hearth} onChange={(e) => onChange({ hearth: e.target.checked, verify: firstCheck(e.target.checked) })} /><span>Has a Hearth account</span></label>
      {row.hearth
        ? <Field label="Username" value={row.username} onChange={(e) => onChange({ username: e.target.value })} />
        : <>
          <Field label="Name" value={row.name} onChange={(e) => onChange({ name: e.target.value })} />
          <Field label="Email" type="email" value={row.email} onChange={(e) => onChange({ email: e.target.value })} />
        </>}
      <label className="field"><span>Identity check</span>
        <select aria-label={`Identity check for signer ${n}`} value={row.verify} onChange={(e) => onChange({ verify: e.target.value as Verify })}>
          {(['email_code', 'account', 'link'] as Verify[])
            .filter((v) => (v === 'account' ? row.hearth : v === 'email_code' ? !!currentBoot()?.pdf?.codes : true))
            .map((v) => <option key={v} value={v}>{verifyWords[v]}</option>)}
        </select>
      </label>
    </>
  )
}

// PickedField: the selected field's details. who is the control that
// gives it to a signer (none when there is only one); a text field also
// takes a name and rules.
export function PickedField({ kind, role, label, rules, pick, who, onChange, onRemove }: {
  kind: FieldKind; role?: string; label: string; rules?: Rules; pick: number; who?: ReactNode
  onChange: (patch: { label?: string; rules?: Rules }) => void; onRemove: () => void
}) {
  return (
    <div className="sign-picked stack" aria-label="Selected field">
      <div className="field-pair">
        {who
          ? <label className="field"><span>{fieldWords[kind]}{role ? ` · ${role}` : ''}</span>{who}</label>
          : <strong>{fieldWords[kind]}</strong>}
        <Button icon="trash" onClick={onRemove}>Remove</Button>
      </div>
      {kind === 'text' && (
        <>
          <Field label="Name" value={label} maxLength={100} onChange={(e) => onChange({ label: e.target.value })} />
          <RequestRules key={pick} rules={rules} onChange={(r) => onChange({ rules: r })} />
        </>
      )}
    </div>
  )
}
