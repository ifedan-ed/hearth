// Talk (roadmap phase 9, internal/talk): Hearth's own encrypted chat. The
// registration gives the app and its settings; Talk's code, its worker and
// the crypto core load only when Talk opens.
import { currentBoot } from '../lib/boot'
import { lazyNamed, lazyScreen, type HearthModule } from '../shell/modules'

// Talk is on for this person (its app is in their list).
const on = () => !!currentBoot()?.apps.some((a) => a.id === 'talk')

export const talk: HearthModule = {
  id: 'talk', name: 'Talk', icon: 'chat', route: '/talk', order: 15, kind: 'app', group: 'communicate',
  screen: lazyScreen(() => import('../screens/talk/Talk')),
  settings: [{ id: 'talk', title: 'Talk', icon: 'chat', order: 26, component: lazyScreen(() => import('../screens/talk/Settings')) }],
  // A file's own chat, a section of its details; not for folders or files
  // in end-to-end folders (nor, by the pane, for Office documents: the
  // editor's own chat is theirs).
  fileActions: {
    details: [{ id: 'chat', label: 'Chat', order: 15, accepts: (it) => on() && !it.isDir && !it.crypt, component: lazyNamed(() => import('../screens/talk/FileChat'), 'FileChat') }],
  },
  // Messages in Standard chats, searched on the server.
  search: [{
    id: 'talk', name: 'Talk', order: 15,
    remote: async (term, _ctx, ask) => (await import('../screens/search/remotes')).talk(term, ask),
  }],
  // GIPHY's switch and the sticker packs.
  admin: [{ id: 'talk', title: 'Talk', icon: 'chat', order: 47, component: lazyScreen(() => import('../screens/talk/Admin')) }],
}
