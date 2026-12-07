// A picture in the composer's text, drawn with a handle at its corner to
// resize it. The size is written as the picture's width and height
// attributes (what Outlook honours; core/mailhtml.ts), never as a style,
// which the page's policy would refuse. Dragging changes the attribute on
// the shown picture at once and writes the document once, when the
// pointer lets go, so resizing is one step to undo.
import type { NodeView, ViewMutationRecord } from '@tiptap/pm/view'
import type { Node as PMNode } from '@tiptap/pm/model'
import type { NodeViewRendererProps } from '@tiptap/core'

/** The smallest a picture is made by dragging, in CSS pixels. */
const MIN_WIDTH = 24

export class PictureView implements NodeView {
  dom: HTMLElement
  private img: HTMLImageElement
  private node: PMNode

  constructor(private readonly props: NodeViewRendererProps) {
    this.node = props.node
    this.dom = document.createElement('span')
    this.dom.className = 'mail-pic'
    this.img = document.createElement('img')
    this.img.draggable = false
    this.set(this.node)
    const handle = document.createElement('span')
    handle.className = 'mail-pic-handle'
    handle.setAttribute('aria-hidden', 'true')
    handle.addEventListener('pointerdown', (e) => this.drag(e))
    this.dom.append(this.img, handle)
  }

  private set(node: PMNode) {
    const { src, alt, width, height } = node.attrs
    // A web picture (one in a quoted message) is never fetched here: the
    // page's policy refuses it, and fetching it would tell the sender the
    // message was answered. It is drawn as a frame of its size and goes
    // out in the answer as it came.
    const web = /^(?:https?:)?\/\//i.test(src ?? '')
    this.dom.classList.toggle('mail-pic-web', web)
    if (web) this.img.removeAttribute('src')
    else if (this.img.getAttribute('src') !== src) this.img.src = src ?? ''
    this.img.alt = alt ?? ''
    if (width) this.img.width = width
    else this.img.removeAttribute('width')
    if (height) this.img.height = height
    else this.img.removeAttribute('height')
  }

  /** Drag the corner: the width follows the pointer, the height keeps the shape. */
  private drag(e: PointerEvent) {
    e.preventDefault()
    e.stopPropagation()
    const handle = e.currentTarget as HTMLElement
    handle.setPointerCapture(e.pointerId)
    const startX = e.clientX
    const startW = this.img.getBoundingClientRect().width
    const ratio = (this.img.naturalHeight || this.img.height || 1) / (this.img.naturalWidth || this.img.width || 1)
    // Not wider than the text it sits in.
    const max = (this.props.view.dom as HTMLElement).clientWidth - 8
    let w = startW
    const move = (ev: PointerEvent) => {
      w = Math.round(Math.max(MIN_WIDTH, Math.min(max, startW + ev.clientX - startX)))
      this.img.width = w
      this.img.height = Math.round(w * ratio)
    }
    const up = () => {
      handle.removeEventListener('pointermove', move)
      handle.removeEventListener('pointerup', up)
      handle.removeEventListener('pointercancel', up)
      const pos = typeof this.props.getPos === 'function' ? this.props.getPos() : undefined
      if (pos === undefined || w === Math.round(startW)) return
      const { view } = this.props
      view.dispatch(view.state.tr.setNodeMarkup(pos, undefined, { ...this.node.attrs, width: w, height: Math.round(w * ratio) }))
    }
    handle.addEventListener('pointermove', move)
    handle.addEventListener('pointerup', up)
    handle.addEventListener('pointercancel', up)
  }

  update(node: PMNode) {
    if (node.type !== this.node.type) return false
    this.node = node
    this.set(node)
    return true
  }

  selectNode() { this.dom.classList.add('selected') }
  deselectNode() { this.dom.classList.remove('selected') }
  // The handle's own events and attribute changes are the view's, not edits.
  stopEvent(e: Event) { return (e.target as HTMLElement).classList?.contains('mail-pic-handle') ?? false }
  ignoreMutation(_m: ViewMutationRecord) { return true }
}
