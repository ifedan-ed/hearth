// Appearance: the person's own theme (light, dark, high contrast), the
// dyslexia font, their Home layout, the apps' order and which of them
// show, and, when the admins allow it, their own colour (internal/
// theming). There is no background of one's own: the signed-in pages
// stand on neutral surfaces, as Google's do. Changes show at once.
import { useRef } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { applyTheming, homeLayouts, useTheming } from '../../lib/theming'
import { useRegistry } from '../../shell/registry'
import { useUsable } from '../../lib/usable'
import { SettingRow, SettingsGroup, SettingsPad } from '../../shell/Sections'
import './settings.css'
import { Button, ErrorText, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { AppOrder } from './AppOrder'

type Personal = Schemas['Personal']

const themes: { id: Personal['theme']; label: string }[] = [
  { id: 'system', label: 'System' },
  { id: 'light', label: 'Light' },
  { id: 'dark', label: 'Dark' },
  { id: 'light-contrast', label: 'High contrast' },
  { id: 'dark-contrast', label: 'Dark high contrast' },
]

export function Appearance() {
  const mine = useData(() => api<Personal>('GET', '/me/theming'))
  // The instance's settings say whether people may pick colours (and what
  // "the instance's" is); members may read the public parts through Boot.
  const me = useData(() => api<Schemas['Boot']>('GET', '/auth/me'))
  useUsable(mine.data !== null)
  // Shown at once, so a second change made before the answer carries the
  // first too; only the last answer is taken. settle: a colour still being
  // dragged is sent once it rests.
  const last = useRef(0)
  const save = useAction(async (p: Personal, settle = false) => {
    const n = ++last.current
    mine.setData(p)
    if (settle) await new Promise((r) => setTimeout(r, 300))
    if (n !== last.current) return
    try {
      const next = await api<Personal>('PUT', '/me/theming', p)
      if (n !== last.current) return
      mine.setData(next)
    } catch (e) {
      if (n === last.current) void mine.reload()
      throw e
    }
    // The new colours' stylesheet and attributes, as the server makes them.
    applyTheming((await api<Schemas['Boot']>('GET', '/auth/me')).theming)
  })
  // The apps' order in use (the admins', while the person follows it).
  const live = useTheming().apps
  const registry = useRegistry()
  const p = mine.data
  if (!p || !me.data) return <Waiting error={mine.error ?? me.error} retry={() => Promise.all([mine.reload(), me.reload()])} />
  const set = (patch: Partial<Personal>, settle?: boolean) => void save.run({ ...p, ...patch }, settle)
  const effective = me.data.theming
  // The person's own list as just changed (shown before the server
  // answers), or the admins' while they follow it.
  const arrangement = p.apps.custom ? p.apps : live
  return (
    <div className="stack appearance">
      <SettingsGroup label="Theme">
      <SettingsPad>
      <fieldset className="choice block theme-choice">
        <legend>Theme</legend>
        {themes.map((t) => (
          <label key={t.id} className={`theme-card theme-${t.id}`}>
            <input type="radio" name="theme" checked={p.theme === t.id} onChange={() => set({ theme: t.id })} />
            <span className="theme-swatch" aria-hidden />
            <span>{t.label}</span>
          </label>
        ))}
      </fieldset>
      </SettingsPad>
      </SettingsGroup>
      <SettingsGroup label="Reading and Home">
      <SettingRow as="label" icon="textSize" title="Dyslexia font">
        <input type="checkbox" className="switch-box" checked={p.dyslexiaFont} onChange={(e) => set({ dyslexiaFont: e.target.checked })} />
      </SettingRow>
      <SettingRow as="label" icon="home" title="Home layout">
        <select aria-label="Home layout" value={p.homeLayout ?? 'instance'} onChange={(e) => set({ homeLayout: e.target.value as Personal['homeLayout'] })}>
          <option value="instance">The instance's</option>
          {(Object.keys(homeLayouts) as (keyof typeof homeLayouts)[]).map((k) => <option key={k} value={k}>{homeLayouts[k]}</option>)}
        </select>
      </SettingRow>
      {effective?.userTheming && (
        <SettingRow icon="palette" title="Primary colour">
          <input type="color" aria-label="Primary colour" value={p.primary === 'instance' ? effective?.primary ?? '#0082c9' : p.primary}
            onChange={(e) => set({ primary: e.target.value }, true)} />
          {p.primary !== 'instance' && <Button kind="ghost" onClick={() => set({ primary: 'instance' })}>Use the instance's</Button>}
        </SettingRow>
      )}
      </SettingsGroup>
      <AppOrder apps={registry.allApps(me.data, arrangement)} value={arrangement}
        onChange={(next) => set({ apps: { custom: true, ...next } })}
        onReset={p.apps.custom ? () => set({ apps: { custom: false, order: [], hidden: [] } }) : undefined} />
      <ErrorText error={save.error} />
    </div>
  )
}
