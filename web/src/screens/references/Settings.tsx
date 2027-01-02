// Settings, References: a person's own NCBI API key. Hearth looks papers
// up at PubMed with the person's own key when they set one, otherwise
// with this server's (decisions.md, "a person's own NCBI key"); the key
// is typed into a masked field, checked with NCBI when saved, kept sealed
// and never sent back: the page only learns that one is set.
import { useState } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { Badge, Button, ErrorText, Loading, toast, useAction } from '../../ui/ui'
import { PasswordField } from '../../ui/rarer'
import { NotNow } from '../../ui/waiting'
import '../settings/settings.css'
import './references.css'

type Settings = Schemas['RefSettings']

export function Personal() {
  const { data, setData, error, reload } = useData(() => api<Settings>('GET', '/me/references'))
  const [editing, setEditing] = useState(false)
  const [key, setKey] = useState('')
  useUsable(data !== null || error !== null)
  const save = useAction(async (value: string) => {
    setData(await api<Settings>('PUT', '/me/references', { ncbiKey: value }))
    setEditing(false)
    setKey('')
    toast(value ? 'Key saved' : 'Key removed')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack">
      <div className="setting setting-block">
        <div className="setting-row">
          <div className="setting-label"><Icon name="key" /><span><strong>NCBI API key</strong></span></div>
          {data.ncbiKeySet && !editing && (
            <div className="row">
              <Badge tone="ok">Set</Badge>
              <Button onClick={() => setEditing(true)}>Replace</Button>
              <Button kind="ghost" busy={save.busy} onClick={() => void save.run('')}>Remove</Button>
            </div>
          )}
          {!data.ncbiKeySet && !editing && <Button onClick={() => setEditing(true)} disabled={!data.lookups}>Add</Button>}
        </div>
        {editing && (
          <form className="ref-key-form" onSubmit={(e) => { e.preventDefault(); void save.run(key) }}>
            <PasswordField label="Key" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} autoFocus />
            <div className="row">
              <Button kind="ghost" type="button" onClick={() => { setEditing(false); setKey('') }}>Cancel</Button>
              <Button kind="primary" type="submit" busy={save.busy} disabled={!key.trim()}>Save</Button>
            </div>
          </form>
        )}
        <ErrorText error={save.error} />
      </div>
    </div>
  )
}
