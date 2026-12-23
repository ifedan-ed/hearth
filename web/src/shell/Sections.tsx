// Settings and Admin: one screen each, built from the sections every
// module registers (modules/*.ts), every app's sections in one
// list. The navigation lists the sections; the open one loads
// its code on first visit. Every page has the same head (its icon in a
// tile, its title and one line of what it holds: ui/settings.tsx) on
// the page's grey, so each section's cards stand out as one.
import { Suspense, useEffect } from 'react'
import { navigate } from '../lib/router'
import { AppFrame, AppNavigation, NavItem, NavToggle } from '../ui/layout'
import { SettingsHead } from '../ui/settings'
import { Loading } from '../ui/ui'
import { NoAccess } from './noaccess'
import { adminSections } from '../screens/admin/sections'
import type { ScreenProps, Section } from './modules'
import { useRegistry } from './registry'
import { summaries } from './sectionSummaries'
// The sections' shared stylesheet, with the parts' styles in it.
import '../screens/settings/settings.css'

// The parts of a section (ui/settings.tsx), for the sections to import
// from here: so they stay in this chunk, which every section's page has
// loaded already, instead of a chunk of their own.
export { SettingRow, SettingsGroup, SettingsPad } from '../ui/settings'

function SectionsScreen({ kind, props }: { kind: 'settings' | 'admin'; props: ScreenProps }) {
  const registry = useRegistry()
  const user = props.boot.user!
  const sections: Section[] = kind === 'settings' ? registry.settings(user, props.boot.apps.map((a) => a.id)) : registry.admin(user, adminSections)
  const base = `/${kind}/`
  const at = (s: Section) => props.path === base + s.id || props.path.startsWith(base + s.id + '/')
  const open = sections.find(at)
  // A section there is, but not for this account (an admin's page for a
  // group's admin, the settings of an app that is off).
  const barred = !open && [...(kind === 'admin' ? adminSections : []), ...registry.modules.flatMap((m) => m[kind] ?? [])].some(at)
  const title = kind === 'settings' ? 'Settings' : 'Administration'
  useEffect(() => {
    if (!open && !barred && sections.length) navigate(base + sections[0].id, true)
  }, [open, barred, sections, base])
  useEffect(() => {
    if (open) document.title = `${open.title} - ${title} - Hearth Suite`
  }, [open, title])
  const nav = (
    <AppNavigation label={title} top={<h2 className="nav-title">{kind === 'settings' ? 'Personal' : 'Administration'}</h2>}>
      {sections.map((s) => <NavItem key={s.id} name={s.title} icon={s.icon} href={base + s.id} active={s === open} />)}
    </AppNavigation>
  )
  const Body = open?.component
  return (
    <AppFrame navigation={nav} className="settings-frame">
      <div className="app-page settings-page">
        <SettingsHead lead={<NavToggle />} icon={open?.icon ?? (kind === 'settings' ? 'settings' : 'shield')} title={open?.title ?? title}
          summary={open ? summaries[`${kind}/${open.id}`] : undefined} />
        {barred && <NoAccess what={kind === 'admin' ? 'admin' : 'setting'} />}
        {Body && <section aria-label={open!.title} className="settings-body"><Suspense fallback={<Loading />}><Body {...props} /></Suspense></section>}
      </div>
    </AppFrame>
  )
}

export function SettingsScreen(props: ScreenProps) {
  return <SectionsScreen kind="settings" props={props} />
}

export function AdminScreen(props: ScreenProps) {
  return <SectionsScreen kind="admin" props={props} />
}
