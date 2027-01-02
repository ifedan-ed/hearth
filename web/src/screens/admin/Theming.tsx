// Theming (admins): the instance's name, slogan, primary colour, the
// sign-in design with a live preview and the sign-in page's background
// (the signed-in pages stand on neutral surfaces and take none), images
// and links, the default Home layout and the apps' default order. Every
// field shows the value in use, Hearth's defaults included, and a reset
// puts one default back. The sync apps take the same values from the
// capabilities.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { applyTheming, homeLayouts } from '../../lib/theming'
import { useUsable } from '../../lib/usable'
import type { ScreenProps } from '../../shell/modules'
import { arrange } from '../../shell/appOrder'
import { useRegistry } from '../../shell/registry'
import { Button, ErrorText, Field, IconButton, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { AppOrder } from '../settings/AppOrder'
import { SigninPreview } from './SigninPreview'
import '../settings/settings.css'

type Instance = Schemas['Instance']

// Hearth's defaults (internal/theming, migration 00016).
const DEFAULT_PRIMARY = '#0082c9'

const images: { kind: 'logo' | 'logoheader' | 'favicon' | 'background'; label: string }[] = [
  { kind: 'logo', label: 'Logo' },
  { kind: 'logoheader', label: 'Header logo' },
  { kind: 'favicon', label: 'Favicon' },
  { kind: 'background', label: 'Background image' },
]

// The sign-in designs (screens/signin), as the setting names them, and
// where each puts the admins' background (never under any text).
type Design = NonNullable<Instance['signinDesign']>
const signinDesigns: Record<Design, { label: string; background: string }> = {
  split: { label: 'Split', background: 'Background beside the form' },
  card: { label: 'Card', background: 'Background behind the card' },
  photo: { label: 'Photo', background: 'Background in place of the photo' },
}

// same: two lists of ids are equal.
const same = (a: string[] | null, b: string[]) => a?.length === b.length && b.every((x, i) => x === a[i])

// isDefaultOrder: a stored order is Hearth's default when, with the apps
// it does not name put beside their neighbours (as everywhere: an app
// added after the list was written, Photos), it is the default order.
const isDefaultOrder = (stored: string[] | null, def: string[]) =>
  same(arrange(def.map((id) => ({ id })), { order: stored ?? [], hidden: [] }).map((a) => a.id), def)

export function Theming({ boot }: ScreenProps) {
  const registry = useRegistry()
  const { data, error, reload, setData } = useData(() => api<Instance>('GET', '/theming'))
  const [form, setForm] = useState<Instance | null>(null)
  useEffect(() => setForm((f) => f ?? data), [data])
  // An image is saved at once and the rest with Save: what is changed in
  // the form and not saved stays.
  const pictures = (now: Instance) => {
    setData(now)
    setForm((f) => f && { ...f, images: now.images, backgroundKind: f.backgroundKind === 'image' && !now.images.background ? now.backgroundKind : f.backgroundKind })
  }
  useUsable(data !== null)
  // After a change the page takes the new look at once.
  const refresh = async () => applyTheming((await api<Schemas['Boot']>('GET', '/auth/me')).theming)
  const save = useAction(async (next: Instance) => {
    const now = await api<Instance>('PUT', '/theming', next)
    setData(now)
    setForm(now)
    await refresh()
    toast('Saved')
  })
  const upload = useAction(async (kind: string, f: File) => {
    pictures(await api<Instance>('PUT', `/theming/images/${kind}`, undefined, { raw: f }))
    await refresh()
  })
  const remove = useAction(async (kind: string) => {
    pictures(await api<Instance>('DELETE', `/theming/images/${kind}`))
    await refresh()
  })
  if (!form) return <Waiting error={error} retry={reload} />
  const set = (patch: Partial<Instance>) => setForm({ ...form, ...patch })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run(form)
  }
  return (
    <form className="stack narrow theming" onSubmit={submit}>
      <Field label="Name" required maxLength={64} value={form.name} onChange={(e) => set({ name: e.target.value })} />
      <Field label="Slogan" maxLength={120} value={form.slogan} onChange={(e) => set({ slogan: e.target.value })} />
      <div className="field">
        <label htmlFor="theming-primary">Primary colour</label>
        <span className="row">
          <input id="theming-primary" type="color" value={form.primary} onChange={(e) => set({ primary: e.target.value })} />
          <code>{form.primary}</code>
          {form.primary !== DEFAULT_PRIMARY && <IconButton icon="restore" label={`Reset to ${DEFAULT_PRIMARY}`} onClick={() => set({ primary: DEFAULT_PRIMARY })} />}
        </span>
      </div>
      <fieldset className="choice">
        <legend>Sign-in design</legend>
        {(Object.keys(signinDesigns) as Design[]).map((k) => (
          <label key={k}><input type="radio" name="signin-design" checked={form.signinDesign === k} onChange={() => set({ signinDesign: k })} />{signinDesigns[k].label}</label>
        ))}
      </fieldset>
      <SigninPreview design={form.signinDesign ?? 'split'} />
      <fieldset className="choice">
        <legend>{signinDesigns[form.signinDesign ?? 'split'].background}</legend>
        <label><input type="radio" name="bg" checked={form.backgroundKind === 'default'} onChange={() => set({ backgroundKind: 'default' })} />The design's own</label>
        <label><input type="radio" name="bg" checked={form.backgroundKind === 'color'} onChange={() => set({ backgroundKind: 'color' })} />Colour</label>
        <label><input type="radio" name="bg" checked={form.backgroundKind === 'image'} disabled={!form.images.background}
          onChange={() => set({ backgroundKind: 'image' })} />Background image</label>
      </fieldset>
      <div className="field">
        <label htmlFor="theming-bg">Background colour</label>
        <span className="row">
          <input id="theming-bg" type="color" value={form.backgroundColor} onChange={(e) => set({ backgroundColor: e.target.value })} />
          <code>{form.backgroundColor}</code>
          {form.backgroundColor !== DEFAULT_PRIMARY && <IconButton icon="restore" label={`Reset to ${DEFAULT_PRIMARY}`} onClick={() => set({ backgroundColor: DEFAULT_PRIMARY })} />}
        </span>
      </div>
      <Field label="Legal notice link" type="url" placeholder="https://" maxLength={500} value={form.imprintUrl} onChange={(e) => set({ imprintUrl: e.target.value })} />
      <Field label="Privacy policy link" type="url" placeholder="https://" maxLength={500} value={form.privacyUrl} onChange={(e) => set({ privacyUrl: e.target.value })} />
      <fieldset className="choice">
        <legend>Home layout</legend>
        {(Object.keys(homeLayouts) as NonNullable<Instance['homeLayout']>[]).map((k) => (
          <label key={k}><input type="radio" name="home-layout" checked={form.homeLayout === k} onChange={() => set({ homeLayout: k })} />{homeLayouts[k]}</label>
        ))}
      </fieldset>
      <AppOrder apps={registry.allApps(boot, form.apps)} value={form.apps} onChange={(apps) => set({ apps })}
        onReset={isDefaultOrder(form.apps.order, registry.defaultOrder) && !form.apps.hidden?.length ? undefined : () => set({ apps: { order: registry.defaultOrder, hidden: [] } })} />
      <label className="check-row">
        <input type="checkbox" checked={form.userTheming} onChange={(e) => set({ userTheming: e.target.checked })} />
        People may choose their own colour
      </label>
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>

      <h2 className="section-title">Images</h2>
      <ul className="list theming-images">
        {images.map((im) => {
          const v = data?.images[im.kind]
          return (
            <li key={im.kind}>
              <span className="list-main">
                <span className="theming-thumb">
                  {v ? <img src={`/api/v1/theming/images/${im.kind}?v=${v}`} alt="" />
                    : im.kind === 'background' ? <span className="theming-none" /> : <img src="/favicon.svg" alt="" />}
                </span>
                <span className="list-text">
                  <span className="list-title">{im.label}</span>
                  <span className="muted">{v ? 'Uploaded' : im.kind === 'logo' || im.kind === 'logoheader' ? 'Default: the name' : im.kind === 'favicon' ? 'Default: Hearth' : 'Default: none'}</span>
                </span>
              </span>
              <label className="btn">
                Upload
                <input type="file" accept="image/png,image/jpeg,image/webp,image/gif,image/svg+xml,.ico" hidden aria-label={`Upload ${im.label.toLowerCase()}`}
                  onChange={(e) => { const f = e.target.files?.[0]; if (f) void upload.run(im.kind, f); e.target.value = '' }} />
              </label>
              {v && <IconButton icon="trash" label={`Remove ${im.label.toLowerCase()}`} onClick={() => void remove.run(im.kind)} />}
            </li>
          )
        })}
      </ul>
      <ErrorText error={upload.error || remove.error} />
    </form>
  )
}
