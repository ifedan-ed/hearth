// What the header's buttons open: the launcher, the notifications list
// and the account card, in one chunk of their own with their stylesheet.
// The header (Header.tsx) loads it when the page is idle, before anyone
// can reach for a button, so a menu is on screen in the frame after the
// press without its code being part of the first page.
// menus.css carries the dialogs' phone sheets (ui/sheet.css, built into
// it), so they come with this idle chunk rather than the first page,
// without a stylesheet request of their own.
import './menus.css'

export { closeFor } from './bellChange'
export { AccountCard } from './AccountCard'
export { Launcher } from './Launcher'
export { default as Notifications } from './Notifications'
