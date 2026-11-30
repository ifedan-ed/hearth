// The page's theming (the instance's, with the person's own on top), as
// the server sent it with the page (Boot.theming). The server already
// applied it: the theme attributes on <html>, the colours' stylesheet and
// the favicon arrive with the page (internal/web). This keeps it for the
// screens that show the name, logo, slogan and links.
import { useSyncExternalStore } from 'react'
import type { Schemas } from '../api/client'
import { syncThemeColor } from './viewport'

export type Theming = Schemas['Effective']

const defaults: Theming = { name: 'Hearth', slogan: '', primary: '#0082c9', theme: 'system', dyslexiaFont: false, userTheming: true, apps: { order: [], hidden: [] }, homeLayout: 'files', background: { kind: 'color', color: '#0082c9' }, signinDesign: 'split' }
let current: Theming = defaults
// Screens drawn from the theming (the header's apps, in their order) redraw on a change.
const listeners = new Set<() => void>()

// The Home layouts (web/src/home), as Appearance and Theming name them.
export const homeLayouts: Record<Theming['homeLayout'], string> = { files: 'Files first', overview: 'Overview', today: 'Today' }

export function setTheming(t: Theming | undefined) {
  current = t ?? defaults
  if (current.dyslexiaFont) loadDyslexiaFont()
  listeners.forEach((f) => f())
}

// The dyslexia font's face (its @font-face rule; the font file itself
// loads when text uses it) is fetched only for people who chose it in
// Appearance, so the first page does not carry it for everyone.
let fontRequested = false
function loadDyslexiaFont() {
  if (fontRequested) return
  fontRequested = true
  void import('@fontsource/opendyslexic/latin-400.css')
}

// useTheming is the theming for a component that must redraw when it
// changes (Appearance or the admins' Theming, without a reload).
export function useTheming(): Theming {
  return useSyncExternalStore((f) => {
    listeners.add(f)
    return () => listeners.delete(f)
  }, () => current)
}

export function theming(): Theming {
  return current
}

// applyTheming puts a new theming on the page without a reload (after
// signing in, or a change in Appearance or the admins' Theming): the
// attributes, the colours' stylesheet and the favicon, as the server would
// have sent them with the page.
export function applyTheming(t: Theming | undefined) {
  setTheming(t)
  const root = document.documentElement
  root.dataset.theme = current.theme
  if (current.dyslexiaFont) root.dataset.font = 'dyslexia'
  else delete root.dataset.font
  const sheet = document.querySelector<HTMLLinkElement>('link[rel="stylesheet"][href^="/api/v1/theming/"]')
  if (current.stylesheetUrl) {
    const link = sheet ?? document.head.appendChild(Object.assign(document.createElement('link'), { rel: 'stylesheet' }))
    if (link.getAttribute('href') !== current.stylesheetUrl) {
      link.href = current.stylesheetUrl
      link.addEventListener('load', syncThemeColor, { once: true })
    }
  } else sheet?.remove()
  syncThemeColor()
  const icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  if (icon) icon.href = current.faviconUrl || '/favicon.svg'
}
