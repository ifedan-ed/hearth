// The "Files first" layout as one file of the build: its frame and every
// section a module registers for it (modules/*.ts name these exports).
// A module that adds a section adds its component beside the others and
// its name here.
export { default } from './Layout'
// How the person's Customize choice places the sections (with the
// layout, so the first page carries none of it).
export { place } from '../arrange'
// Customize comes with the layout too: one chunk with what it shares
// with the layouts (arrange.ts), not a chunk of its own.
export { Customize } from '../Customize'
export { Agenda, Cards, Favourites, Notes, Recent, Shared, Spaces, Storage, Tasks, Unread } from './sections'
