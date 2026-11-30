// Photos settings (docs/photos.md 2.2, 11): the folders the timeline
// shows (the Photos folder always; others added, read in place), how far
// the indexing is, and the person's two switches.
import { useEffect, useState } from 'react'
import { ApiError } from '../../../api/client'
import { Icon } from '../../../ui/icons'
import { Badge, Button, ErrorText, IconButton, Loading, Switch, ask, toast } from '../../../ui/ui'
import { FolderPicker } from '../../files/parts'
import { photosApi, type Settings as Data } from '../api'

export function Settings() {
  const [data, setData] = useState<Data | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [picking, setPicking] = useState(false)
  const load = () => photosApi.settings().then(setData, setError)
  useEffect(() => {
    load()
    // The progress line moves while indexing runs.
    const t = setInterval(() => { if (document.visibilityState === 'visible') load() }, 5000)
    return () => clearInterval(t)
  }, [])
  if (!data) return error ? <ErrorText error={error} /> : <Loading />
  const p = data.progress
  const sw = data.switches
  const setSwitch = async (faces?: boolean, places?: boolean) => {
    try {
      await photosApi.switches(faces ?? sw.faces, places ?? sw.places)
      await load()
    } catch (e) {
      setError(e)
    }
  }
  return (
    <div className="ph-settings">
      <section>
        <h2>Folders</h2>
        <ul className="ph-folders">
          {data.sources.map((s) => (
            <li key={s.id}>
              <Icon name={s.kind === 'photos' ? 'photos' : 'folder'} size={20} />
              <span className="ph-folder-path">{s.path}</span>
              {s.encrypted && <Badge><Icon name="lock" size={14} /> Encrypted</Badge>}
              {s.state === 'missing' && <Badge tone="warn">Not found</Badge>}
              <span className="ph-folder-actions">
                <IconButton icon="refresh" label={`Rescan ${s.path}`} onClick={async () => {
                  await photosApi.rescan(s.id)
                  toast('Rescanning')
                }} />
                {s.kind === 'folder' && (
                  <IconButton icon="x" label={`Stop showing ${s.path}`} onClick={async () => {
                    if (!(await ask(`Stop showing ${s.path} in Photos? The files stay where they are.`, 'Remove', false))) return
                    await photosApi.removeFolder(s.id)
                    load()
                  }} />
                )}
              </span>
            </li>
          ))}
        </ul>
        <Button icon="folderPlus" onClick={() => setPicking(true)}>Add a folder</Button>
        <FolderPicker open={picking} title="Show a folder in Photos" action="Add" start="/" onClose={() => setPicking(false)}
          onPick={async (dir) => {
            try {
              await photosApi.addFolder(dir)
              setPicking(false)
              toast('Folder added')
              load()
            } catch (e) {
              toast(e instanceof ApiError ? e.message : 'The folder could not be added')
            }
          }} />
      </section>
      <section>
        <h2>Library</h2>
        <p className="ph-progress" data-testid="photos-progress">
          {p.waiting > 0 ? `Reading ${p.read} of ${p.total}` : `${p.total.toLocaleString()} photos and videos`}
          {p.failed > 0 && <span className="ph-failed"> · {p.failed} could not be read</span>}
        </p>
      </section>
      {(sw.facesOffered || sw.placesOffered) && (
        <section>
          <h2>Privacy</h2>
          {sw.facesOffered && <Toggle label="Face recognition" on={sw.faces} onChange={(v) => setSwitch(v, undefined)} />}
          {sw.placesOffered && <Toggle label="Places and map" on={sw.places} onChange={(v) => setSwitch(undefined, v)} />}
        </section>
      )}
      <ErrorText error={error} />
    </div>
  )
}

// Toggle is a settings row: its label and a switch; the whole row is
// the touch target.
function Toggle({ label, on, onChange }: { label: string; on: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="ph-toggle" onClick={(e) => { if (!(e.target as HTMLElement).closest('button')) onChange(!on) }}>
      <span>{label}</span>
      <Switch checked={on} onChange={onChange} label={label} />
    </div>
  )
}
