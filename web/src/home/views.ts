// How a module names its section's component in a layout: the slot, its
// place there, and the name of the export of that layout's chunk
// (home/<layout>/home-<layout>.ts). Only the names are written here, and
// the imports below are types: the registrations, which are on the first
// page, carry no section's code. A misspelt name fails the type check.
import type { SectionView } from '../shell/modules'

type Files = typeof import('./files/home-files')
type Overview = typeof import('./overview/home-overview')
type Today = typeof import('./today/home-today')
// The exports that are sections: every one but the layout, place and Customize.
type Names<M> = Exclude<keyof M, 'default' | 'place' | 'Customize'> & string

export const inFiles = (slot: 'main' | 'side', order: number, name: Names<Files>): SectionView => ({ slot, order, name })
export const inOverview = (order: number, name: Names<Overview>): SectionView => ({ slot: 'grid', order, name })
export const inToday = (slot: 'lead' | 'mid' | 'side' | 'foot', order: number, name: Names<Today>): SectionView => ({ slot, order, name })
