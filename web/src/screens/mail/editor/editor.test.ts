// The editor's document against the message it is written as: HTML read
// in (a draft, a signature, our own output), steps the toolbar takes, and
// the signature's place. Runs Tiptap in jsdom.
import { afterEach, describe, expect, it } from 'vitest'
import { Editor, getSchema } from '@tiptap/core'
import { DOMParser as PMDOMParser } from '@tiptap/pm/model'
import { TextSelection } from '@tiptap/pm/state'
import { toEditorFragment } from '../core/html'
import { toMailHtml, toMailText, type DocNode } from '../core/mailhtml'
import { applyStyle, clearFormatting, indent, placeSignature } from './commands'
import { mailExtensions } from './schema'

const defaults = { font: 'sans', size: 11 }
let editors: Editor[] = []
afterEach(() => { editors.forEach((e) => e.destroy()); editors = [] })

/** An editor holding this HTML, read as the composer reads it. */
function make(html: string): Editor {
  // As the composer does: parsed with the schema, given as JSON (never a string).
  const exts = mailExtensions()
  const holder = document.createElement('div')
  holder.append(toEditorFragment(html))
  const content = PMDOMParser.fromSchema(getSchema(exts)).parse(holder).toJSON()
  const ed = new Editor({ element: document.createElement('div'), extensions: exts, content })
  editors.push(ed)
  return ed
}
const out = (ed: Editor) => toMailHtml(ed.getJSON() as DocNode, defaults)
const select = (ed: Editor, from: number, to: number) => ed.view.dispatch(ed.state.tr.setSelection(TextSelection.create(ed.state.doc, from, to)))

describe('the composer\'s editor', () => {
  it('reads its own message back as the same document', () => {
    const first = make('<p>Hi <b>there</b> <a href="https://x.org">link</a></p><ul><li>one</li></ul><table><tr><td>A</td><td>B</td></tr></table>')
    select(first, 1, 3)
    applyStyle(first, { font: 'georgia', size: 14, color: 'cc0000', highlight: 'ffff00' })
    first.chain().setTextSelection(1).updateAttributes('paragraph', { align: 'center' }).run()
    const html = out(first)
    expect(html).toContain('font-family:Georgia, serif;font-size:14pt;color:#cc0000;background-color:#ffff00')
    const again = make(html)
    expect(again.getJSON()).toEqual(first.getJSON())
  })
  it('shows styles as classes, never style attributes (the page refuses those)', () => {
    const ed = make('<p><span style="color:#cc0000;font-family:Georgia, serif">red</span></p><p style="text-align:right">r</p>')
    const dom = ed.view.dom.innerHTML
    expect(dom).toContain('class="mf-georgia mc-cc0000"')
    expect(dom).toContain('class="ma-right"')
    expect(dom).not.toContain('style=')
  })
  it('a colour off the palette is dropped, not guessed', () => {
    expect(out(make('<p><span style="color:#123456">x</span></p>'))).not.toContain('123456')
  })
  it('taking a style off leaves the others; all off removes the mark', () => {
    const ed = make('<p>word</p>')
    select(ed, 1, 5)
    applyStyle(ed, { color: '0000ff', size: 18 })
    applyStyle(ed, { color: null })
    expect(out(ed)).toContain('<span style="font-size:18pt">word</span>')
    applyStyle(ed, { size: null })
    expect(out(ed)).not.toContain('span')
  })
  it('clear formatting keeps links and the text', () => {
    const ed = make('<h1><b>Big</b> <a href="https://x.org">link</a></h1>')
    select(ed, 1, ed.state.doc.content.size - 1)
    clearFormatting(ed)
    expect(out(ed)).toContain('<p style="margin:0">Big <a href="https://x.org">link</a></p>')
  })
  it('indent: a paragraph\'s margin, a list item\'s level', () => {
    const ed = make('<p>para</p><ul><li>a</li><li>b</li></ul>')
    select(ed, 2, 2)
    indent(ed, 1)
    expect(out(ed)).toContain('margin-left:40px">para')
    const b = ed.state.doc.content.size - 3
    select(ed, b, b)
    indent(ed, 1)
    expect(out(ed)).toContain('<ul style="margin-top:0;margin-bottom:0"><li><p style="margin:0">a</p><ul style="margin-top:0;margin-bottom:0"><li>b</li></ul></li></ul>')
  })
  it('the signature goes above the quote or below it, and is swapped in place', () => {
    const reply = '<p></p><div class="hearth-quote"><p>On Monday, Ann wrote:</p><blockquote type="cite"><p>Hi</p></blockquote></div>'
    const ed = make(reply)
    placeSignature(ed, '<p>Dan</p>', 'above')
    let text = toMailText(ed.getJSON() as DocNode)
    expect(text.indexOf('Dan')).toBeLessThan(text.indexOf('wrote:'))
    placeSignature(ed, '<p><b>Sales</b></p>', 'below')
    text = toMailText(ed.getJSON() as DocNode)
    // Swapped where the old one was, not moved.
    expect(text).not.toContain('Dan')
    expect(text.indexOf('Sales')).toBeLessThan(text.indexOf('wrote:'))
    placeSignature(ed, null, 'above')
    expect(out(ed)).not.toContain('hearth-signature')
    const below = make(reply)
    placeSignature(below, '<p>Dan</p>', 'below')
    text = toMailText(below.getJSON() as DocNode)
    expect(text.indexOf('Dan')).toBeGreaterThan(text.indexOf('Hi'))
  })
  it('a picture keeps its size and a table keeps its cells', () => {
    const ed = make('<p><img src="blob:x/1" width="300" height="150" alt="p"></p><table><tr><td colspan="2">A</td></tr><tr><td>B</td><td>C</td></tr></table>')
    const html = out(ed)
    expect(html).toContain('width="300" height="150"')
    expect(html).toContain('colspan="2"')
  })
})
