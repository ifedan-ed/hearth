// Administration, Talk: GIPHY's GIFs and stickers in the picker (a
// switch that needs GIPHY_API_KEY on the server), the sticker packs
// everyone can send from (internal/talk media.go), phone dial-in
// (AdminDialIn.tsx), the packs people brought in from Telegram
// (AdminSets.tsx) and the bots (bots/AdminBots.tsx), each of the last
// three its own chunk.
import { lazy, Suspense, useRef, useState } from 'react'
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useUsable } from '../../lib/usable'
import { Button, ErrorText, Field, IconButton, Loading, Switch, ask, useAction } from '../../ui/ui'
import { NotNow, NotSetUp } from '../../ui/waiting'
import '../settings/settings.css'
import './admin.css'

type Media = Schemas['TalkMedia']

const AdminBots = lazy(() => import('./bots/AdminBots'))
const AdminSets = lazy(() => import('./AdminSets'))
const AdminDialIn = lazy(() => import('./AdminDialIn'))

// upload sends one sticker with its size as this browser measures it.
async function upload(pack: number, f: File) {
  const bm = await createImageBitmap(f)
  const [w, h] = [bm.width, bm.height]
  bm.close()
  const name = f.name.replace(/\.[^.]+$/, '').slice(0, 100) || 'Sticker'
  const res = await fetch(`/api/v1/admin/talk/packs/${pack}/stickers?name=${encodeURIComponent(name)}&w=${w}&h=${h}`, {
    method: 'POST', body: f, credentials: 'same-origin', headers: { 'X-CSRF-Token': csrfToken(), 'Content-Type': 'application/octet-stream' },
  })
  if (!res.ok) throw new Error((await res.json().catch(() => ({}))).message || `${f.name} was not added`)
}

export default function TalkAdmin() {
  const { data, error, reload } = useData(() => api<Media>('GET', '/talk/media'))
  useUsable(data !== null || error !== null)
  const [name, setName] = useState('')
  const files = useRef<HTMLInputElement>(null)
  const [into, setInto] = useState(0)
  const gifs = useAction(async (on: boolean) => {
    await api('PUT', '/admin/talk/gifs', { on })
    await reload()
  })
  const add = useAction(async () => {
    await api('POST', '/admin/talk/packs', { name: name.trim() })
    setName('')
    await reload()
  })
  const put = useAction(async (list: FileList) => {
    // Those before one that was refused are in: the list shows them.
    try {
      for (const f of Array.from(list)) await upload(into, f)
    } finally {
      await reload()
    }
  })
  const drop = useAction(async (path: string, what: string) => {
    if (!(await ask(`Delete ${what}?`, 'Delete'))) return
    await api('DELETE', path)
    await reload()
  })
  if (error instanceof ApiError && error.code === 'talk_off') return <NotSetUp text="Talk is not set up on this server" settings="TALK" />
  if (error) return <NotNow error={error} retry={reload} />
  if (!data) return <Loading />
  return (
    <div className="stack">
      <div className="setting">
        <div className="setting-label"><span><strong>GIPHY</strong></span>{!data.canGifs && <span className="muted">GIPHY_API_KEY is not set</span>}</div>
        <Switch checked={data.gifs} label="GIPHY" disabled={!data.canGifs || gifs.busy} onChange={(v) => void gifs.run(v)} />
      </div>
      <ErrorText error={gifs.error} />
      <h2 className="talk-details-h">Sticker packs</h2>
      <form className="field-row" onSubmit={(e) => (e.preventDefault(), void add.run())}>
        <Field label="New pack" value={name} maxLength={100} onChange={(e) => setName(e.target.value)} />
        <Button type="submit" busy={add.busy} disabled={!name.trim()}>Add</Button>
      </form>
      <ErrorText error={add.error ?? put.error ?? drop.error} />
      <input ref={files} type="file" accept="image/png,image/webp,image/gif,image/jpeg" multiple hidden
        onChange={(e) => e.target.files?.length && void put.run(e.target.files).finally(() => (e.target.value = ''))} />
      {data.packs.map((p) => (
        <section key={p.id} className="talk-admin-pack" aria-label={p.name}>
          <div className="talk-admin-pack-head">
            <strong>{p.name}</strong>
            <span className="muted">{p.stickers.length}</span>
            <Button icon="plus" busy={put.busy && into === p.id} onClick={() => (setInto(p.id), files.current?.click())}>Stickers</Button>
            <IconButton icon="x" label={`Delete ${p.name}`} onClick={() => void drop.run(`/admin/talk/packs/${p.id}`, p.name)} />
          </div>
          <div className="talk-admin-stickers">
            {p.stickers.map((s) => (
              <span key={s.id} className="talk-admin-sticker">
                <img src={`/api/v1/talk/stickers/${s.id}`} alt={s.name} loading="lazy" />
                <IconButton icon="x" label={`Delete ${s.name}`} onClick={() => void drop.run(`/admin/talk/stickers/${s.id}`, s.name)} />
              </span>
            ))}
          </div>
        </section>
      ))}
      <Suspense fallback={<Loading />}><AdminDialIn /></Suspense>
      <Suspense fallback={<Loading />}><AdminSets /></Suspense>
      <Suspense fallback={<Loading />}><AdminBots /></Suspense>
    </div>
  )
}
