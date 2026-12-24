// Talk (roadmap phase 9, internal/talk): Hearth's own encrypted chat. The
// registration gives the app and its settings; Talk's code, its worker and
// the crypto core load only when Talk opens.
import { currentBoot } from '../lib/boot'
import { type HearthModule, lazyRemote, lazyScreen } from '../shell/modules'

// The right to share a file on (screens/files/fapi.ts, P.share), as a
// number: fapi is not on the first page.
const SHARE = 16

// Talk is on for this person (its app is in their list).
const on = () => !!currentBoot()?.apps.some((a) => a.id === 'talk')

export const talk: HearthModule = {
  id: 'talk', name: 'Talk', icon: 'chat', route: '/talk', order: 15, kind: 'app', group: 'communicate',
  screen: lazyScreen(() => import('../screens/talk/Talk')),
  settings: [{ id: 'talk', title: 'Talk', icon: 'chat', order: 26, component: lazyScreen(() => import('../screens/talk/Settings')) }],
  // Send to a chat: files shared with a chat's members and shown there as
  // cards, as the chat's own Share from Files. Not from end-to-end folders.
  fileActions: {
    selection: [{ id: 'talk-send', label: 'Send to a chat', icon: 'chat', order: 70,
      accepts: (items) => on() && items.every((it) => !it.isDir && !it.crypt && !it.virus && !!(it.permissions & SHARE)),
      dialog: lazyScreen(() => import('../screens/talk/SendToChat')) }],
  },
  // Messages in Standard chats, searched on the server.
  search: [{
    id: 'talk', name: 'Talk', order: 15,
    remote: lazyRemote(() => import('../screens/search/remotes'), 'talk'),
  }],
  // GIPHY's switch and the sticker packs.
  admin: [{ id: 'talk', title: 'Talk', icon: 'chat', order: 47, component: lazyScreen(() => import('../screens/talk/Admin')) }],
}
