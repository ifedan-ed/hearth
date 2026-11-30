// Settings and Admin: one screen each, built from the sections every
// module registers (modules/*.ts), as Nextcloud's settings list every
// app's sections. The navigation lists the sections; the open one loads
// its code on first visit.
import { Suspense, useEffect } from 'react'
import { navigate } from '../lib/router'
import { AppFrame, AppNavigation, NavItem, NavToggle } from '../ui/layout'
import { Loading } from '../ui/ui'
import type { ScreenProps, Section } from './modules'
import { useRegistry } from './registry'

function SectionsScreen({ kind, props }: { kind: 'settings' | 'admin'; props: ScreenProps }) {
  const registry = useRegistry()
  const user = props.boot.user!
  const sections: Section[] = kind === 'settings' ? registry.settings(user, props.boot.apps.map((a) => a.id)) : registry.admin(user)
  const base = `/${kind}/`
  const open = sections.find((s) => props.path === base + s.id || props.path.startsWith(base + s.id + '/'))
  const title = kind === 'settings' ? 'Settings' : 'Administration'
  useEffect(() => {
    if (!open && sections.length) navigate(base + sections[0].id, true)
  }, [open, sections, base])
  useEffect(() => {
    if (open) document.title = `${open.title} - ${title} - Hearth`
  }, [open, title])
  const nav = (
    <AppNavigation label={title} top={<h2 className="nav-title">{kind === 'settings' ? 'Personal' : 'Administration'}</h2>}>
      {sections.map((s) => <NavItem key={s.id} name={s.title} icon={s.icon} href={base + s.id} active={s === open} />)}
    </AppNavigation>
  )
  const Body = open?.component
  return (
    <AppFrame navigation={nav}>
      <div className="app-page settings-page">
        <div className="page-head">
          <NavToggle />
          <h1>{open?.title ?? title}</h1>
        </div>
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
