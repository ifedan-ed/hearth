// My signatures: the signatures and initials one saved, the default of
// each marked, and a new one drawn, typed or uploaded.
import { useState } from 'react'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { ask, Badge, Button, Dialog, Empty, ErrorText, IconButton, Page, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { Maker, type Made } from './Maker'
import { base64Of, markURL, sapi, type Mark } from './sapi'

export default function Marks() {
  const { data, error, reload } = useData(() => sapi.marks())
  const [adding, setAdding] = useState<null | 'signature' | 'initials'>(null)
  useUsable(data !== null || error !== null)
  const act = useAction(async (m: Mark, what: 'default' | 'remove') => {
    if (what === 'default') await sapi.setDefault(m.id)
    else if (await ask('Remove this signature?', 'Remove')) await sapi.removeMark(m.id)
    await reload()
  })
  const group = (role: 'signature' | 'initials') => (data ?? []).filter((m) => m.role === role)
  return (
    <Page title="My signatures" action={<Button kind="primary" icon="plus" onClick={() => setAdding('signature')}>Add a signature</Button>}>
      <ErrorText error={(data && error) || act.error} />
      {!data && <Waiting error={error} retry={reload} />}
      {data && (['signature', 'initials'] as const).map((role) => (
        <section key={role} className="stack sign-marks-section">
          <div className="row between">
            <h2>{role === 'signature' ? 'Signatures' : 'Initials'}</h2>
            {role === 'initials' && <Button icon="plus" onClick={() => setAdding('initials')}>Add initials</Button>}
          </div>
          {group(role).length === 0 && <Empty icon="pencil" text={role === 'signature' ? 'No signature saved yet.' : 'No initials saved yet.'} />}
          <ul className="sign-marks">
            {group(role).map((m) => (
              <li key={m.id} className={m.default ? 'default' : ''}>
                <img src={markURL(m.id)} alt={`${role === 'signature' ? 'Signature' : 'Initials'} (${m.source})`} />
                <div className="row between">
                  {m.default ? <Badge tone="accent">Default</Badge> : <Button onClick={() => void act.run(m, 'default')}>Make default</Button>}
                  <IconButton icon="trash" label="Remove" onClick={() => void act.run(m, 'remove')} />
                </div>
              </li>
            ))}
          </ul>
        </section>
      ))}
      <AddMark role={adding} onClose={() => setAdding(null)} onDone={() => { setAdding(null); void reload() }} />
    </Page>
  )
}

export function AddMark({ role, onClose, onDone }: { role: null | 'signature' | 'initials'; onClose: () => void; onDone: (m: Mark) => void }) {
  const save = useAction(async (m: Made) => onDone(await sapi.addMark(role!, m.source, base64Of(m.png))))
  return (
    <Dialog open={role !== null} title={role === 'initials' ? 'Add initials' : 'Add a signature'} onClose={onClose}>
      {role && <Maker initials={role === 'initials'} busy={save.busy} onMade={(m) => void save.run(m)} />}
      <ErrorText error={save.error} />
    </Dialog>
  )
}
