// Extract: here (beside the archive, names numbered where taken) or into
// a new folder of the archive's name, all of it or the items chosen (the
// details' Contents). The password is asked for when the archive is
// encrypted; a wrong one is said at once, on the field.
import { useEffect, useState, type FormEvent } from 'react'
import { ApiError } from '../../../api/client'
import type { SelectionDialogProps } from '../../../shell/modules'
import { Button, Dialog, ErrorText, useAction } from '../../../ui/ui'
import { PasswordField } from '../../../ui/rarer'
import { archiveBase } from '../paths'
import { archivesApi } from './api'
import { track } from './jobs'

export function ExtractDialog({ items, onClose, entries, password: known = '', encrypted }: SelectionDialogProps & {
  entries?: string[]; password?: string; encrypted?: boolean
}) {
  const item = items[0]
  const [into, setInto] = useState<'here' | 'folder'>('folder')
  const [password, setPassword] = useState(known)
  // Whether to ask: what the listing said, or the server's answer.
  const [ask, setAsk] = useState(encrypted ?? false)
  const [wrong, setWrong] = useState(false)
  useEffect(() => {
    // Only zips and RAR archives can be encrypted.
    if (encrypted !== undefined || !/\.(zip|rar)$/i.test(item.name)) return
    let gone = false
    archivesApi.contents(item.path).then((l) => { if (!gone && l.encrypted) setAsk(true) }, () => {})
    return () => { gone = true }
  }, [item.path, encrypted])
  const go = useAction(async (e: FormEvent) => {
    e.preventDefault()
    setWrong(false)
    try {
      track(await archivesApi.extract({ path: item.path, into, entries, password: password || undefined }))
      onClose()
    } catch (err) {
      if (err instanceof ApiError && err.code === 'archive_password') { setAsk(true); return }
      if (err instanceof ApiError && err.code === 'archive_wrong_password') { setAsk(true); setWrong(true); return }
      throw err
    }
  })
  return (
    <Dialog open title={entries?.length ? `Extract ${entries.length === 1 ? entries[0].split('/').pop() : `${entries.length} items`}` : 'Extract'} onClose={onClose}>
      <form className="stack" onSubmit={(e) => void go.run(e)}>
        <fieldset className="choice choice-stack">
          <legend>Where</legend>
          <label><input type="radio" name="extract-into" checked={into === 'folder'} onChange={() => setInto('folder')} />Extract to “{archiveBase(item.name)}”</label>
          <label><input type="radio" name="extract-into" checked={into === 'here'} onChange={() => setInto('here')} />Extract here</label>
        </fieldset>
        {ask && (
          <div className="stack extract-password">
            <PasswordField label="Password" value={password} required autoFocus autoComplete="off" maxLength={1024}
              aria-invalid={wrong || undefined} onChange={(e) => { setPassword(e.target.value); setWrong(false) }} />
            {wrong && <div className="field-error" role="alert">Wrong password</div>}
          </div>
        )}
        <ErrorText error={go.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={go.busy}>Extract</Button>
        </div>
      </form>
    </Dialog>
  )
}
