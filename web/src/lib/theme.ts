// The person's theme (Appearance): light, dark, the system's, or high
// contrast. It is kept with their account (internal/theming), so every
// device and the first paint of every page follow it; the quick switch in
// the user menu and the Appearance settings both save it here.
import { api, type Schemas } from '../api/client'
import { applyTheming, theming } from './theming'

export type Theme = Schemas['Personal']['theme']

export function currentTheme(): Theme {
  return theming().theme as Theme
}

// setTheme saves the theme and shows it at once.
export async function setTheme(t: Theme) {
  applyTheming({ ...theming(), theme: t })
  const p = await api<Schemas['Personal']>('GET', '/me/theming')
  await api('PUT', '/me/theming', { ...p, theme: t })
}
