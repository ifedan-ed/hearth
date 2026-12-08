// A press on the PDF's own form fields (widgets.ts).
import { describe, expect, it } from 'vitest'
import { onFormField } from './widgets'

// A page as pdf.js lays it out: the text layer, then the annotation
// layer with a tick box, a text field, a choice and a link.
function page() {
  const div = document.createElement('div')
  div.innerHTML = `<div class="page">
    <div class="textLayer"><span id="text">Yes</span></div>
    <div class="annotationLayer">
      <section class="buttonWidgetAnnotation checkBox" id="box"><input type="checkbox" id="tick"></section>
      <section class="textWidgetAnnotation"><input type="text" id="typed"></section>
      <section class="choiceWidgetAnnotation"><select id="choice"></select></section>
      <section class="linkAnnotation"><a id="link" href="#x">x</a></section>
    </div>
  </div>`
  document.body.replaceChildren(div)
  return (id: string) => document.getElementById(id)
}

describe('onFormField', () => {
  it('is true on a field\'s control and its section', () => {
    const el = page()
    for (const id of ['tick', 'box', 'typed', 'choice']) expect(onFormField(el(id)), id).toBe(true)
  })
  it('is false on text, links, the page and nothing', () => {
    const el = page()
    expect(onFormField(el('text'))).toBe(false)
    expect(onFormField(el('link'))).toBe(false)
    expect(onFormField(document.querySelector('.page'))).toBe(false)
    expect(onFormField(null)).toBe(false)
    expect(onFormField(window)).toBe(false)
  })
  it('is false for a section of that kind outside a form layer', () => {
    document.body.innerHTML = '<section class="buttonWidgetAnnotation"><input id="x"></section>'
    expect(onFormField(document.getElementById('x'))).toBe(false)
  })
})
