// Contact details from a sender's signature (core/signature.ts), shown
// for the person to check and edit, then saved into Hearth Contacts: a
// new card, or the existing card with that address filled in.
import { useState, type FormEvent } from 'react'
import { Button, Dialog, ErrorText, Field } from '../../ui/ui'
import { saveContact } from './core/contacts'
import type { SignatureDetails } from './core/signature'
import { showSuccess } from './core/toast'
import '../../ui/sheet.css'

export default function ContactDialog({ email, details, exists, onClose }: { email: string, details: SignatureDetails, exists: boolean, onClose: () => void }) {
  const [d, setD] = useState(details)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const set = (k: keyof SignatureDetails) => (e: { target: { value: string } }) => setD({ ...d, [k]: e.target.value })
  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    try {
      const r = await saveContact({ ...d, email })
      showSuccess(r === 'created' ? 'Saved to Contacts' : 'Contact updated')
      onClose()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog open title={exists ? 'Update contact' : 'Save contact'} onClose={onClose}>
      <form className="stack" onSubmit={save}>
        <Field label="Name" value={d.name} onChange={set('name')} />
        <div className="field"><span className="field-name">Email</span><span className="field-value">{email}</span></div>
        <Field label="Phone" value={d.phone} onChange={set('phone')} />
        <div className="field-pair">
          <Field label="Job title" value={d.title} onChange={set('title')} />
          <Field label="Company" value={d.org} onChange={set('org')} />
        </div>
        <Field label="Address" value={d.address} onChange={set('address')} />
        <Field label="Website" value={d.url} onChange={set('url')} />
        <ErrorText error={error} />
        <div className="actions">
          <Button kind="ghost" type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={busy}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}
