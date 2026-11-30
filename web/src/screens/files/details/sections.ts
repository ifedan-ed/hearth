// The Files module's own sections of the details pane, gathered so they
// load as one chunk when the pane first opens: Sharing is open then, and
// the others are a click away, so each of them as its own chunk cost a
// request on that click (measured: performance.md, "A file's details
// pane"). Other modules' sections stay chunks of their own.
export { SharingSection } from '../Sharing'
export { ActivitySection } from './activity'
export { VersionsSection } from './versions'
export { CommentsSection } from './comments'
export { TagsSection } from './tags'
