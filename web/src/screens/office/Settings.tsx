// Office's settings sections: each person's
// (Settings, Office: the editor's interface and theme and a Zotero key)
// and the admins' (Administration, Office: Office on or off, Hearth
// Office's addresses, who may use it, which files open, the
// format of new documents, shared templates, extra fonts, secure view,
// preparing the editor in the background and the editor's assistant).
// Every value is stored by the server (internal/office) and handed to the
// engine with each document.
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, IconButton, Loading, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { size } from '../files/paths'
import '../settings/settings.css'
import './office.css'

type Personal = Schemas['OfficePersonal']
type AdminView = Schemas['AdminView']
type Settings = Schemas['OfficeSettings']

function Row({ label, children, block }: { label: string; children: ReactNode; block?: boolean }) {
  return (
    <label className={`setting${block ? ' setting-block' : ''}`}>
      <span className="setting-label"><strong>{label}</strong></span>
      {children}
    </label>
  )
}

/** Personal is a person's own Office settings. */
export function Personal() {
  const { data, setData, error, reload } = useData(() => api<Personal>('GET', '/me/office'))
  useUsable(data !== null || error !== null)
  const [zotero, setZotero] = useState('')
  const save = useAction(async (patch: Record<string, unknown>) => {
    const p = data!
    setData(await api<Personal>('PUT', '/me/office', { interface: p.interface, theme: p.theme, ...patch }))
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack office-settings">
      <Row label="Interface">
        <select value={data.interface} onChange={(e) => void save.run({ interface: e.target.value })}>
          <option value="tabbed">Tabbed</option>
          <option value="compact">Compact</option>
        </select>
      </Row>
      <Row label="Theme">
        <select value={data.theme} onChange={(e) => void save.run({ theme: e.target.value })}>
          <option value="hearth">As Hearth</option>
          <option value="light">Light</option>
          <option value="dark">Dark</option>
        </select>
      </Row>
      {/* The editor's Zotero add-in gets the key, in the person's own
      open request only. */}
      <Row label="Zotero API key" block>
        <div className="row">
          <input type="password" autoComplete="off" placeholder={data.zoteroSet ? 'Set' : ''} value={zotero} onChange={(e) => setZotero(e.target.value)} aria-label="Zotero API key" />
          <Button onClick={() => void save.run({ zoteroKey: zotero }).then(() => setZotero(''))} disabled={!zotero}>Save</Button>
          {data.zoteroSet && <Button onClick={() => void save.run({ zoteroKey: '' })}>Remove</Button>}
        </div>
      </Row>
      <ErrorText error={save.error} />
    </div>
  )
}

// list reads what is typed in a field of several. The field keeps the text
// itself until it is saved (defaultValue): written back from the list, a
// comma would go as it is typed.
const list = (v: string) => v.split(',').map((s) => s.trim()).filter(Boolean)

/** Admin is the admins' Office settings. */
export function Admin() {
  const view = useData(() => api<AdminView>('GET', '/admin/office'))
  const groups = useData(() => api<Schemas['GroupsOutputBody']>('GET', '/admin/groups'))
  const tags = useData(() => api<Schemas['TagsOutputBody']>('GET', '/tags'))
  useUsable(view.data !== null || view.error !== null)
  const [draft, setDraft] = useState<Settings | null>(null)
  useEffect(() => {
    if (view.data) setDraft(view.data.settings)
  }, [view.data])
  const save = useAction(async () => {
    view.setData(await api<AdminView>('PUT', '/admin/office', draft))
    toast('Saved')
  })
  if (view.error) return <NotNow error={view.error} retry={view.reload} />
  if (!view.data || !draft) return <Loading />
  const st = view.data.status
  const set = (patch: Partial<Settings>) => setDraft({ ...draft, ...patch })
  const wm = draft.watermark
  // One's own tags, and those the watermark is set for, whoever's they are.
  const own = tags.data?.tags ?? []
  const wmTags = [...own, ...view.data.tags.filter((t) => !own.some((x) => x.id === t.id))]
  const setWm = (patch: Partial<Settings['watermark']>) => set({ watermark: { ...wm, ...patch } })
  const ho = draft.hearthOffice
  const pick = (ids: number[], id: number, on: boolean) => (on ? [...ids, id] : ids.filter((x) => x !== id))
  return (
    <div className="stack office-settings">
      <p className={`office-status ${st.ready ? 'ok' : 'bad'}`} role="status">
        {st.message}{st.ready && (st.signed ? ' · requests signed' : ' · requests not signed')}
      </p>
      <div className="setting">
        <label className="office-check"><input type="checkbox" checked={draft.enabled} onChange={(e) => set({ enabled: e.target.checked })} /> <strong>Office</strong></label>
      </div>
      <div className="setting setting-block">
        <Field label="Hearth Office: address for browsers" value={ho.url} placeholder="https://office.example.org"
          onChange={(e) => set({ hearthOffice: { ...ho, url: e.target.value } })} />
        <Field label="Hearth Office: address for Hearth's server" value={ho.internalUrl} placeholder="http://hearth-office"
          onChange={(e) => set({ hearthOffice: { ...ho, internalUrl: e.target.value } })} />
        <Field label="Hearth's address for the engine" value={draft.wopiUrl} placeholder="http://hearth:8080" onChange={(e) => set({ wopiUrl: e.target.value })} />
        <Field label="Allowed engine networks" key={'n' + view.data.settings.wopiAllow} defaultValue={view.data.settings.wopiAllow.join(', ')} placeholder="172.18.0.0/16"
          onChange={(e) => set({ wopiAllow: list(e.target.value) })} />
      </div>
      <Row label="Format of new documents">
        <select value={draft.defaultFormat} onChange={(e) => set({ defaultFormat: e.target.value as Settings['defaultFormat'] })}>
          <option value="ooxml">Office Open XML (.docx, .xlsx, .pptx)</option>
          <option value="odf">OpenDocument (.odt, .ods, .odp)</option>
        </select>
      </Row>
      <Row label="File types" block>
        <input aria-label="File types" key={'t' + view.data.settings.extensions} defaultValue={view.data.settings.extensions.join(', ')} onChange={(e) => set({ extensions: list(e.target.value) })} />
      </Row>
      <div className="setting setting-block">
        <span className="setting-label"><strong>Who may use Office</strong></span>
        <div className="office-checks">
          {(groups.data?.groups ?? []).map((g) => (
            <label key={g.id}><input type="checkbox" checked={draft.groupIds.includes(g.id)} onChange={(e) => set({ groupIds: pick(draft.groupIds, g.id, e.target.checked) })} /> {g.name}</label>
          ))}
        </div>
        <span className="muted">{draft.groupIds.length ? 'Members of the groups ticked' : 'Everyone'}</span>
      </div>
      <div className="setting setting-block">
        <label className="office-check"><input type="checkbox" checked={wm.enabled} onChange={(e) => setWm({ enabled: e.target.checked })} /> <strong>Secure view</strong></label>
        {wm.enabled && (
          <>
            <Field label="Watermark" value={wm.text} onChange={(e) => setWm({ text: e.target.value })} />
            <div className="office-checks">
              <label><input type="checkbox" checked={!!wm.all} onChange={(e) => setWm({ all: e.target.checked })} /> All documents</label>
              <label><input type="checkbox" checked={!!wm.readOnly} onChange={(e) => setWm({ readOnly: e.target.checked })} /> Read only</label>
              <label><input type="checkbox" checked={!!wm.shares} onChange={(e) => setWm({ shares: e.target.checked })} /> Shared with someone</label>
              <label><input type="checkbox" checked={!!wm.links} onChange={(e) => setWm({ links: e.target.checked })} /> Public links</label>
              <label><input type="checkbox" checked={!!wm.hideDownload} onChange={(e) => setWm({ hideDownload: e.target.checked })} /> Links that hide download</label>
            </div>
            {(groups.data?.groups.length ?? 0) > 0 && <div className="office-checks">
              {groups.data!.groups.map((g) => (
                <label key={g.id}><input type="checkbox" checked={(wm.groupIds ?? []).includes(g.id)} onChange={(e) => setWm({ groupIds: pick(wm.groupIds ?? [], g.id, e.target.checked) })} /> Group {g.name}</label>
              ))}
            </div>}
            {wmTags.length > 0 && <div className="office-checks">
              {wmTags.map((t) => (
                <label key={t.id}><input type="checkbox" checked={(wm.tagIds ?? []).includes(t.id)} onChange={(e) => setWm({ tagIds: pick(wm.tagIds ?? [], t.id, e.target.checked) })} /> Tag {t.name}</label>
              ))}
            </div>}
          </>
        )}
      </div>
      {/* Files lets the engine's service worker fetch the editor while
      the page is idle (prime.ts). */}
      <div className="setting setting-block">
        <label className="office-check"><input type="checkbox" checked={draft.primeEditor} onChange={(e) => set({ primeEditor: e.target.checked })} /> <strong>Prepare the editor in the background</strong></label>
      </div>
      {/* The editor's AI Tools share the Copilot's settings: switched on,
      and given their default model, in Administration, Copilot. */}
      <div className="setting">
        <span className="setting-label"><strong>AI Tools</strong></span>
        <span className="row">
          <span className="muted">{!st.assistantPossible ? 'Not set up on this server' : st.assistant ? `On, ${st.assistantModel}` : 'Off'}</span>
          <Link href="/admin/copilot">Copilot settings</Link>
        </span>
      </div>
      <div className="actions">
        <Button kind="primary" busy={save.busy} onClick={() => void save.run()}>Save</Button>
      </div>
      <ErrorText error={save.error} />
      <Uploads title="Templates" kind="templates" accept=".docx,.xlsx,.pptx,.odt,.ods,.odp" />
      <Uploads title="Fonts" kind="fonts" accept=".ttf,.otf,.ttc" note="Hearth Office picks up new fonts when it restarts." />
    </div>
  )
}

type Upload = { id: number; name: string; size: number; kind?: string; ext?: string }

// Uploads lists the shared templates or the extra fonts, with upload and
// remove.
function Uploads({ title, kind, accept, note }: { title: string; kind: 'templates' | 'fonts'; accept: string; note?: string }) {
  const path = kind === 'templates' ? '/office/templates' : '/admin/office/fonts'
  const { data, reload } = useData(() => api<{ templates?: Upload[]; fonts?: Upload[] }>('GET', path))
  const input = useRef<HTMLInputElement>(null)
  const act = useAction(async (f: () => Promise<unknown>) => {
    await f()
    await reload()
  })
  const items = (kind === 'templates' ? data?.templates : data?.fonts) ?? []
  const upload = (file: File) => act.run(() => api('POST', `/admin/office/${kind}?name=${encodeURIComponent(file.name)}`, undefined, { raw: file, type: 'application/octet-stream' }))
  return (
    <div className="setting setting-block">
      <div className="setting-row">
        <span className="setting-label"><strong>{title}</strong></span>
        <Button icon="upload" busy={act.busy} onClick={() => input.current?.click()}>Upload</Button>
        <input ref={input} type="file" accept={accept} hidden onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) void upload(f) }} />
      </div>
      {items.length > 0 && (
        <ul className="office-uploads">
          {items.map((it) => (
            <li key={it.id}>
              <span>{it.name}{it.ext ? '.' + it.ext : ''}</span>
              <span className="muted">{size(it.size)}</span>
              <IconButton icon="trash" label={`Remove ${it.name}`} onClick={() => void act.run(() => api('DELETE', `/admin/office/${kind}/${it.id}`))} />
            </li>
          ))}
        </ul>
      )}
      {note && <span className="muted">{note}</span>}
      <ErrorText error={act.error} />
    </div>
  )
}
