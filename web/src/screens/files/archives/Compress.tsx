// Compress: the items chosen in one folder become a zip beside them, in
// the background (the transfers panel shows it). A password encrypts
// every file with AES-256; "None" stores the files as they are.
import { useState, type FormEvent } from 'react'
import type { SelectionDialogProps } from '../../../shell/modules'
import { Button, Dialog, ErrorText, Field, useAction } from '../../../ui/ui'
import { PasswordField } from '../../../ui/rarer'
import { basename, parent } from '../paths'
import { splitExt } from '../names'
import { archivesApi } from './api'
import { track } from './jobs'

// zipName is the name offered: the one item's (without its ending), or
// the folder's.
function zipName(items: SelectionDialogProps['items']): string {
  if (items.length === 1) return (items[0].isDir ? items[0].name : splitExt(items[0].name)[0]) + '.zip'
  return (basename(parent(items[0].path)) || 'Archive') + '.zip'
}

export function CompressDialog({ items, onClose }: SelectionDialogProps) {
  const [name, setName] = useState(() => zipName(items))
  const [password, setPassword] = useState('')
  const [store, setStore] = useState(false)
  const go = useAction(async (e: FormEvent) => {
    e.preventDefault()
    track(await archivesApi.compress({ paths: items.map((i) => i.path), name, password: password || undefined, store }))
    onClose()
  })
  return (
    <Dialog open title="Compress" onClose={onClose}>
      <form className="stack" onSubmit={(e) => void go.run(e)}>
        <Field label="Name" value={name} required maxLength={255} onChange={(e) => setName(e.target.value)} />
        <PasswordField label="Password (optional)" value={password} autoComplete="new-password" maxLength={1024} onChange={(e) => setPassword(e.target.value)} />
        <div className="field">
          <label htmlFor="compress-level">Compression</label>
          <select id="compress-level" value={store ? 'store' : 'normal'} onChange={(e) => setStore(e.target.value === 'store')}>
            <option value="normal">Normal</option>
            <option value="store">None</option>
          </select>
        </div>
        <ErrorText error={go.error} />
        <div className="actions">
          <Button type="button" onClick={onClose}>Cancel</Button>
          <Button kind="primary" type="submit" busy={go.busy}>Compress</Button>
        </div>
      </form>
    </Dialog>
  )
}
