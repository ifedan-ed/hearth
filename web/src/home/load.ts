// The Home layouts' chunks: each layout (web/src/home/<layout>) is a
// chunk of its own, holding its frame and every section component it
// draws, so the first page carries none of them and a layout nobody
// chose is never fetched. The server links the chosen one in the page
// (internal/web, Page.Preload), and main.tsx waits for it before the
// first drawing, so Home draws whole at once.
import type { ComponentType, ReactNode } from 'react'
import type { Boot } from '../api/client'
import type { FirstStep, HomeData, HomeLayout, SectionProps } from '../shell/modules'

// A section as a layout draws it: where, and with what.
export type Placed = { id: string; title: string; slot: string; Component: ComponentType<SectionProps> }
// A first step with its icon already drawn (by Home's frame, which has
// the first page's icons): the layouts' shared code (parts.tsx) then
// imports nothing from the first page but React, the router and the API
// client, so the bundler does not split the first page's own code into
// extra chunks for it (measured: 2.4 KB more and three requests).
export type Step = FirstStep & { glyph: ReactNode }
// What every layout is given. embedded: drawn inside another screen
// (Settings, Account), which has its own frame and heading.
export type LayoutProps = { boot: Boot; data: HomeData; sections: Placed[]; steps: Step[]; reload: () => void; customize: () => void; embedded: boolean }
// A layout's chunk: the layout as its default export, its sections by
// the names the registrations give (home/views.ts).
export type LayoutChunk = { default: ComponentType<LayoutProps>; place: typeof import('./arrange').place; Customize: typeof import('./Customize').Customize } & Record<string, unknown>

const chunks: Record<HomeLayout, () => Promise<LayoutChunk>> = {
  files: () => import('./files/home-files'),
  overview: () => import('./overview/home-overview'),
  today: () => import('./today/home-today'),
}

const loaded: Partial<Record<HomeLayout, LayoutChunk>> = {}
const loading: Partial<Record<HomeLayout, Promise<LayoutChunk>>> = {}

// loadLayout fetches a layout's chunk once.
export function loadLayout(layout: HomeLayout): Promise<LayoutChunk> {
  return (loading[layout] ??= chunks[layout]().then((m) => (loaded[layout] = m)))
}

// loadedLayout is the chunk when it is already here, so Home can draw it
// in its first render.
export const loadedLayout = (layout: HomeLayout): LayoutChunk | undefined => loaded[layout]
