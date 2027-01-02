// The editor's schema: Tiptap's starter kit (paragraphs, headings, lists,
// quotes, code, rules, links, bold, italic, strike, underline), task
// lists, tables and highlight, plus Notes' own blocks that point at files
// beside the page: image, ink, sketch and attachment; and two that hold
// Markdown the editor does not model, shown as their source so a save
// keeps it byte for byte (docs/notes-syntax/README.md): "markdown", a
// block (raw HTML, footnotes, math, a comment), edited as text, and
// "markdownInline", a chip inside a line (an embed, inline HTML, a block
// id). The names and attributes are the ones internal/notes/doc reads and
// writes, so the document round-trips through the page's Markdown file
// unchanged (notes.test.ts checks every vector of the specification).
//
// Nothing here turns a string into HTML: pasted and dropped HTML goes
// through DOMPurify into DOM nodes before ProseMirror parses it (the
// page's Trusted Types policy has no room for anything else), and
// pictures are drawn from files by their own node views.
import { Extension, Node, mergeAttributes, type AnyExtension } from '@tiptap/core'
import { Plugin, PluginKey, TextSelection } from '@tiptap/pm/state'
import { DOMParser as PMDOMParser, Fragment, Slice, type Node as PMNode } from '@tiptap/pm/model'
import type { EditorView } from '@tiptap/pm/view'
import { ReactNodeViewRenderer } from '@tiptap/react'
import StarterKit from '@tiptap/starter-kit'
import { TaskItem, TaskList } from '@tiptap/extension-list'
import { Table, TableKit } from '@tiptap/extension-table'
import Highlight from '@tiptap/extension-highlight'
import { Placeholder } from '@tiptap/extensions'
import DOMPurify from 'dompurify'
import { DictateInterim } from '../../ui/dictate/editor'
import { toast } from '../../ui/ui'
import { fileURL, napi, resolvePath } from './napi'
import { mayNeedReading } from './paste'
import { TagMarks } from './tagkey'
import { InkView, SketchView } from './views'
import type { Drawing } from './ink/InkEditor'
import './source.css'

// PageCtx is what the blocks need to know about their page; it is one
// object per open page, changed in place when the page moves, so the
// views always resolve against where the page is now.
export type PageCtx = {
  id: string
  path: string
  canEdit: boolean
  drawings?: Map<string, Drawing>
  // upload stores a file for the page and answers its src.
  upload: (f: Blob, name: string) => Promise<string>
}

const isLocal = (src: string) => !!src && !/^[a-z][a-z0-9+.-]*:/i.test(src) && !src.startsWith('/')

// A picture: a block showing a file beside the page.
const ImageBlock = Node.create<{ ctx: PageCtx | null }>({
  name: 'image',
  group: 'block',
  atom: true,
  draggable: true,
  addOptions: () => ({ ctx: null }),
  addAttributes: () => ({ src: { default: null }, alt: { default: null }, title: { default: null } }),
  parseHTML: () => [{ tag: 'img[src]' }],
  renderHTML: ({ HTMLAttributes }) => ['img', mergeAttributes(HTMLAttributes)],
  addNodeView() {
    const ctx = this.options.ctx
    return ({ node }) => {
      const fig = document.createElement('figure')
      fig.className = 'note-image'
      const draw = (src: string, alt: string) => {
        fig.replaceChildren()
        if (ctx && isLocal(src)) {
          const img = document.createElement('img')
          img.src = fileURL(ctx.path, src)
          img.alt = alt
          img.loading = 'lazy'
          img.draggable = false
          fig.append(img)
        } else {
          // A picture elsewhere on the web is not loaded (the page loads
          // nothing from other sites): its description stands in.
          const span = document.createElement('span')
          span.className = 'note-image-missing'
          span.textContent = alt || src || 'Picture'
          fig.append(span)
        }
      }
      draw(node.attrs.src ?? '', node.attrs.alt ?? '')
      return {
        dom: fig,
        update: (n) => {
          if (n.type.name !== 'image') return false
          draw(n.attrs.src ?? '', n.attrs.alt ?? '')
          return true
        },
      }
    }
  },
})

// An attached file: its name, opening the file.
const Attachment = Node.create<{ ctx: PageCtx | null }>({
  name: 'attachment',
  group: 'block',
  atom: true,
  draggable: true,
  addOptions: () => ({ ctx: null }),
  addAttributes: () => ({ src: { default: null }, name: { default: null } }),
  parseHTML: () => [{ tag: 'a[data-attachment]' }],
  renderHTML: ({ HTMLAttributes }) => ['a', mergeAttributes(HTMLAttributes, { 'data-attachment': '' })],
  addNodeView() {
    const ctx = this.options.ctx
    return ({ node }) => {
      const a = document.createElement('a')
      a.className = 'note-attachment'
      a.target = '_blank'
      a.rel = 'noopener'
      const draw = (src: string, name: string) => {
        a.href = ctx && isLocal(src) ? fileURL(ctx.path, src) : '#'
        a.textContent = name || src.split('/').pop() || 'File'
      }
      draw(node.attrs.src ?? '', node.attrs.name ?? '')
      return { dom: a, update: (n) => { if (n.type.name !== 'attachment') return false; draw(n.attrs.src ?? '', n.attrs.name ?? ''); return true } }
    }
  },
})

// Ink and sketch: React views (views.tsx) over their files.
const Ink = Node.create<{ ctx: PageCtx | null }>({
  name: 'ink',
  group: 'block',
  atom: true,
  draggable: false,
  addOptions: () => ({ ctx: null }),
  addAttributes: () => ({ src: { default: null } }),
  parseHTML: () => [{ tag: 'div[data-ink]' }],
  renderHTML: ({ HTMLAttributes }) => ['div', mergeAttributes(HTMLAttributes, { 'data-ink': '' })],
  addNodeView() {
    // The drawing takes its own pointer, touch and key events (the pen,
    // undo, Delete for a lasso's selection): the editor leaves them alone.
    return ReactNodeViewRenderer(InkView, { stopEvent: ({ event }) => event.type.startsWith('pointer') || event.type.startsWith('touch') || event.type === 'mousedown' || event.type === 'keydown' })
  },
})

const Sketch = Node.create<{ ctx: PageCtx | null }>({
  name: 'sketch',
  group: 'block',
  atom: true,
  draggable: true,
  addOptions: () => ({ ctx: null }),
  addAttributes: () => ({ src: { default: null } }),
  parseHTML: () => [{ tag: 'div[data-sketch]' }],
  renderHTML: ({ HTMLAttributes }) => ['div', mergeAttributes(HTMLAttributes, { 'data-sketch': '' })],
  addNodeView() {
    return ReactNodeViewRenderer(SketchView)
  },
})

// A block of Markdown kept as its source: text in a monospaced box, edited
// as text, written back as typed.
const MarkdownSource = Node.create({
  name: 'markdown',
  group: 'block',
  content: 'text*',
  marks: '',
  code: true,
  defining: true,
  parseHTML: () => [{ tag: 'pre[data-markdown]', preserveWhitespace: 'full' }],
  renderHTML: () => ['pre', { 'data-markdown': '', class: 'note-md-source', 'aria-label': 'Markdown' }, 0],
})

// A piece of a line kept as its source: a chip showing it, moved and
// deleted whole.
const MarkdownChip = Node.create({
  name: 'markdownInline',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  addAttributes: () => ({ source: { default: '' } }),
  parseHTML: () => [{ tag: 'span[data-markdown-chip]', getAttrs: (el) => ({ source: (el as HTMLElement).textContent ?? '' }) }],
  renderHTML: ({ node }) => ['span', { 'data-markdown-chip': '', class: 'note-md-chip', title: 'Markdown' }, String(node.attrs.source ?? '')],
  renderText: ({ node }) => String(node.attrs.source ?? ''),
})

// Pasting and dropping: files become pictures or attachments stored
// beside the page; HTML is cleaned by DOMPurify into nodes and parsed by
// the schema (pictures from other sites left out).
function pasteFiles(view: EditorView, files: File[], ctx: PageCtx, at?: number) {
  const { schema } = view.state
  for (const f of files) {
    void ctx.upload(f, f.name || (f.type.startsWith('image/') ? 'picture.png' : 'file')).then((src) => {
      const node = f.type.startsWith('image/') ? schema.nodes.image.create({ src, alt: f.name || null }) : schema.nodes.attachment.create({ src, name: f.name || 'file' })
      const tr = at !== undefined ? view.state.tr.insert(Math.min(at, view.state.doc.content.size), node) : view.state.tr.insert(view.state.selection.to, node)
      view.dispatch(tr.scrollIntoView())
    }, () => toast(`${f.name || 'The picture'} could not be added`))
  }
}

function htmlSlice(view: EditorView, html: string): Slice {
  const frag = DOMPurify.sanitize(html, { RETURN_DOM_FRAGMENT: true, FORBID_TAGS: ['img', 'style', 'script', 'svg', 'math', 'iframe', 'form'] }) ?? document.createDocumentFragment()
  return PMDOMParser.fromSchema(view.state.schema).parseSlice(frag, { preserveWhitespace: false })
}

// Pasting more than words (docs/notes-syntax/README.md, "Pasting"). A
// table copied from a chat answer or a spreadsheet, Markdown text and
// tab-separated rows are read by the server (internal/notes/paste, the
// page file's own Markdown reader), so a paste becomes exactly what the
// file can hold and reads the same in the apps. Everything else is
// pasted here as before, at once.
type Range = { from: number; to: number }
const pasteKey = new PluginKey<Range | null>('notesPasteDrop')

// asTyped: the paste is to stay as the text it is: Paste as plain text
// (Shift held, as ProseMirror itself reads it), or the caret is in code
// (a code block, a Markdown block's source).
function asTyped(view: EditorView): boolean {
  const input = (view as unknown as { input?: { shiftKey?: boolean; lastKeyCode?: number } }).input
  return !!(input?.shiftKey && input.lastKeyCode !== 45) || !!view.state.selection.$from.parent.type.spec.code
}

// pasteRead asks the server what the clipboard holds and puts it where
// the selection was. When it holds nothing to convert, or the server
// cannot be asked, the clipboard is pasted as it always was.
async function pasteRead(view: EditorView, html: string, text: string) {
  const { from, to } = view.state.selection
  view.dispatch(view.state.tr.setMeta(pasteKey, { from, to }).setMeta('addToHistory', false))
  const blocks = await napi.paste(html, text).then((r) => (r.kind ? r.blocks : null), () => null)
  if (view.isDestroyed) return
  const at = pasteKey.getState(view.state) ?? { from, to }
  const { schema } = view.state
  let tr = view.state.tr.setMeta(pasteKey, null)
  tr = tr.setSelection(TextSelection.between(tr.doc.resolve(at.from), tr.doc.resolve(at.to)))
  let slice: Slice | null = null
  try {
    if (blocks?.length) {
      const nodes = blocks.map((b) => schema.nodeFromJSON(b))
      nodes.forEach((n) => n.check())
      // A paragraph at either end joins the text it is pasted into (one
      // pasted line goes into the line); other blocks stay whole.
      const open = (n: PMNode) => (n.type.name === 'paragraph' ? 1 : 0)
      slice = new Slice(Fragment.fromArray(nodes), open(nodes[0]), open(nodes[nodes.length - 1]))
    }
  } catch {
    slice = null // a block this editor does not know: pasted as it was
  }
  if (slice) {
    view.dispatch(tr.replaceSelection(slice).scrollIntoView())
    return
  }
  view.dispatch(tr.setMeta('addToHistory', false))
  if (html) view.dispatch(view.state.tr.replaceSelection(htmlSlice(view, html)).scrollIntoView())
  else view.pasteText(text)
}

const PasteDrop = Extension.create<{ ctx: PageCtx | null }>({
  name: 'notesPasteDrop',
  addOptions: () => ({ ctx: null }),
  addProseMirrorPlugins() {
    const ctx = this.options.ctx
    return [new Plugin<Range | null>({
      key: pasteKey,
      // Where a paste being read will go: the selection it was made on,
      // kept in step with every change made while the server answers.
      state: {
        init: () => null,
        apply: (tr, at) => {
          const set = tr.getMeta(pasteKey) as Range | null | undefined
          if (set !== undefined) return set
          return at && { from: tr.mapping.map(at.from, -1), to: tr.mapping.map(at.to, 1) }
        },
      },
      props: {
        handleDOMEvents: {
          paste: (view, e) => {
            const dt = e.clipboardData
            if (!dt || !ctx) return false
            const files = Array.from(dt.files)
            if (files.length) {
              e.preventDefault()
              if (ctx.canEdit) pasteFiles(view, files, ctx)
              return true
            }
            const html = dt.getData('text/html')
            const text = dt.getData('text/plain')
            if (ctx.canEdit && view.editable && !asTyped(view) && mayNeedReading(html, text)) {
              // A table, Markdown or tab-separated rows: read by the
              // server (the page file's own reader), then put where the
              // selection was.
              e.preventDefault()
              void pasteRead(view, html, text)
              return true
            }
            if (html) {
              e.preventDefault()
              if (ctx.canEdit) view.dispatch(view.state.tr.replaceSelection(htmlSlice(view, html)).scrollIntoView())
              return true
            }
            return false
          },
          drop: (view, e) => {
            const dt = e.dataTransfer
            if (!dt || !ctx || view.dragging) return false
            const at = view.posAtCoords({ left: e.clientX, top: e.clientY })?.pos
            const files = Array.from(dt.files)
            if (files.length) {
              e.preventDefault()
              if (ctx.canEdit) pasteFiles(view, files, ctx, at)
              return true
            }
            const html = dt.getData('text/html')
            if (html && at !== undefined) {
              e.preventDefault()
              if (ctx.canEdit) view.dispatch(view.state.tr.replaceRange(at, at, htmlSlice(view, html)))
              return true
            }
            return false
          },
        },
      },
    })]
  },
})

// ScrollTable is Tiptap's table in a box that scrolls sideways
// (.tableWrapper), never narrower than 140 px a column (cellMinWidth,
// below): a wide table is read by scrolling it, on a phone above all,
// not by squeezing its columns. On a page being edited the caret moves
// through the cells and the box follows it; on a page only read the box
// is a stop for the Tab key, so the arrow keys scroll it. (Never a stop
// inside editable text: the focus would leave the editor for the box.)
const ScrollTable = Table.extend({
  renderHTML(props) {
    const table = this.parent?.(props) ?? ['table', ['tbody', 0]]
    const readOnly = !!this.editor && !this.editor.isEditable
    return ['div', readOnly ? { class: 'tableWrapper', tabindex: '0', role: 'region', 'aria-label': 'Table' } : { class: 'tableWrapper' }, table]
  },
})

// extensionsFor are the editor's extensions for a page (ctx null: for the
// schema alone).
// TaskItemWithKey is Tiptap's to-do item with a key to tick it: its box
// sits inside the editable text, where Tab does not stop, so without a
// key a to-do could be ticked only with a pointer (found by Notes'
// accessibility check). Ctrl+Enter (Cmd+Enter on a Mac) ticks or unticks
// the to-do the caret is in, as in Notion and OneNote.
const TaskItemWithKey = TaskItem.extend({
  addKeyboardShortcuts() {
    return {
      ...this.parent?.(),
      'Mod-Enter': () => this.editor.commands.command(({ tr, state }) => {
        const { $from } = state.selection
        for (let d = $from.depth; d > 0; d--) {
          const node = $from.node(d)
          if (node.type.name !== this.name) continue
          tr.setNodeMarkup($from.before(d), undefined, { ...node.attrs, checked: !node.attrs.checked })
          return true
        }
        return false
      }),
    }
  },
})

export function extensionsFor(ctx: PageCtx | null, extra: AnyExtension[] = []): AnyExtension[] {
  return [
    StarterKit.configure({
      undoRedo: false,
      link: {
        openOnClick: false,
        autolink: true,
        HTMLAttributes: { rel: 'noopener noreferrer', target: null },
        // Links between pages: wiki:<target> ([[Page]]) and, from pages
        // written before syntax v2, note:<id>.
        isAllowedUri: (url, c) => url.startsWith('wiki:') || url.startsWith('note:') || c.defaultValidate(url),
      },
    }),
    TaskList,
    TaskItemWithKey.configure({ nested: true }),
    TableKit.configure({ table: false }),
    ScrollTable.configure({ resizable: false, cellMinWidth: 140 }),
    Highlight,
    ImageBlock.configure({ ctx }),
    Attachment.configure({ ctx }),
    Ink.configure({ ctx }),
    Sketch.configure({ ctx }),
    MarkdownSource,
    MarkdownChip,
    DictateInterim,
    TagMarks,
    PasteDrop.configure({ ctx }),
    Placeholder.configure({ placeholder: 'Type, paste a picture, or draw' }),
    ...extra,
  ]
}

export { resolvePath }
