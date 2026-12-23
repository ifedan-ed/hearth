// The place in the editor's state where a page's tags are marked. Only
// this much is in Notes' screen: the marking itself (tagtext.ts) loads
// beside an open page and starts by putting its first Marks here.
import { Extension } from '@tiptap/core'
import { Plugin, PluginKey, type Transaction } from '@tiptap/pm/state'
import type { DecorationSet } from '@tiptap/pm/view'

export type Marks = { set: DecorationSet; next: (tr: Transaction) => Marks }
export const tagKey = new PluginKey<Marks | null>('notesTags')

export const TagMarks = Extension.create({
  name: 'notesTags',
  addProseMirrorPlugins: () => [new Plugin<Marks | null>({
    key: tagKey,
    state: { init: () => null, apply: (tr, m) => (tr.getMeta(tagKey) as Marks | undefined) ?? m?.next(tr) ?? null },
    props: { decorations: (s) => tagKey.getState(s)?.set },
  })],
})
