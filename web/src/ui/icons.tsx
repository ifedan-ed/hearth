// The app's icons: Material Design Icons (Pictogrammers, Apache-2.0), one
// set for every screen, so Hearth's screens read the same. Each
// icon is one inline SVG path imported by name from @mdi/js (the bundler
// keeps only the paths named), so no icon font or sprite loads.
//
// MDI paths are larger than hand-drawn ones, so they come in two parts:
// the ones the first page and the header need are here; the rest
// (ui/iconsMore.ts) load with the first app screen (shell/modules.ts
// waits for them before drawing one), keeping the first page as light as
// it was.
import {
  mdiAccountGroupOutline, mdiAccountOutline, mdiBellOutline, mdiCalendarBlankOutline, mdiCalendarToday, mdiCheck, mdiCheckboxMarkedOutline, mdiClockOutline, mdiClose, mdiCogOutline, mdiDotsGrid, mdiDotsHorizontal, mdiEmailOutline, mdiFileOutline, mdiFolder, mdiFolderPlusOutline, mdiInformationOutline, mdiKeyOutline, mdiLogout, mdiMagnify, mdiMenu, mdiMessageOutline, mdiMonitor, mdiPhoneOutline, mdiPlus, mdiShieldOutline, mdiViewDashboardOutline, mdiWeatherNight, mdiWeatherSunny,
  mdiWeb,
  mdiFolderOutline, mdiContactsOutline,
  mdiImageMultipleOutline,
  mdiFilePdfBox, mdiCreation, mdiNotebookOutline, mdiCardsOutline, mdiBookshelf,
  mdiEye, mdiEyeOff,
  mdiCalendarAccountOutline, mdiTable, mdiClipboardTextOutline, mdiVideoOutline,
} from '@mdi/js'
import { useEffect, useState } from 'react'
import type { more } from './iconsMore'

// The names the screens use, each mapped to its MDI path. Names describe
// the meaning (trash, share), not the drawing, so a different drawing can
// be chosen in one place.
const core = {
  // The PDF app, in the launcher.
  pdf: mdiFilePdfBox,
  menu: mdiMenu,
  search: mdiMagnify,
  bell: mdiBellOutline,
  dashboard: mdiViewDashboardOutline,
  users: mdiAccountGroupOutline,
  settings: mdiCogOutline,
  shield: mdiShieldOutline,
  // Passwords, in the launcher.
  key: mdiKeyOutline,
  // Photos, in the launcher.
  photos: mdiImageMultipleOutline,
  logout: mdiLogout,
  sun: mdiWeatherSunny,
  moon: mdiWeatherNight,
  monitor: mdiMonitor,
  plus: mdiPlus,
  x: mdiClose,
  check: mdiCheck,
  user: mdiAccountOutline,
  folder: mdiFolder,
  file: mdiFileOutline,
  calendar: mdiCalendarBlankOutline,
  clock: mdiClockOutline,
  grid: mdiDotsGrid,
  more: mdiDotsHorizontal,
  info: mdiInformationOutline,
  folderPlus: mdiFolderPlusOutline,
  // The sign-in page's password field: show and hide what was typed.
  eye: mdiEye,
  eyeOff: mdiEyeOff,
  contacts: mdiContactsOutline,
  // Files as an app (the launcher, its widget): outlined,
  // as the other apps' icons; folders in lists keep the filled one.
  files: mdiFolderOutline,
  checkSquare: mdiCheckboxMarkedOutline,
  phone: mdiPhoneOutline,
  mail: mdiEmailOutline,
  calendarDay: mdiCalendarToday,
  chat: mdiMessageOutline,
  // Spaces, in the launcher.
  spaces: mdiWeb,
  // The Copilot: its app icon and its panel's button, on every page.
  sparkles: mdiCreation,
  // Notes, in the launcher.
  notes: mdiNotebookOutline,
  // Deck, in the launcher and the dashboard's widget.
  deck: mdiCardsOutline,
  // References, in the launcher.
  references: mdiBookshelf,
  // Appointments, in the launcher.
  appointments: mdiCalendarAccountOutline,
  // Tables, in the launcher.
  tables: mdiTable,
  // Forms, in the launcher.
  forms: mdiClipboardTextOutline,
  // Meetings, in the launcher.
  video: mdiVideoOutline,
}

export type IconName = keyof typeof core | keyof typeof more

// firstPageIcon says whether an icon is drawn before the rest have
// loaded: what the header, the launcher and the dashboard may use (a
// test holds every registration to it, so an app never shows blank).
export const firstPageIcon = (name: IconName): boolean => name in core

// The rest of the icons, once loaded.
let extra: Partial<Record<IconName, string>> = {}
let loading: Promise<void> | null = null

// loadIcons fetches the rest of the icons once; app screens wait for it.
export function loadIcons(): Promise<void> {
  loading ??= import('./iconsMore').then((m) => {
    extra = m.more
  })
  return loading
}

// useMoreIcons brings the rest of the icons to a part of the first page
// that may draw any of them (the header's search results, the
// dashboard's Customize), once `when` is true, and redraws when they are
// there. App screens need none of this: lazyScreen waits for the icons.
export function useMoreIcons(when: boolean) {
  const [, redraw] = useState(false)
  useEffect(() => {
    if (when) void loadIcons().then(() => redraw(true))
  }, [when])
}

// Filled forms for icons that show a state (a starred file, a starred
// message): `filled` picks the icon named <name>Filled where one exists.

export function Icon({ name, size = 20, label, filled }: { name: IconName; size?: number; label?: string; filled?: boolean }) {
  const d = (filled && extra[`${name}Filled` as IconName]) || (core as Partial<Record<IconName, string>>)[name] || extra[name]
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" aria-hidden={label ? undefined : true}
      role={label ? 'img' : undefined} aria-label={label} className="icon">
      {d && <path d={d} />}
    </svg>
  )
}
