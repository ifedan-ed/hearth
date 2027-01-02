// Archives (admins): how much one extraction in Files may make, against
// zip bombs: all the files together, how many, and how much an entry or
// the whole archive may grow (internal/archives, archive_settings).
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import '../settings/settings.css'
import './archives.css'

type Settings = Schemas['ArchiveSettings']

const GB = 1024 ** 3

export function Archives() {
  const { data, error, reload } = useData(() => api<Settings>('GET', '/admin/archives'))
  useUsable(data !== null || error !== null)
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return <Limits data={data} reload={reload} />
}

function Limits({ data, reload }: { data: Settings; reload: () => Promise<void> }) {
  const fromData = () => ({ gb: String(+(data.maxBytes / GB).toFixed(3)), files: String(data.maxFiles), ratio: String(data.maxRatio) })
  const [v, setV] = useState(fromData)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => setV(fromData()), [data])
  // A size left as it was is sent as it is, not as the field rounds it.
  const next = { maxBytes: v.gb === fromData().gb ? data.maxBytes : Math.round(Number(v.gb) * GB), maxFiles: Number(v.files), maxRatio: Number(v.ratio) }
  const changed = next.maxBytes !== data.maxBytes || next.maxFiles !== data.maxFiles || next.maxRatio !== data.maxRatio
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    await api('PUT', '/admin/archives', next)
    await reload()
    toast('Saved')
  })
  const field = (key: keyof typeof v, label: string, unit: string, min: number, max: number, step: number) => (
    <label className="setting">
      <span className="setting-label"><strong>{label}</strong></span>
      <span className="archive-limit">
        <input type="number" inputMode="decimal" min={min} max={max} step={step} required value={v[key]} aria-label={label}
          onChange={(e) => setV({ ...v, [key]: e.target.value })} />
        {unit && <span className="muted">{unit}</span>}
      </span>
    </label>
  )
  return (
    <form className="stack" onSubmit={(e) => void save.run(e)}>
      {field('gb', 'Largest extraction', 'GB', 0.001, 1024, 0.001)}
      {field('files', 'Most files', '', 1, 10_000_000, 1)}
      {field('ratio', 'Largest growth', 'times', 10, 100_000, 1)}
      {changed && <div className="row"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>}
      <ErrorText error={save.error} />
    </form>
  )
}
