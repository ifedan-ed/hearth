// The composer's formatting bar, as Outlook's: undo and redo; font, size
// and paragraph style; bold, italic, underline, strike; text colour and
// highlight; alignment; bullets, numbering and indent; quote, link, table
// and picture; clear formatting. One row in a wide window, two in the
// corner window, one row that scrolls sideways on a phone.
//
// The bar follows the cursor (which marks and blocks are on) from the
// editor's transactions, and redraws only when that changes: typing a
// word in the same style costs the bar nothing.
import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import type { Editor } from '@tiptap/core'
import { useDismiss } from '../../../lib/dismiss'
import { Icon, type IconName } from '../../../ui/icons'
import { Button } from '../../../ui/ui'
import { PickFiles } from '../../files/pick'
import { ALIGNS, FONTS, PALETTE, SIZES, colourName, highlightClass, type Align } from '../core/formats'
import type { Defaults } from '../core/mailhtml'
import { applyStyle, clearFormatting, currentStyle, indent } from './commands'
import type { PictureSource } from './Editor'

/** What the bar shows for the cursor's place. */
interface BarState {
  bold: boolean, italic: boolean, underline: boolean, strike: boolean
  font: string | null, size: number | null, color: string | null, highlight: string | null
  block: 'p' | 'h1' | 'h2' | 'h3', align: Align
  bullet: boolean, ordered: boolean, quote: boolean, link: string | null, table: boolean
  undo: boolean, redo: boolean
}

function read(editor: Editor): BarState {
  const style = currentStyle(editor)
  const level = [1, 2, 3].find((l) => editor.isActive('heading', { level: l }))
  const block = editor.state.selection.$from.parent
  return {
    bold: editor.isActive('bold'), italic: editor.isActive('italic'), underline: editor.isActive('underline'), strike: editor.isActive('strike'),
    font: style.font, size: style.size, color: style.color, highlight: style.highlight,
    block: level ? (`h${level}` as BarState['block']) : 'p',
    align: (ALIGNS.includes(block.attrs.align) ? block.attrs.align : 'left') as Align,
    bullet: editor.isActive('bulletList'), ordered: editor.isActive('orderedList'), quote: editor.isActive('blockquote'),
    link: (editor.getAttributes('link').href as string | undefined) ?? null, table: editor.isActive('table'),
    undo: editor.can().undo(), redo: editor.can().redo(),
  }
}

const same = (a: BarState, b: BarState) => (Object.keys(a) as (keyof BarState)[]).every((k) => a[k] === b[k])

function useBarState(editor: Editor): BarState {
  const [st, setSt] = useState(() => read(editor))
  useEffect(() => {
    let last = st
    const on = () => {
      const next = read(editor)
      if (!same(last, next)) {
        last = next
        setSt(next)
      }
    }
    editor.on('transaction', on)
    return () => { editor.off('transaction', on) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editor])
  return st
}

/** A button of the bar; mousedown is kept from the editor so its selection stays. */
function Tool({ icon, label, on, disabled, onClick, children, ...rest }: {
  icon?: IconName, label: string, on?: boolean, disabled?: boolean, onClick: () => void, children?: ReactNode,
  'aria-haspopup'?: 'menu' | 'dialog', 'aria-expanded'?: boolean, btnRef?: React.Ref<HTMLButtonElement>,
}) {
  const { btnRef, ...aria } = rest
  return (
    <button ref={btnRef} type="button" className={`icon-btn mail-tool${on ? ' on' : ''}`} aria-label={label} title={label}
      aria-pressed={on === undefined ? undefined : on} disabled={disabled} onMouseDown={(e) => e.preventDefault()} onClick={onClick} {...aria}>
      {icon && <Icon name={icon} size={18} />}
      {children}
    </button>
  )
}

/**
 * A menu opened from a bar button: a solid surface under the button, kept
 * on screen; Escape, a press outside or the phone's Back close it.
 */
function Pop({ label, icon, title, on, children, wide }: {
  label: string, icon: IconName, title?: string, on?: boolean, wide?: boolean,
  children: (close: () => void) => ReactNode,
}) {
  const [open, setOpen] = useState(false)
  const [at, setAt] = useState({ left: 0, top: 0 })
  const button = useRef<HTMLButtonElement>(null)
  const menu = useRef<HTMLDivElement>(null)
  const close = useCallback(() => setOpen(false), [])
  useDismiss(open, close, menu, button)
  const toggle = () => {
    if (!open && button.current) {
      const r = button.current.getBoundingClientRect()
      const width = wide ? 300 : 220
      // Under the button, but never past the window's foot (a phone's sheet
      // of tools sits there).
      setAt({ left: Math.max(8, Math.min(r.left, innerWidth - width - 8)), top: Math.max(8, Math.min(r.bottom + 4, innerHeight - 330)) })
    }
    setOpen(!open)
  }
  return (
    <span className="mail-tool-wrap">
      <Tool btnRef={button} icon={icon} label={title ?? label} on={on} onClick={toggle} aria-haspopup="menu" aria-expanded={open} />
      {open && (
        <div ref={menu} className={`mail-pop${wide ? ' wide' : ''}`} role="menu" aria-label={label} data-surface="menu"
          style={{ left: at.left, top: at.top }} onMouseDown={(e) => { if (!(e.target as HTMLElement).closest('input')) e.preventDefault() }}>
          {children(close)}
        </div>
      )}
    </span>
  )
}

/** The palette as a grid of swatches, with Automatic (no colour) above. */
function Colours({ current, none, onPick }: { current: string | null, none: string, onPick: (hex: string | null) => void }) {
  return (
    <div className="mail-colours mail-rich">
      <button type="button" role="menuitemradio" aria-checked={current === null} className="mail-pop-item" onClick={() => onPick(null)}>{none}</button>
      <div className="mail-swatches">
        {PALETTE.flat().map((hex) => (
          <button key={hex} type="button" role="menuitemradio" aria-checked={current === hex} aria-label={colourName(hex)} title={colourName(hex)}
            className={`mail-swatch ${highlightClass(hex)}`} onClick={() => onPick(hex)} />
        ))}
      </div>
    </div>
  )
}

const ALIGN_ICONS: Record<Align, IconName> = { left: 'alignLeft', center: 'alignCenter', right: 'alignRight', justify: 'alignJustify' }
const ALIGN_LABELS: Record<Align, string> = { left: 'Align left', center: 'Centre', right: 'Align right', justify: 'Justify' }

/** Insert a table by its size, as Outlook's grid; inside one, its rows and columns. */
function TableMenu({ editor, inTable, close }: { editor: Editor, inTable: boolean, close: () => void }) {
  const [hover, setHover] = useState<[number, number]>([0, 0])
  const run = (f: () => boolean) => { f(); close() }
  if (inTable) {
    const c = () => editor.chain().focus()
    return (
      <div className="mail-pop-list">
        <button type="button" role="menuitem" className="mail-pop-item" onClick={() => run(() => c().addRowBefore().run())}>Insert row above</button>
        <button type="button" role="menuitem" className="mail-pop-item" onClick={() => run(() => c().addRowAfter().run())}>Insert row below</button>
        <button type="button" role="menuitem" className="mail-pop-item" onClick={() => run(() => c().addColumnBefore().run())}>Insert column left</button>
        <button type="button" role="menuitem" className="mail-pop-item" onClick={() => run(() => c().addColumnAfter().run())}>Insert column right</button>
        <hr />
        <button type="button" role="menuitem" className="mail-pop-item" onClick={() => run(() => c().deleteRow().run())}>Delete row</button>
        <button type="button" role="menuitem" className="mail-pop-item" onClick={() => run(() => c().deleteColumn().run())}>Delete column</button>
        <button type="button" role="menuitem" className="mail-pop-item danger" onClick={() => run(() => c().deleteTable().run())}>Delete table</button>
      </div>
    )
  }
  const N = 6
  return (
    <div className="mail-table-grid-wrap">
      <div className="mail-table-grid" onMouseLeave={() => setHover([0, 0])}>
        {Array.from({ length: N * N }, (_, i) => {
          const r = Math.floor(i / N) + 1
          const col = (i % N) + 1
          return (
            <button key={i} type="button" role="menuitem" aria-label={`${r} by ${col}`} title={`${r} × ${col}`}
              className={`mail-table-cell${r <= hover[0] && col <= hover[1] ? ' on' : ''}`}
              onMouseEnter={() => setHover([r, col])} onFocus={() => setHover([r, col])}
              onClick={() => run(() => editor.chain().focus().insertTable({ rows: r, cols: col, withHeaderRow: false }).run())} />
          )
        })}
      </div>
      <div className="mail-table-size muted" aria-hidden="true">{hover[0] ? `${hover[0]} × ${hover[1]}` : 'Table'}</div>
    </div>
  )
}

/** The link under the cursor, to add, change or remove. */
function LinkForm({ editor, current, close }: { editor: Editor, current: string | null, close: () => void }) {
  const [url, setUrl] = useState(current ?? '')
  const apply = (e: FormEvent) => {
    e.preventDefault()
    const v = url.trim()
    close()
    if (!v) {
      editor.chain().focus().extendMarkRange('link').unsetLink().run()
      return
    }
    const href = /^[a-z]+:/i.test(v) ? v : v.includes('@') && !v.includes('/') ? `mailto:${v}` : `https://${v}`
    if (editor.state.selection.empty && !current) {
      // No words chosen: the address becomes the link's words.
      editor.chain().focus().insertContent({ type: 'text', text: v, marks: [{ type: 'link', attrs: { href } }] }).run()
    } else {
      editor.chain().focus().extendMarkRange('link').setLink({ href }).run()
    }
  }
  return (
    <form className="mail-link-form" onSubmit={apply}>
      <input type="text" inputMode="url" placeholder="https://" aria-label="Link address" autoFocus value={url} onChange={(e) => setUrl(e.target.value)}
        onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); close() } }} />
      <Button kind="primary" type="submit">OK</Button>
      {current && <Button kind="ghost" type="button" onClick={() => { close(); editor.chain().focus().extendMarkRange('link').unsetLink().run() }}>Remove</Button>}
    </form>
  )
}

export function Toolbar({ editor, defaults, kind, onPicture, tools }: {
  editor: Editor, defaults: Defaults, kind: 'message' | 'signature', onPicture: (s: PictureSource) => void, tools?: ReactNode,
}) {
  const st = useBarState(editor)
  const compact = useCompact()
  const fileInput = useRef<HTMLInputElement>(null)
  const [fromFiles, setFromFiles] = useState(false)
  const chain = () => editor.chain().focus()
  // Ctrl+K opens the link form, as in Outlook and Gmail.
  const linkButton = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    const dom = editor.view.dom
    const key = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        // Not the header's too, which opens the launcher.
        e.stopPropagation()
        linkButton.current?.querySelector('button')?.click()
      }
    }
    dom.addEventListener('keydown', key)
    return () => dom.removeEventListener('keydown', key)
  }, [editor])

  // The groups, laid out below for a computer (one bar) or a phone (a
  // short row and the rest in a sheet).
  const g = {
    history: (
      <>
        <Tool icon="undo" label="Undo (Ctrl+Z)" disabled={!st.undo} onClick={() => chain().undo().run()} />
        <Tool icon="redo" label="Redo (Ctrl+Y)" disabled={!st.redo} onClick={() => chain().redo().run()} />
      </>
    ),
    typeface: (
      <>
        <select className="mail-tool-select font" aria-label="Font" value={st.font ?? defaults.font}
          onChange={(e) => applyStyle(editor, { font: e.target.value === defaults.font ? null : e.target.value })}>
          {FONTS.map((f) => <option key={f.key} value={f.key}>{f.label}</option>)}
        </select>
        <select className="mail-tool-select size" aria-label="Size" value={st.size ?? defaults.size}
          onChange={(e) => applyStyle(editor, { size: Number(e.target.value) === defaults.size ? null : Number(e.target.value) })}>
          {SIZES.map((n) => <option key={n} value={n}>{n}</option>)}
        </select>
        <select className="mail-tool-select style" aria-label="Style" value={st.block}
          onChange={(e) => {
            const v = e.target.value
            if (v === 'p') chain().setParagraph().run()
            else chain().setHeading({ level: Number(v.slice(1)) as 1 | 2 | 3 }).run()
          }}>
          <option value="p">Normal</option>
          <option value="h1">Heading 1</option>
          <option value="h2">Heading 2</option>
          <option value="h3">Heading 3</option>
        </select>
      </>
    ),
    marks: (
      <>
        <Tool icon="bold" label="Bold (Ctrl+B)" on={st.bold} onClick={() => chain().toggleBold().run()} />
        <Tool icon="italic" label="Italic (Ctrl+I)" on={st.italic} onClick={() => chain().toggleItalic().run()} />
        <Tool icon="underline" label="Underline (Ctrl+U)" on={st.underline} onClick={() => chain().toggleUnderline().run()} />
      </>
    ),
    strike: (
      <>
        <Tool icon="strike" label="Strikethrough" on={st.strike} onClick={() => chain().toggleStrike().run()} />
      </>
    ),
    colours: (
      <>
        <Pop label="Text colour" icon="textColour" on={!!st.color}>
          {(close) => <Colours current={st.color} none="Automatic" onPick={(hex) => { close(); applyStyle(editor, { color: hex }) }} />}
        </Pop>
        <Pop label="Highlight" icon="highlight" on={!!st.highlight}>
          {(close) => <Colours current={st.highlight} none="No highlight" onPick={(hex) => { close(); applyStyle(editor, { highlight: hex }) }} />}
        </Pop>
      </>
    ),
    align: (
      <>
        <Pop label="Alignment" icon={ALIGN_ICONS[st.align]}>
          {(close) => (
            <div className="mail-pop-list">
              {ALIGNS.map((a) => (
                <button key={a} type="button" role="menuitemradio" aria-checked={st.align === a} className="mail-pop-item"
                  onClick={() => { close(); chain().updateAttributes('paragraph', { align: a }).updateAttributes('heading', { align: a }).run() }}>
                  <Icon name={ALIGN_ICONS[a]} size={18} />{ALIGN_LABELS[a]}
                </button>
              ))}
            </div>
          )}
        </Pop>
      </>
    ),
    bullets: (
      <>
        <Tool icon="list" label="Bullets" on={st.bullet} onClick={() => chain().toggleBulletList().run()} />
      </>
    ),
    numbering: (
      <>
        <Tool icon="listOrdered" label="Numbering" on={st.ordered} onClick={() => chain().toggleOrderedList().run()} />
      </>
    ),
    indents: (
      <>
        <Tool icon="outdent" label="Decrease indent" onClick={() => indent(editor, -1)} />
        <Tool icon="indent" label="Increase indent" onClick={() => indent(editor, 1)} />
      </>
    ),
    quote: (
      <>
        <Tool icon="quote" label="Quote" on={st.quote} onClick={() => chain().toggleBlockquote().run()} />
      </>
    ),
    link: (
      <>
        <span ref={linkButton}>
          <Pop label="Link" icon="link" title="Link (Ctrl+K)" on={!!st.link} wide>
            {(close) => <LinkForm editor={editor} current={st.link} close={close} />}
          </Pop>
        </span>
      </>
    ),
    table: (
      <>
        <Pop label="Table" icon="table" on={st.table}>
          {(close) => <TableMenu editor={editor} inTable={st.table} close={close} />}
        </Pop>
      </>
    ),
    picture: (
      <>
        <Pop label="Picture" icon="picture">
          {(close) => (
            <div className="mail-pop-list">
              <button type="button" role="menuitem" className="mail-pop-item" onClick={() => { close(); fileInput.current?.click() }}><Icon name="upload" size={18} />From this device</button>
              <button type="button" role="menuitem" className="mail-pop-item" onClick={() => { close(); setFromFiles(true) }}><Icon name="folder" size={18} />From Files</button>
            </div>
          )}
        </Pop>
      </>
    ),
    clear: (
      <>
        <Tool icon="clearFormat" label="Clear formatting" onClick={() => clearFormatting(editor)} />
      </>
    ),
  }
  const hidden = (
    <>
        <input ref={fileInput} type="file" accept="image/png,image/jpeg,image/gif,image/webp" hidden multiple={kind === 'message'} onChange={(e) => {
          for (const file of Array.from(e.target.files ?? [])) onPicture({ file })
          e.target.value = ''
        }} />
        {fromFiles && (
          <PickFiles title="Picture from Files" action="Insert" multiple={kind === 'message'} accept={(it) => /^image\/(png|jpeg|gif|webp)$/.test(it.mime ?? '')}
            onClose={() => setFromFiles(false)}
            onPick={(list) => {
              setFromFiles(false)
              for (const it of list) onPicture({ path: it.path, name: it.name, size: it.size ?? 0, mime: it.mime ?? 'image/png' })
            }} />
        )}
    </>
  )

  if (compact) {
    // A phone: what people use most, at full touch size (bold, italic,
    // underline, bullets, link, picture, dictation); the rest (undo,
    // typeface, strike, colours, alignment, numbering, indent, quote,
    // table, clear) in a sheet from More.
    return (
      <div className="mail-editor-bar compact" role="toolbar" aria-label="Formatting">
        {g.marks}
        {g.bullets}
        {g.link}
        {g.picture}
        {tools}
        <MoreSheet>
          {g.history}
          {g.typeface}
          {g.strike}
          {g.colours}
          {g.align}
          {g.numbering}
          {g.indents}
          {g.quote}
          {g.table}
          {g.clear}
        </MoreSheet>
        {hidden}
      </div>
    )
  }
  return (
    <div className="mail-editor-bar" role="toolbar" aria-label="Formatting">
      {g.history}
      <span className="mail-tool-sep" />
      {g.typeface}
      <span className="mail-tool-sep" />
      {g.marks}
      {g.strike}
      {g.colours}
      <span className="mail-tool-sep" />
      {g.align}
      {g.bullets}
      {g.numbering}
      {g.indents}
      <span className="mail-tool-sep" />
      {g.quote}
      {g.link}
      {g.table}
      {g.picture}
      {g.clear}
      {tools}
      {hidden}
    </div>
  )
}

/** True at a phone's width (the mail screen's own breakpoint), following resizes. */
function useCompact(): boolean {
  const query = '(max-width: 720px)'
  const [on, setOn] = useState(() => matchMedia(query).matches)
  useEffect(() => {
    const m = matchMedia(query)
    const change = () => setOn(m.matches)
    m.addEventListener('change', change)
    return () => m.removeEventListener('change', change)
  }, [])
  return on
}

/**
 * More formatting on a phone: a sheet from the bottom with the tools the
 * short row leaves out, on a solid surface above the keyboard. Done,
 * Escape, a press outside or Back close it; the editor keeps its
 * selection while it is open.
 */
function MoreSheet({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const button = useRef<HTMLButtonElement>(null)
  const sheet = useRef<HTMLDivElement>(null)
  const close = useCallback(() => setOpen(false), [])
  useDismiss(open, close, sheet, button)
  return (
    <>
      <Tool btnRef={button} icon="more" label="More formatting" on={open} onClick={() => setOpen(!open)} aria-haspopup="dialog" aria-expanded={open} />
      {open && (
        <div ref={sheet} className="mail-tools-sheet" role="dialog" aria-label="More formatting" data-surface="sheet"
          onMouseDown={(e) => { if (!(e.target as HTMLElement).closest('input, select')) e.preventDefault() }}>
          <div className="mail-tools-sheet-tools">{children}</div>
          <div className="mail-tools-sheet-foot"><Button kind="primary" onClick={close}>Done</Button></div>
        </div>
      )}
    </>
  )
}
