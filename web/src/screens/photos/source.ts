// What the timeline and the viewer draw from: Hearth's own photos (api.ts,
// Library) and a person's Immich (screens/immich/library.ts) are each one
// of these, so both sides of Photos share every part of the screen.
import type { Layout } from './timeline/layout'

/** One photo, once its data is here. id is Hearth's number or Immich's id. */
export type Shown = { id: number | string; key: string; hash: string; flags: number; taken: number; duration: number }

export interface Source {
  readonly count: number
  /** The headed sections, newest first: each one's day (none: no headings, no scrubber) and how many photos it holds. */
  readonly spine: { days: number[]; counts: number[] }
  /** Each photo's shape (layout.ts, shapeRatio). */
  readonly shapes: Uint8Array
  /** Goes up when shapes given as a guess are corrected: the layout is made again. */
  readonly rev?: number
  /** Whether photo i's data is here, and the fetch that brings it (once for all who ask). */
  window(i: number): unknown
  load(i: number): Promise<unknown>
  at(i: number): Shown | undefined
  /** A photo's picture: the grid's, or the viewer's. */
  src(it: Shown, tier: 'grid' | 'preview'): string
  /** Where to scroll so that what is on screen stays there in a layout made again; had: the photos whose data was here in the old one. */
  keep?(old: Layout, now: Layout, top: number, height: number, had: ReadonlySet<number>): number
}
