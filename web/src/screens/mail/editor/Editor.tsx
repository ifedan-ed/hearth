// The rich text editor of the composer and of signatures (Tiptap on
// ProseMirror, the library Notes uses, so the two share its code in the
// browser's cache). It loads with the composer, never with the mail
// screen.
//
// In: HTML (a new message's starting text, a saved draft, a signature),
// cleaned by DOMPurify into nodes and read by the schema. Out, when asked
// (EditorHandle.value): the message's HTML and plain text from
// core/mailhtml.ts. Nothing is serialised while typing: onChange only
// says that something changed, and the composer asks for the value when
// it saves, so a keystroke costs ProseMirror's own work and no more.
//
// Pictures pasted, dropped or picked go to `onPicture`, which knows where
// they live (the composer keeps them as inline parts of the message, the
// signature settings store them in Hearth) and gives back the address to
// show them by.
import { forwardRef, useEffect, useImperativeHandle, useRef, useState, type ReactNode } from 'react'
import { Editor as TiptapEditor, Extension } from '@tiptap/core'
import { DOMParser as PMDOMParser, Slice, type Node as PMNode } from '@tiptap/pm/model'
import { Plugin, PluginKey, Selection, type EditorState } from '@tiptap/pm/state'
import type { EditorView } from '@tiptap/pm/view'
import { fontClass, installFormatStyles, sizeClass } from '../core/formats'
import { toFragment } from '../core/html'
import { toMailHtml, toMailText, type Defaults, type DocNode } from '../core/mailhtml'
import { placeSignature } from './commands'
import { cleanPastedHtml } from './paste'
import { mailExtensions } from './schema'
import { Toolbar } from './Toolbar'
import './editor.css'

/** Where a picture comes from: a file of this device, or one in Hearth Files. */
export type PictureSource = { file: File } | { path: string, name: string, size: number, mime: string }

export interface EditorHandle {
  /** The message's HTML (the part inside <body>) and its plain-text alternative. */
  value(): { html: string, text: string }
  /** Put this signature in place of the one in the text, or where it belongs (null removes it). */
  setSignature(html: string | null, position: 'above' | 'below'): void
  focus(): void
}

export interface EditorProps {
  initial: string
  defaults: Defaults
  /** Something changed (typing, formatting); the value is read when needed. */
  onChange?: () => void
  /** Store a picture and give the address to show it by; null when it could not be. */
  onPicture: (source: PictureSource) => Promise<string | null>
  /** The editor's name for screen readers: Message, Signature. */
  label: string
  /** Put the cursor at the start (a reply); otherwise the focus stays where it is. */
  focusStart?: boolean
  /** Extra controls at the toolbar's end (Dictate). */
  tools?: (editor: TiptapEditor) => ReactNode
  /** Signatures leave out what belongs to a message only. */
  kind?: 'message' | 'signature'
}

/** The widest a new picture is shown and sent: the width of a mail program's reading pane. */
const PICTURE_MAX = 640

/** A picture's shown size, from its own size, not wider than PICTURE_MAX. */
function pictureSize(src: string): Promise<{ width: number, height: number } | null> {
  return new Promise((done) => {
    const img = new Image()
    img.onload = () => {
      const w = img.naturalWidth
      const h = img.naturalHeight
      if (!w || !h) return done(null)
      const scale = Math.min(1, PICTURE_MAX / w)
      done({ width: Math.round(w * scale), height: Math.round(h * scale) })
    }
    img.onerror = () => done(null)
    img.src = src
  })
}

/**
 * A picture goes on a line of its own: into the paragraph at `pos` when
 * that is empty, otherwise in a new paragraph after it, so it never sits
 * inside a word or across a line of text (the way Outlook and Gmail place
 * an inserted picture beside text is a line of its own too).
 */
function placePicture(state: EditorState, pos: number, picture: PMNode) {
  const $pos = state.doc.resolve(pos)
  const paragraph = state.schema.nodes.paragraph
  if (!$pos.parent.isTextblock) return state.tr.insert(pos, paragraph.create(null, picture))
  if ($pos.parent.content.size === 0) return state.tr.insert(pos, picture)
  return state.tr.insert($pos.after($pos.depth), paragraph.create(null, picture))
}

/** HTML as the editor's starting document (sanitised into nodes first; Trusted Types). */
function parseInitial(editor: TiptapEditor, html: string) {
  // An inert document, so a quoted message's web pictures are not fetched while reading it.
  const holder = document.implementation.createHTMLDocument('').createElement('div')
  holder.append(toFragment(html))
  return PMDOMParser.fromSchema(editor.schema).parse(holder)
}

export const Editor = forwardRef<EditorHandle, EditorProps>(function Editor(props, ref) {
  const host = useRef<HTMLDivElement>(null)
  const [editor, setEditor] = useState<TiptapEditor | null>(null)
  // The latest props for the editor's handlers, which are made once.
  const latest = useRef(props)
  latest.current = props
  // Insert a picture at the cursor (the toolbar's Picture menu).
  const insert = useRef<(source: PictureSource) => void>(() => {})

  useEffect(() => {
    installFormatStyles()
    const insertPicture = async (view: EditorView, source: PictureSource, at?: number) => {
      const src = await latest.current.onPicture(source)
      if (!src || view.isDestroyed) return
      const size = await pictureSize(src)
      const name = 'file' in source ? source.file.name : source.name
      const node = view.state.schema.nodes.image.create({ src, alt: name.replace(/\.[a-z0-9]+$/i, ''), ...size })
      const pos = at !== undefined ? Math.min(at, view.state.doc.content.size) : view.state.selection.to
      view.dispatch(placePicture(view.state, pos, node).scrollIntoView())
    }
    const pictures = (files: File[]) => files.filter((f) => /^image\/(png|jpeg|gif|webp)$/.test(f.type))
    // Pasting and dropping: picture files become pictures; HTML is cleaned
    // (paste.ts) and read by the schema; plain text is ProseMirror's own.
    // Taken at the DOM event, before ProseMirror's own handling: that
    // reads HTML by assigning it as a string, which Trusted Types refuses.
    const PasteDrop = Extension.create({
      name: 'mailPasteDrop',
      addProseMirrorPlugins: () => [new Plugin({
        key: new PluginKey('mailPasteDrop'),
        props: { handleDOMEvents: {
          paste: (view, e) => {
            const dt = e.clipboardData
            if (!dt) return false
            const html = dt.getData('text/html')
            const clean = html ? cleanPastedHtml(html) : null
            // A spreadsheet puts a picture of the cells beside them: the
            // words are what was copied.
            const files = clean?.textContent?.trim() ? [] : pictures(Array.from(dt.files))
            if (files.length) {
              e.preventDefault()
              files.forEach((file) => void insertPicture(view, { file }))
              return true
            }
            if (!clean) return false
            e.preventDefault()
            const slice: Slice = PMDOMParser.fromSchema(view.state.schema).parseSlice(clean, { preserveWhitespace: false })
            view.dispatch(view.state.tr.replaceSelection(slice).scrollIntoView().setMeta('paste', true))
            return true
          },
          drop: (view, e) => {
            // A move inside the text is ProseMirror's.
            if (view.dragging) return false
            const at = view.posAtCoords({ left: e.clientX, top: e.clientY })?.pos
            const files = pictures(Array.from(e.dataTransfer?.files ?? []))
            if (files.length) {
              e.preventDefault()
              files.forEach((file) => void insertPicture(view, { file }, at))
              return true
            }
            // Text dragged in from another page: cleaned as a paste is
            // (ProseMirror's own reading would assign HTML as a string).
            const html = e.dataTransfer?.getData('text/html')
            if (!html || at === undefined) return false
            e.preventDefault()
            const slice = PMDOMParser.fromSchema(view.state.schema).parseSlice(cleanPastedHtml(html), { preserveWhitespace: false })
            view.dispatch(view.state.tr.replaceRange(at, at, slice))
            return true
          },
        } },
      })],
    })
    const exts = mailExtensions([PasteDrop])
    const { defaults, label, initial } = latest.current
    const ed = new TiptapEditor({
      element: host.current!,
      extensions: exts,
      // Empty, then the starting document below: a string here would go
      // through DOMParser, which the page's Trusted Types rule refuses.
      content: { type: 'doc', content: [{ type: 'paragraph' }] },
      // Tiptap's own stylesheet goes in as a string (refused by Trusted
      // Types); its few rules are in editor.css.
      injectCSS: false,
      editorProps: {
        attributes: {
          class: `mail-editor-area ${fontClass(defaults.font)} ${sizeClass(defaults.size)}`,
          role: 'textbox', 'aria-multiline': 'true', 'aria-label': label,
          // Free text, not a field a browser fills in: iOS offered the
          // saved sign-in over the keyboard while writing (Maintainer,
          // 2026-12-08).
          autocomplete: 'off',
        },
      },
      onUpdate: () => latest.current.onChange?.(),
    })
    // The starting document, read with the editor's own schema (made once),
    // with no undo step and no change reported for it. The caret goes to
    // its start in the same step: left to follow the replacement it ends
    // up at the end of the text (inside the quoted message or the
    // signature), and that is where it would show when the text takes
    // the focus later without a press to place it (a Tab into it, a
    // focus given by script).
    const doc = parseInitial(ed, initial)
    const tr = ed.state.tr.replaceWith(0, ed.state.doc.content.size, doc.content)
    ed.view.dispatch(tr.setSelection(Selection.atStart(tr.doc)).setMeta('addToHistory', false).setMeta('preventUpdate', true))
    insert.current = (source) => void insertPicture(ed.view, source)
    if (latest.current.focusStart) ed.commands.focus('start')
    setEditor(ed)
    return () => ed.destroy()
    // The editor is made once; the composer remounts it (by key) for new content.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useImperativeHandle(ref, () => ({
    value: () => {
      const json = (editor?.getJSON() ?? { type: 'doc', content: [] }) as DocNode
      return { html: toMailHtml(json, latest.current.defaults), text: toMailText(json) }
    },
    setSignature: (html, position) => { if (editor) placeSignature(editor, html, position) },
    focus: () => editor?.commands.focus(),
  }), [editor])

  return (
    <div className={`mail-editor mail-rich${props.kind === 'signature' ? ' signature' : ''}`}>
      {editor && <Toolbar editor={editor} defaults={props.defaults} kind={props.kind ?? 'message'}
        onPicture={(source) => insert.current(source)}
        tools={props.tools?.(editor)} />}
      <div ref={host} className="mail-editor-host" />
    </div>
  )
})
