// The page for an address the person cannot open (NoAccess.tsx), fetched
// when one is met: the shell draws it for an app they do not have and for
// an address nothing owns, a screen for a thing it could not load.
import { lazyScreen } from './modules'

// Sign out is in the same chunk (signout.ts).
export const loadNoAccess = () => import('./NoAccess')
export const NoAccess = lazyScreen(loadNoAccess)
