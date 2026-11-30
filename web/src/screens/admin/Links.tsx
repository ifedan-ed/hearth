// Uploads from links (admins): the largest file the server downloads
// from a link a person pastes (internal/linkupload; 5 GB until changed).
// A person's quota still applies under it.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import '../settings/settings.css'

type Settings = Schemas['LinkSettings']

const GB = 1024 ** 3

export function LinkUploads() {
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
  if (error) return <ErrorText error={error} />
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
