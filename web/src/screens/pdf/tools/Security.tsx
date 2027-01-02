// Passwords: a protected copy made next to the PDF (a password to open
// it, and restrictions guarded by a permissions password), and a
// password removed from the PDF itself given the password (its new
// version). Restrictions are only lifted with the permissions password:
// Hearth never breaks a file's security (decisions.md, "PDF passwords").
import { useState } from 'react'
import { Button, toast } from '../../../ui/ui'
import { PasswordField } from '../../../ui/rarer'
import { pdfApi, type Agreed, type PDFDoc } from '../api'
import { JobStatus, type Job } from './kit'

export function ProtectForm({ job, id, canCreate }: { job: Job; id: number; canCreate: boolean }) {
  const [open, setOpen] = useState('')
  const [again, setAgain] = useState('')
  const [restrict, setRestrict] = useState(false)
  const [owner, setOwner] = useState('')
  const [printing, setPrinting] = useState<'high' | 'low' | 'none'>('high')
  const [changes, setChanges] = useState('none')
  const [copy, setCopy] = useState(false)
  const mismatch = open !== '' && again !== '' && open !== again
  const ready = canCreate && (open !== '' || (restrict && owner !== '')) && open === again && (!restrict || owner !== '')
  const save = () => job.run('protect', async (signal) => {
    const f = await pdfApi.protect(id, restrict ? { open, owner, printing, changes: changes as 'none', copy } : { open }, signal)
    toast(`Made ${f.name}`)
    return `Made ${f.name} next to this file`
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (ready) void save() }}>
      <PasswordField label="Password to open" autoComplete="new-password" value={open} onChange={(e) => setOpen(e.target.value)} />
      <PasswordField label="Password again" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
      {mismatch && <p className="pdf-note">The passwords differ</p>}
      <label className="check-row"><input type="checkbox" checked={restrict} onChange={(e) => setRestrict(e.target.checked)} /> Restrict printing, changes and copying</label>
      {restrict && (
        <>
          <PasswordField label="Permissions password" autoComplete="new-password" value={owner} onChange={(e) => setOwner(e.target.value)} />
          <label className="pdf-label">Printing
            <select value={printing} onChange={(e) => setPrinting(e.target.value as typeof printing)}>
              <option value="high">Allowed</option><option value="low">Low quality only</option><option value="none">Not allowed</option>
            </select>
          </label>
          <label className="pdf-label">Changes
            <select value={changes} onChange={(e) => setChanges(e.target.value)}>
              <option value="none">None</option><option value="fill-sign">Filling in and signing</option>
              <option value="comment-fill-sign">Comments, filling in and signing</option><option value="pages">Inserting, deleting and turning pages</option>
              <option value="any-except-extract">Any, except taking pages out</option>
            </select>
          </label>
          <label className="check-row"><input type="checkbox" checked={copy} onChange={(e) => setCopy(e.target.checked)} /> Allow copying text and pictures</label>
        </>
      )}
      <div className="actions start"><Button kind="primary" type="submit" icon="lock" disabled={!ready} busy={job.running === 'protect'}>Make protected copy</Button></div>
      <JobStatus job={job} what="protect" />
    </form>
  )
}

// UnprotectForm removes the password and restrictions from the PDF
// itself (a new version); apply is the workspace's, which asks first on
// a signed PDF.
export function UnprotectForm({ job, id, apply, onDone }: { job: Job; id: number; apply: (fn: (etag: string, agreed: Agreed) => Promise<PDFDoc>) => Promise<boolean>; onDone?: () => void }) {
  const [password, setPassword] = useState('')
  const remove = () => job.run('unprotect', async (signal) => {
    if (!(await apply((etag, agreed) => pdfApi.unprotect(id, etag, password, agreed, signal)))) return ''
    onDone?.()
    return 'Password removed, saved as a new version'
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (password) void remove() }}>
      <PasswordField label="The PDF's password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
      <div className="actions start"><Button kind="primary" type="submit" icon="lockOpen" disabled={!password} busy={job.running === 'unprotect'}>Remove password</Button></div>
      <JobStatus job={job} what="unprotect" />
    </form>
  )
}
