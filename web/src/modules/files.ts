// Files: the file browser, its settings and admin sections (external
// storage, virus scan), file search, and the Files extension points it
// fills itself: the New menu, the viewer and the details pane's sections.
import { api, type Schemas } from '../api/client'
import { lazyNamed, lazyScreen, pageQuery, type HearthModule } from '../shell/modules'
import { inFiles, inOverview, inToday } from '../home/views'
import { isArchive, isMarkdown, pathOf, placeOf, TEXT_MAX } from '../screens/files/paths'
import { canPickFolders } from '../screens/files/dropcapture'

const sections = () => import('../screens/files/details/sections')
const storage = () => import('../screens/storage/Mounts')

// The new text and Markdown file dialogs, loaded when one is chosen.
const newText = () => import('../screens/files/NewText')

export const files: HearthModule = {
  id: 'files', name: 'Files', icon: 'files', route: '/files', order: 50, kind: 'app', group: 'work',
  screen: lazyScreen(() => import('../screens/files/Files')),
  // What a Files address shows, for the Copilot's panel ("this folder").
  describe: (path) => (path === '/files' || path.startsWith('/files/all') ? `Files, folder ${pathOf(path)}` : 'Files'),
  // Documents, spreadsheets and presentations join this row from the
  // Office module (modules/office.ts).
  nav: [
    { id: 'all', title: 'All files', icon: 'folder', href: '/files' },
    { id: 'recent', title: 'Recent', icon: 'clock', href: '/files/recent' },
    { id: 'favourites', title: 'Favourites', icon: 'star', href: '/files/favourites' },
    { id: 'shared', title: 'Shared', icon: 'share', href: '/files/shared' },
    { id: 'spaces', title: 'Spaces', icon: 'spaces', href: '/files/spaces' },
    { id: 'tags', title: 'Tags', icon: 'tag', href: '/files/tags' },
    { id: 'activity', title: 'Activity', icon: 'activity', href: '/files/activity' },
  ],
  sections: [
    { id: 'recent-files', title: 'Recent files', icon: 'files', views: { files: inFiles('main', 10, 'Recent'), today: inToday('foot', 10, 'Files') } },
    { id: 'shared', title: 'Shared with you', icon: 'users', views: { files: inFiles('main', 20, 'Shared') } },
    { id: 'favourites', title: 'Favourites', icon: 'folder', views: { files: inFiles('main', 30, 'Favourites') } },
    { id: 'storage', title: 'Storage', icon: 'files', views: { files: inFiles('side', 60, 'Storage'), overview: inOverview(10, 'Storage') } },
    { id: 'activity', title: 'Recent activity', icon: 'clock', views: { overview: inOverview(20, 'Activity') } },
    { id: 'sharing', title: 'Shared by you', icon: 'users', views: { overview: inOverview(30, 'Sharing') } },
  ],
  firstSteps: [
    { id: 'upload', label: 'Upload your first files', icon: 'files', order: 10, upload: true, done: (s) => s.files },
    { id: 'share', label: 'Share a folder with someone', icon: 'users', order: 40, href: '/files', done: (s) => s.shares },
  ],
  settings: [
    // The upload folder (Home's Upload; a link's file by default).
    { id: 'files', title: 'Files', icon: 'files', order: 58, component: lazyNamed(() => import('../screens/files/Settings'), 'FilesSettings'), visible: (u) => u.kind !== 'guest' },
    { id: 'storage', title: 'External storage', icon: 'monitor', order: 60, component: lazyNamed(storage, 'PersonalStorage'), visible: (u) => u.kind !== 'guest' },
    { id: 'search', title: 'Search', icon: 'search', order: 62, component: lazyNamed(() => import('../screens/search/Personal'), 'PersonalIndex'), visible: (u) => u.kind !== 'guest' },
  ],
  admin: [
    { id: 'storage', title: 'External storage', icon: 'monitor', order: 40, component: lazyNamed(storage, 'AdminStorage') },
    { id: 'links', title: 'Uploads from links', icon: 'link', order: 44, component: lazyNamed(() => import('../screens/admin/Links'), 'LinkUploads') },
    { id: 'scan', title: 'Virus scan', icon: 'shield', order: 45, component: lazyNamed(() => import('../screens/admin/Scanner'), 'Scanner') },
    { id: 'archives', title: 'Archives', icon: 'archive', order: 46, component: lazyNamed(() => import('../screens/admin/Archives'), 'Archives') },
    { id: 'index', title: 'Search index', icon: 'search', order: 47, component: lazyNamed(() => import('../screens/search/Admin'), 'SearchIndex') },
  ],
  search: [{
    id: 'files', name: 'Files', order: 20, launcher: true,
    remote: async (term, _ctx, ask) => {
      const f = await api<Schemas['SearchFilesOutputBody']>('GET', `/files/search?q=${encodeURIComponent(term)}${pageQuery(ask)}`)
      return {
        items: (f.items ?? []).map((it) => ({
          href: '/files/all' + it.path.split('/').map(encodeURIComponent).join('/'), title: it.name,
          // A file shared with the person but not in their files says so.
          sub: it.notInMyFiles ? placeOf(it.path) : it.path.slice(0, it.path.lastIndexOf('/')) || '/', icon: it.isDir ? 'folder' : 'file',
        })),
        next: f.next,
      }
    },
  }, {
    // The content index (internal/index): words inside files and notes,
    // with the matched passage; a PDF opens at the passage's page. The
    // words and titles only: what was typed shows marked in the passage,
    // and half a word typed does not list whatever is nearest in meaning
    // (the Copilot's search uses both).
    id: 'contents', name: 'In contents', order: 25, few: 6,
    remote: async (term, _ctx, ask) => (await import('../screens/search/contents')).contents(term, ask),
  }],
  fileActions: {
    newFile: [
      { id: 'upload', label: 'Upload files', icon: 'upload', order: 10, run: (c) => c.uploadFiles() },
      // Only where the browser can pick a folder (not iOS Safari).
      { id: 'upload-folder', label: 'Upload folder', icon: 'folderUp', order: 20, run: (c) => c.uploadFolder(), visible: () => canPickFolders() },
      // Downloaded by the server in the background (internal/linkupload).
      { id: 'link', label: 'From a link…', icon: 'link', order: 25, dialog: lazyNamed(() => import('../screens/files/LinkDialog'), 'LinkFromFiles'), visible: (b) => b.user?.kind !== 'guest' },
      { id: 'folder', label: 'New folder', icon: 'folderPlus', order: 30, run: (c) => c.mkdir() },
      // Plain text and Markdown, opened in Files' own editors.
      { id: 'text', label: 'New text file', icon: 'file', order: 32, dialog: lazyNamed(newText, 'NewTextFile') },
      { id: 'markdown', label: 'New Markdown file', icon: 'file', order: 33, dialog: lazyNamed(newText, 'NewMarkdownFile') },
    ],
    // The viewer takes every file: what it cannot show it offers as a
    // download. A module that opens a kind better registers a lower order:
    // Markdown files open formatted, with an editor (up to the size the
    // viewer shows text; larger ones download).
    openWith: [
      { id: 'markdown', order: 90, accepts: (it) => !it.isDir && isMarkdown(it.name) && it.size <= TEXT_MAX && !it.crypt, component: lazyNamed(() => import('../screens/files/markdown/MarkdownFile'), 'MarkdownFile') },
      { id: 'viewer', order: 100, accepts: () => true, component: lazyNamed(() => import('../screens/files/Viewer'), 'Viewer') },
    ],
    // The details pane's own sections, Sharing first (what people open
    // it for most), one chunk for the five. Other modules slot theirs
    // between by order: an archive's contents 12, encryption 15, signatures 35, picture 60, PDF 70.
    details: [
      { id: 'sharing', label: 'Sharing', order: 10, component: lazyNamed(sections, 'SharingSection') },
      { id: 'activity', label: 'Activity', order: 20, component: lazyNamed(sections, 'ActivitySection') },
      { id: 'versions', label: 'Versions', order: 30, accepts: (it) => !it.isDir, component: lazyNamed(sections, 'VersionsSection') },
      { id: 'comments', label: 'Comments', order: 40, count: (it) => it.comments, component: lazyNamed(sections, 'CommentsSection') },
      { id: 'tags', label: 'Tags', order: 50, count: (it) => it.tags.length, component: lazyNamed(sections, 'TagsSection') },
      // An archive's contents: its own chunk, fetched when opened.
      { id: 'contents', label: 'Contents', order: 12, accepts: (it) => !it.isDir && !it.crypt && isArchive(it.name),
        component: lazyNamed(() => import('../screens/files/archives/Contents'), 'ContentsSection') },
    ],
  },
}
