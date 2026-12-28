// Customize: which of Home's sections show and in what order, kept with
// the account (PUT /me/home). One dialog and one stored choice for all
// three layouts: it lists the sections of the layout being looked at and
// leaves the person's choice for the others' sections as it was
// (arrange.ts, saved). Under the sections, the upload folder (Settings,
// Files, too): its row is a chunk of its own, fetched when Customize
// opens, and saved with Save. A guest has no upload folder and shares
// nothing: neither is listed.
import { lazy, Suspense, useEffect, useState } from 'react'
import { api, type Schemas } from '../api/client'
import { currentBoot } from '../lib/boot'
import type { HomeSection } from '../shell/modules'
import { Icon, useMoreIcons } from '../ui/icons'
import { Button, Dialog, ErrorText, IconButton, Switch, useAction } from '../ui/ui'
import { ordered, saved, type Custom } from './arrange'
import { setUploadFolder, uploadFolder } from './parts'

const folderRow = () => import('../screens/files/UploadFolder')
const UploadFolderRow = lazy(() => folderRow().then((m) => ({ default: m.UploadFolderRow })))
type Folder = Schemas['UploadFolder']

export function Customize({ sections: all, custom, onClose, onSaved }: { sections: HomeSection[]; custom: Custom; onClose: () => void; onSaved: (c: Custom) => void }) {
  const guest = currentBoot()?.user?.kind === 'guest'
  const sections = guest ? all.filter((s) => s.id !== 'sharing') : all
  const [order, setOrder] = useState(() => ordered(sections, custom).map((s) => s.id))
  const [hidden, setHidden] = useState(() => new Set(custom.custom ? custom.hidden : []))
  // The upload folder as it is, and the one chosen here (saved with Save).
  const [folder, setFolder] = useState<Folder | null>(null)
  const [chosen, setChosen] = useState<string | null>(null)
  useEffect(() => { if (!guest) void uploadFolder().then(setFolder, () => {}) }, [guest])
  const save = useAction(async () => {
    if (chosen !== null) setUploadFolder(await (await folderRow()).saveUploadFolder(chosen))
    const here = sections.map((s) => s.id)
    onSaved(await api<Custom>('PUT', '/me/home', saved(custom, here, order, order.filter((id) => hidden.has(id)))))
    onClose()
  })
  const move = (i: number, by: number) => {
    const next = [...order]
    const [x] = next.splice(i, 1)
    next.splice(i + by, 0, x)
    setOrder(next)
  }
  const byId = (id: string) => sections.find((s) => s.id === id)!
  // The sections' icons and the arrows are not among the first page's.
  useMoreIcons(true)
  return (
    <Dialog open title="Customize" onClose={onClose}>
      <ul className="list compact customize-list">
        {order.map((id, i) => {
          const s = byId(id)
          return (
            <li key={id}>
              <Icon name={s.icon} size={20} />
              <span className="grow">{s.title}</span>
              <Switch label={`Show ${s.title}`} checked={!hidden.has(id)} onChange={(on) => {
                const next = new Set(hidden)
                if (on) next.delete(id)
                else next.add(id)
                setHidden(next)
              }} />
              <IconButton icon="chevronUp" label={`Move ${s.title} up`} disabled={i === 0} onClick={() => move(i, -1)} />
              <IconButton icon="chevronDown" label={`Move ${s.title} down`} disabled={i === order.length - 1} onClick={() => move(i, 1)} />
            </li>
          )
        })}
      </ul>
      {!guest && <Suspense fallback={null}>
        <UploadFolderRow value={chosen === null ? folder : { id: 0, path: chosen }} onPick={setChosen} />
      </Suspense>}
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" busy={save.busy} onClick={() => void save.run()}>Save</Button></div>
    </Dialog>
  )
}
