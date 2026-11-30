// Dictate into a ProseMirror editor (Notes' pages, Mail's composer). The
// editor's document is ProseMirror's, not the DOM's, so words go in as
// editor transactions (and so reach the other editors through co-editing
// like typing does); the grey words still being heard are a widget
// decoration that follows the document's changes, never part of it.
// DictateInterim goes into the editor's extensions, EditorTarget into
// DictateButton's makeTarget.
import { Extension, type Editor } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'
import { joinText } from './join'
import type { DictateTarget } from './target'

// Dictate's words still being heard: a grey widget at a place that
// follows the document's changes (set with the 'dictate' meta).
export const dictateKey = new PluginKey<{ pos: number; text: string } | null>('dictate')
export const DictateInterim = Extension.create({
  name: 'dictateInterim',
  addProseMirrorPlugins: () => [
    new Plugin<{ pos: number; text: string } | null>({
      key: dictateKey,
      state: {
        init: () => null,
        apply: (tr, v) => {
          const meta = tr.getMeta(dictateKey)
          if (meta !== undefined) return meta
          return v ? { pos: tr.mapping.map(v.pos), text: v.text } : v
        },
      },
      props: {
        decorations: (state) => {
          const v = dictateKey.getState(state)
          if (!v || !v.text) return null
          return DecorationSet.create(state.doc, [Decoration.widget(v.pos, () => {
            const s = document.createElement('span')
            s.className = 'dictate-interim'
            s.textContent = v.text
            return s
          }, { side: 1 })])
        },
      },
    }),
  ],
})

export class EditorTarget implements DictateTarget {
  constructor(private readonly editor: Editor) {
    const { view } = editor
    view.dispatch(view.state.tr.setMeta(dictateKey, { pos: view.state.selection.to, text: '' }))
  }

  private place(): number {
    const st = dictateKey.getState(this.editor.state)
    return Math.min(st?.pos ?? this.editor.state.selection.to, this.editor.state.doc.content.size)
  }

  private before(pos: number): string {
    const $p = this.editor.state.doc.resolve(pos)
    return $p.parent.textBetween(0, $p.parentOffset, '\n', ' ')
  }

  insert(text: string) {
    const { view } = this.editor
    let pos = this.place()
    const add = joinText(this.before(pos) || '', text)
    if (!add) return
    let tr = view.state.tr
    add.split(/\n+/).forEach((part, i) => {
      if (i > 0) {
        // A new paragraph: the split adds a closing and an opening token.
        tr = tr.split(pos)
        pos += 2
      }
      if (part) {
        tr = tr.insertText(part, pos)
        pos += part.length
      }
    })
    tr.setMeta(dictateKey, { pos, text: '' })
    view.dispatch(tr)
  }

  interim(text: string) {
    const pos = this.place()
    const { view } = this.editor
    view.dispatch(view.state.tr.setMeta(dictateKey, { pos, text: text ? joinText(this.before(pos), text) : '' }))
  }

  done() {
    const { view } = this.editor
    if (!view.isDestroyed) view.dispatch(view.state.tr.setMeta(dictateKey, null))
  }
}
