// Where dictated words go: a text field (textarea or input) or a rich
// editor (contenteditable). Both take final words at the cursor as if
// typed, so the screen's own change handler sees them, and show the words
// still being heard in grey at the same place, as Word does.
import { joinText } from './join'

export interface DictateTarget {
  /** insert puts final words at the cursor, joined to the text before. */
  insert(text: string): void
  /** interim shows the grey words at the cursor ("" hides them). */
  interim(text: string): void
  /** done removes the grey words for good. */
  done(): void
}

/** targetFor picks the way into the element. */
export function targetFor(el: HTMLElement): DictateTarget {
  if (el instanceof HTMLTextAreaElement || el instanceof HTMLInputElement) return new FieldTarget(el)
  return new RichTarget(el)
}

type Field = HTMLTextAreaElement | HTMLInputElement

/**
 * FieldTarget writes into a textarea or input. The value is set through
 * the element's own setter and an input event sent, which is what React's
 * onChange listens for, so a controlled field's state follows. A textarea
 * cannot colour part of its text, so the grey words are drawn by a copy of
 * the field laid exactly over it (a mirror) while the field's own text is
 * made transparent: the person sees their text with the grey words in
 * place, and the field's value never holds unfinished words.
 */
class FieldTarget implements DictateTarget {
  private mirror: HTMLDivElement | null = null
  private readonly follow = () => this.place()

  constructor(private readonly el: Field) {}

  insert(text: string) {
    const el = this.el
    const start = el.selectionStart ?? el.value.length
    const end = el.selectionEnd ?? start
    const add = joinText(el.value.slice(0, start), el instanceof HTMLInputElement ? text.replace(/\n+/g, ' ') : text)
    if (!add) return
    const next = el.value.slice(0, start) + add + el.value.slice(end)
    const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(el, next)
    el.setSelectionRange(start + add.length, start + add.length)
    el.dispatchEvent(new Event('input', { bubbles: true }))
  }

  interim(text: string) {
    if (!text) return this.done()
    const el = this.el
    if (!this.mirror) {
      this.mirror = document.createElement('div')
      this.mirror.className = 'dictate-mirror'
      this.mirror.setAttribute('aria-hidden', 'true')
      // In a modal dialog the mirror must be inside it: the dialog is drawn
      // above the whole page, whatever the mirror's z-index.
      this.host().append(this.mirror)
      el.classList.add('dictate-hidden-text')
      addEventListener('scroll', this.follow, true)
      addEventListener('resize', this.follow)
    }
    const at = el.selectionStart ?? el.value.length
    const before = el.value.slice(0, at)
    const grey = document.createElement('span')
    grey.className = 'dictate-interim'
    grey.textContent = joinText(before, text)
    this.mirror.replaceChildren(before, grey, el.value.slice(el.selectionEnd ?? at))
    this.place()
  }

  /** place lays the mirror over the field, with the field's type and
   * spacing so its lines break where the field's do. */
  private place() {
    const m = this.mirror
    if (!m) return
    const el = this.el
    const cs = getComputedStyle(el)
    const r = el.getBoundingClientRect()
    for (const p of ['fontFamily', 'fontSize', 'fontWeight', 'fontStyle', 'letterSpacing', 'wordSpacing', 'lineHeight', 'textAlign', 'textIndent', 'tabSize', 'boxSizing',
      'paddingTop', 'paddingRight', 'paddingBottom', 'paddingLeft',
      'borderTopWidth', 'borderRightWidth', 'borderBottomWidth', 'borderLeftWidth', 'borderRadius'] as const) {
      m.style[p] = cs[p]
    }
    m.style.whiteSpace = el instanceof HTMLTextAreaElement ? 'pre-wrap' : 'pre'
    const host = m.parentElement!
    if (host === document.body) {
      m.style.left = `${r.left + scrollX}px`
      m.style.top = `${r.top + scrollY}px`
    } else {
      // A dialog is positioned: place the mirror from its padding box.
      const h = host.getBoundingClientRect()
      m.style.left = `${r.left - h.left - host.clientLeft + host.scrollLeft}px`
      m.style.top = `${r.top - h.top - host.clientTop + host.scrollTop}px`
    }
    m.style.width = `${r.width}px`
    m.style.height = `${r.height}px`
    m.scrollTop = el.scrollTop
    m.scrollLeft = el.scrollLeft
  }

  /** host is where the mirror lives: the field's dialog, or the page. */
  private host(): HTMLElement {
    return this.el.closest('dialog') ?? document.body
  }

  done() {
    if (!this.mirror) return
    this.mirror.remove()
    this.mirror = null
    this.el.classList.remove('dictate-hidden-text')
    removeEventListener('scroll', this.follow, true)
    removeEventListener('resize', this.follow)
  }
}

/**
 * RichTarget writes into a contenteditable editor (mail's). The place to
 * write is a Range taken from the cursor when dictation starts; the
 * browser keeps a Range in place as the text around it changes, so words
 * land where they were spoken even when the person clicks elsewhere. The
 * grey words are a span at that place, taken out before every change is
 * announced, so the editor's value never holds them.
 */
class RichTarget implements DictateTarget {
  private readonly point: Range
  private span: HTMLSpanElement | null = null

  constructor(private readonly el: HTMLElement) {
    const sel = getSelection()
    const r = sel && sel.rangeCount ? sel.getRangeAt(0) : null
    this.point = document.createRange()
    if (r && el.contains(r.endContainer)) {
      this.point.setStart(r.endContainer, r.endOffset)
    } else {
      this.point.selectNodeContents(el)
      this.point.collapse(false)
    }
    this.point.collapse(true)
  }

  insert(text: string) {
    this.unshow()
    const add = joinText(this.textBefore(), text)
    if (!add) return
    const frag = document.createDocumentFragment()
    for (const part of add.split(/(\n+)/)) {
      if (!part) continue
      if (part.startsWith('\n')) for (let i = 0; i < Math.min(part.length, 2); i++) frag.append(document.createElement('br'))
      else frag.append(part)
    }
    const last = frag.lastChild!
    this.point.insertNode(frag)
    this.point.setStartAfter(last)
    this.point.collapse(true)
    // The cursor follows the words when the editor has it.
    if (document.activeElement === this.el) {
      getSelection()?.removeAllRanges()
      getSelection()?.addRange(this.point.cloneRange())
    }
    this.el.dispatchEvent(new Event('input', { bubbles: true }))
  }

  interim(text: string) {
    this.unshow()
    if (!text) return
    this.span = document.createElement('span')
    this.span.className = 'dictate-interim'
    this.span.contentEditable = 'false'
    this.span.textContent = joinText(this.textBefore(), text)
    this.point.insertNode(this.span)
    this.point.setStartBefore(this.span)
    this.point.collapse(true)
  }

  done() {
    if (this.unshow()) this.el.dispatchEvent(new Event('input', { bubbles: true }))
  }

  private unshow(): boolean {
    if (!this.span) return false
    this.span.remove()
    this.span = null
    return true
  }

  /** textBefore is the text up to the place, with a line break when the
   * place starts a line (a Range's text has none between blocks). */
  private textBefore(): string {
    const r = document.createRange()
    r.setStart(this.el, 0)
    r.setEnd(this.point.startContainer, this.point.startOffset)
    const text = r.toString()
    const { startContainer: c, startOffset: o } = this.point
    const prev = c.nodeType === Node.TEXT_NODE ? (o > 0 ? null : c.previousSibling) : c.childNodes[o - 1] ?? null
    if (c.nodeType === Node.TEXT_NODE && o > 0) return text
    if (!prev) return text === '' ? '' : text + '\n'
    if (prev.nodeName === 'BR' || (prev instanceof HTMLElement && getComputedStyle(prev).display === 'block')) return text + '\n'
    return text
  }
}
