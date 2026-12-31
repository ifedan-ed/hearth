// Administration, Files: the largest file the server downloads from a
// link a person pastes (internal/linkupload; 5 GB until changed; a
// person's quota still applies under it), and the folders every new
// account starts with (internal/starterfolders; Documents, Photos, Music
// and Videos until changed, none when emptied). One section, one chunk.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import '../settings/settings.css'

type Settings = Schemas['LinkSettings']
type Folders = Schemas['NewAccountFolders']

const GB = 1024 ** 3

// The most folders the server takes (starterfolders.MaxFolders).
const MAX_FOLDERS = 20

export function FilesAdmin() {
  return (
    <div className="stack">
      <h2 className="section-title">Uploads from links</h2>
      <LinkUploads />
      <h2 className="section-title">Folders for new accounts</h2>
      <NewAccountFolders />
    </div>
  )
}

function LinkUploads() {
  const { data, error, reload } = useData(() => api<Settings>('GET', '/admin/files/links'))
  const [gb, setGb] = useState('')
  useEffect(() => { if (data) setGb(String(+(data.maxBytes / GB).toFixed(2))) }, [data])
  useUsable(data !== null || error !== null)
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('PUT', '/admin/files/links', { maxBytes: Math.round(Number(gb) * GB) })
    await reload()
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  const changed = Math.round(Number(gb) * GB) !== data.maxBytes
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      <label className="setting">
        <span className="setting-label"><strong>Largest download</strong></span>
        <span className="setting-amount">
          <input type="number" inputMode="decimal" min={0.01} max={1024} step={0.01} required value={gb} aria-label="Largest download, in GB"
            onChange={(e) => setGb(e.target.value)} />
          <span className="muted">GB</span>
        </span>
      </label>
      {changed && <div className="row"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>}
      <ErrorText error={save.error} />
    </form>
  )
}

// NewAccountFolders edits the list: a name per row, removed with its
// button, added at the end; Save once it differs from what is saved. The
// server checks the names (reserved ones such as Copilot are refused)
// and its refusal shows under the list.
function NewAccountFolders() {
  const { data, error, reload } = useData(() => api<Folders>('GET', '/admin/files/new-account-folders'))
  const [names, setNames] = useState<string[]>([])
  useEffect(() => { if (data) setNames(data.names) }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('PUT', '/admin/files/new-account-folders', { names: names.map((n) => n.trim()) })
    await reload()
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  const changed = names.join('\n') !== data.names.join('\n')
  return (
    <form className="stack" aria-label="Folders for new accounts" onSubmit={(e) => void save.run(e)}>
      {names.map((n, i) => (
        <div className="field-row" key={i}>
          <div className="field grow">
            <input aria-label={`Folder ${i + 1}`} required maxLength={250} autoCapitalize="words" value={n}
              onChange={(e) => setNames(names.map((x, j) => (j === i ? e.target.value : x)))} />
          </div>
          <IconButton icon="trash" type="button" label={`Remove ${n.trim() || `folder ${i + 1}`}`} onClick={() => setNames(names.filter((_, j) => j !== i))} />
        </div>
      ))}
      <div className="row">
        <Button icon="plus" type="button" disabled={names.length >= MAX_FOLDERS} onClick={() => setNames([...names, ''])}>Add folder</Button>
        {changed && <Button kind="primary" type="submit" busy={save.busy}>Save</Button>}
      </div>
      <ErrorText error={save.error} />
    </form>
  )
}
