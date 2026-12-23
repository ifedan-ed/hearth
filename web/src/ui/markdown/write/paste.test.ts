// Formatted text from the clipboard as Markdown (paste.ts): what
// browsers, editors and office programs put there, and HTML that tries
// to run something.
import { describe, expect, it } from 'vitest'
import { fromHtml } from './paste'

describe('fromHtml', () => {
  it('writes inline formatting as marks', () => {
    expect(fromHtml('<p>A <b>bold</b>, <i>italic</i>, <s>gone</s> and <code>x = 1</code> word</p>')).toBe('A **bold**, *italic*, ~~gone~~ and `x = 1` word')
    expect(fromHtml('<strong>bold </strong>next')).toBe('**bold** next')
  })
  it('reads formatting written as styles, and a <b> that is not bold', () => {
    expect(fromHtml('<b style="font-weight:normal" id="docs-internal-guid-1"><span style="font-weight:700">Bold</span><span> and </span><span style="font-style:italic">italic</span></b>')).toBe('**Bold** and *italic*')
  })
  it('writes links, and leaves a bare address bare', () => {
    expect(fromHtml('<p>See <a href="https://x.org/a">the page</a> or <a href="https://x.org/b">https://x.org/b</a>, <a href="javascript:alert(1)">not this</a></p>')).toBe('See [the page](https://x.org/a) or https://x.org/b, not this')
  })
  it('writes headings, lists, quotes, code and rules as blocks', () => {
    expect(fromHtml('<h2>Plan</h2><p>First</p><ul><li>one</li><li>two<ul><li>inner</li></ul></li></ul><ol><li>a</li><li>b</li></ol><blockquote><p>said</p><p>twice</p></blockquote><pre><code>x = 1\n  y</code></pre><hr><p>end</p>'))
      .toBe('## Plan\n\nFirst\n\n- one\n- two\n  - inner\n\n1. a\n2. b\n\n> said\n> \n> twice\n\n```\nx = 1\n  y\n```\n\n---\n\nend')
  })
  it('writes a table with its head', () => {
    expect(fromHtml('<table><tr><th>Name</th><th>Qty</th></tr><tr><td>a|b</td><td><b>2</b></td></tr></table>')).toBe('| Name | Qty |\n| --- | --- |\n| a\\|b | **2** |')
  })
  it('keeps characters that would read as marks', () => {
    expect(fromHtml('<p><b>x</b> 2*3 snake_case _edge_ `tick`</p><p># not a heading</p><p>1. not a list</p>')).toBe('**x** 2\\*3 snake_case \\_edge\\_ \\`tick\\`\n\n\\# not a heading\n\n1\\. not a list')
  })
  it('keeps a path as it reads, and escapes a backslash only where it would be a mark', () => {
    expect(fromHtml('<p><b>x</b> C:\\temp and \\*</p>')).toBe('**x** C:\\temp and \\\\\\*')
  })
  it('gives nothing when there is no formatting, so the plain text is pasted', () => {
    expect(fromHtml('<meta charset="utf-8"><span style="color: rgb(0,0,0)">just words</span>')).toBeNull()
    expect(fromHtml('<div>line one</div><div>line two</div>')).toBeNull()
    expect(fromHtml('')).toBeNull()
  })
  it('takes nothing that could run or load', () => {
    const out = fromHtml('<p><b>ok</b><script>alert(1)</script><img src="https://tracker.example/p.gif" onerror="alert(1)"><style>p{}</style><iframe src="https://evil.example"></iframe></p>')
    expect(out).toBe('**ok**')
  })
})
