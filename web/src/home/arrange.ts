// How a person's Customize choice (Boot.home.custom, the dashboard_layouts
// row) is applied to the sections the modules register: the same rule for
// every layout and for the Customize dialog itself.
import type { Schemas } from '../api/client'
import type { ComponentType } from 'react'
import type { HomeLayout, HomeSection, SectionProps } from '../shell/modules'
import type { Placed } from './load'

export type Custom = Schemas['Layout']

export const noCustom: Custom = { custom: false, order: [], hidden: [] }

// ordered puts sections in the person's order. One the stored order does
// not name (added since they chose) stands where its module puts it:
// right after the section before it in the registry, as a new app does
// in the app order.
export function ordered<S extends Pick<HomeSection, 'id'>>(sections: S[], custom: Custom): S[] {
  if (!custom.custom) return sections
  const at = new Map(custom.order.map((id, i) => [id, i]))
  const out = sections.filter((s) => at.has(s.id)).sort((a, b) => at.get(a.id)! - at.get(b.id)!)
  sections.forEach((s, i) => {
    if (at.has(s.id)) return
    // After the nearest registry neighbour before it that is placed.
    let after = -1
    for (let j = i - 1; j >= 0 && after < 0; j--) after = out.indexOf(sections[j])
    out.splice(after + 1, 0, s)
  })
  return out
}

// arrange is what shows: ordered, without the hidden ones.
export function arrange<S extends Pick<HomeSection, 'id'>>(sections: S[], custom: Custom): S[] {
  const hidden = new Set(custom.custom ? custom.hidden : [])
  return ordered(sections, custom).filter((s) => !hidden.has(s.id))
}

// saved is what Customize stores after the person ordered and hid the
// sections of the layout they are looking at: their new order and hidden
// list for these, and, untouched, what they chose before for sections
// this layout does not have (the one row serves all three layouts).
export function saved(prev: Custom, here: string[], order: string[], hidden: string[]): Pick<Custom, 'order' | 'hidden'> {
  const elsewhere = (id: string) => !here.includes(id)
  return { order: [...order, ...prev.order.filter(elsewhere)], hidden: [...hidden, ...prev.hidden.filter(elsewhere)] }
}

// place is what a layout draws: the shown sections in order, each with
// its slot and its component from the layout's chunk (a name the chunk
// does not export is left out, as from a newer server).
export function place(all: HomeSection[], custom: Custom, layout: HomeLayout, chunk: Record<string, unknown>): Placed[] {
  return arrange(all, custom).flatMap((s) => {
    const v = s.views[layout]!
    const Component = chunk[v.name] as ComponentType<SectionProps> | undefined
    return Component ? [{ id: s.id, title: s.title, slot: v.slot, Component }] : []
  })
}
