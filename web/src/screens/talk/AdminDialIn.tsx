// Administration, Talk: phone dial-in to meetings (internal/talk
// dialin_settings.go). The numbers callers dial, each with what it is
// shown as, and the telephone provider's signalling addresses, the only
// ones calls are taken from; saved, dial-in starts at once (or stops
// when the numbers are emptied). Its own chunk, loaded with the page.
import { useEffect, useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Button, ErrorText, Field, IconButton, Loading, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'

type DialNum = Schemas['TalkDialNumber']

export default function AdminDialIn() {
  const { data, error, reload } = useData(() => api<Schemas['TalkDialInAdmin']>('GET', '/admin/talk/dialin'))
  const [numbers, setNumbers] = useState<DialNum[]>([])
  const [addresses, setAddresses] = useState('')
  // The form starts from what is stored, and again after each save.
  useEffect(() => {
    if (!data) return
    setNumbers(data.numbers.length ? data.numbers : [{ label: '', number: '' }])
    setAddresses(data.trunkAddresses.join('\n'))
  }, [data])
  const save = useAction(async () => {
    const list = numbers.filter((n) => n.label.trim() || n.number.trim())
    await api('PUT', '/admin/talk/dialin', { numbers: list, trunkAddresses: addresses.split(/[\s,]+/).filter(Boolean) })
    await reload()
  })
  const change = (i: number, part: Partial<DialNum>) => setNumbers((ns) => ns.map((n, j) => (j === i ? { ...n, ...part } : n)))
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <section className="stack" aria-label="Phone dial-in">
      <h2 className="talk-details-h">Phone dial-in</h2>
      {!data.calls ? (
        <p className="muted">Calls are not set up</p>
      ) : (
        <form className="stack" onSubmit={(e) => (e.preventDefault(), void save.run())}>
          {numbers.map((n, i) => (
            <div key={i} className="field-row talk-admin-dial">
              <Field label="Label" value={n.label} maxLength={40} placeholder="United States" onChange={(e) => change(i, { label: e.target.value })} />
              <Field label="Number" value={n.number} maxLength={20} inputMode="tel" placeholder="+15550100000" onChange={(e) => change(i, { number: e.target.value })} />
              <IconButton type="button" icon="x" label={`Remove ${n.number || 'number'}`} onClick={() => setNumbers((ns) => ns.filter((_, j) => j !== i))} />
            </div>
          ))}
          <div><Button type="button" icon="plus" onClick={() => setNumbers((ns) => [...ns, { label: '', number: '' }])}>Number</Button></div>
          <div className="field">
            <label htmlFor="talk-dial-addresses">Provider addresses</label>
            <textarea id="talk-dial-addresses" rows={4} spellCheck={false} value={addresses} placeholder="54.172.60.0/30" onChange={(e) => setAddresses(e.target.value)} />
          </div>
          <ErrorText error={save.error} />
          <div><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
        </form>
      )}
    </section>
  )
}
