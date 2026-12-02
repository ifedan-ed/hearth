import { describe, expect, it } from 'vitest'
import { toMailHtml, toMailText, type DocNode } from './mailhtml'

const t = (text: string, marks: DocNode['marks'] = []): DocNode => ({ type: 'text', text, marks })
const p = (...content: DocNode[]): DocNode => ({ type: 'paragraph', content })
const doc = (...content: DocNode[]): DocNode => ({ type: 'doc', content })
const defaults = { font: 'georgia', size: 12 }

describe('the message HTML', () => {
  it('wraps the body in the default font and writes paragraphs with no margin', () => {
    const html = toMailHtml(doc(p(t('Hello')), p()), defaults)
    expect(html).toBe('<div style="font-family:Georgia, serif;font-size:12pt"><p style="margin:0">Hello</p><p style="margin:0"><br></p></div>')
  })
  it('writes marks as plain tags and the style mark as one inline style', () => {
    const html = toMailHtml(doc(p(t('A', [{ type: 'bold' }, { type: 'italic' }, { type: 'mailStyle', attrs: { font: 'verdana', size: 14, color: 'cc0000', highlight: 'ffff00' } }]))), defaults)
    expect(html).toContain('<b><i><span style="font-family:Verdana, Geneva, sans-serif;font-size:14pt;color:#cc0000;background-color:#ffff00">A</span></i></b>')
  })
  it('leaves out values that are not on the lists', () => {
    const html = toMailHtml(doc(p(t('A', [{ type: 'mailStyle', attrs: { font: 'evil;x', size: 13, color: 'red', highlight: null } }]))), defaults)
    expect(html).toContain('>A</p>')
    expect(html).not.toContain('span')
  })
  it('escapes text and attributes', () => {
    const html = toMailHtml(doc(p(t('<b>&"', [{ type: 'link', attrs: { href: 'https://x.org/?a="1"&b' } }]))), defaults)
    expect(html).toContain('<a href="https://x.org/?a=&quot;1&quot;&amp;b">&lt;b&gt;&amp;&quot;</a>')
  })
  it('keeps one link around runs of different styles, and drops unsafe links', () => {
    const link = { type: 'link', attrs: { href: 'https://x.org' } }
    const html = toMailHtml(doc(p(t('a ', [link]), t('b', [link, { type: 'bold' }]), t(' c'))), defaults)
    expect(html).toContain('<a href="https://x.org">a <b>b</b></a> c')
    expect(toMailHtml(doc(p(t('x', [{ type: 'link', attrs: { href: 'javascript:alert(1)' } }]))), defaults)).not.toContain('href')
  })
  it('alignment and indent as styles; headings with their sizes', () => {
    const html = toMailHtml(doc({ type: 'paragraph', attrs: { align: 'center', indent: 2 }, content: [t('x')] }, { type: 'heading', attrs: { level: 2, align: 'right' }, content: [t('H')] }), defaults)
    expect(html).toContain('<p style="margin:0;text-align:center;margin-left:80px">x</p>')
    expect(html).toContain('<h2 style="margin:12px 0 6px;font-size:16pt;font-weight:bold;text-align:right">H</h2>')
  })
  it('tables carry attributes for Outlook and the font on every cell', () => {
    const cell = (s: string, type = 'tableCell'): DocNode => ({ type, attrs: { colspan: 1, rowspan: 1 }, content: [p(t(s))] })
    const html = toMailHtml(doc({ type: 'table', content: [{ type: 'tableRow', content: [cell('A', 'tableHeader'), cell('B')] }] }), defaults)
    expect(html).toContain('<table border="1" cellpadding="6" cellspacing="0" style="border-collapse:collapse')
    expect(html).toContain('<th style="border:1px solid #c8c8c8;padding:4px 8px;vertical-align:top;font-family:Georgia, serif;font-size:12pt;font-weight:bold')
    expect(html).toContain('<td style="border:1px solid #c8c8c8;padding:4px 8px;vertical-align:top;font-family:Georgia, serif;font-size:12pt"><p style="margin:0">B</p></td>')
  })
  it('pictures carry width and height attributes', () => {
    const html = toMailHtml(doc(p({ type: 'image', attrs: { src: 'blob:x/1', alt: 'Plan', width: 320.4, height: 180 } })), defaults)
    expect(html).toContain('<img src="blob:x/1" alt="Plan" width="320" height="180" border="0" style="max-width:100%;height:auto;vertical-align:bottom">')
  })
  it('a picture made a link keeps its link, in the HTML and in the text', () => {
    // The editor puts the link mark on a selected picture (Ctrl+K with the
    // picture chosen); the sent message once dropped it.
    const link = { type: 'link', attrs: { href: 'https://example.org/plans' } }
    const d = doc(p({ type: 'image', attrs: { src: 'x', alt: 'Plan' }, marks: [link] }, t(' see', [link])))
    expect(toMailHtml(d, defaults)).toContain('<a href="https://example.org/plans"><img src="x" alt="Plan" border="0" style="max-width:100%;vertical-align:bottom"> see</a>')
    expect(toMailText(d)).toBe('[image: Plan] see <https://example.org/plans>')
  })
  it('lists write one-paragraph items bare, and the quote as a citation', () => {
    const li = (s: string): DocNode => ({ type: 'listItem', content: [p(t(s))] })
    expect(toMailHtml(doc({ type: 'orderedList', attrs: { start: 3 }, content: [li('a')] }), defaults)).toContain('<ol start="3" style="margin-top:0;margin-bottom:0"><li>a</li></ol>')
    const q = toMailHtml(doc({ type: 'quoted', content: [p(t('On Monday, Ann wrote:')), { type: 'blockquote', content: [p(t('Hi'))] }] }), defaults)
    expect(q).toContain('<div class="hearth-quote">')
    expect(q).toContain('<blockquote type="cite"')
    expect(toMailHtml(doc({ type: 'blockquote', content: [p(t('Hi'))] }), defaults)).not.toContain('type="cite"')
  })
  it('falls back to Sans Serif 11 for a setting that is no longer a choice', () => {
    expect(toMailHtml(doc(p(t('x'))), { font: 'gone', size: 7 })).toContain('font-family:Arial, Helvetica, sans-serif;font-size:11pt')
  })
})

describe('the plain-text alternative', () => {
  it('lists, quotes, links, tables, pictures and the signature delimiter', () => {
    const li = (s: string): DocNode => ({ type: 'listItem', content: [p(t(s))] })
    const text = toMailText(doc(
      p(t('Hello '), t('space', [{ type: 'link', attrs: { href: 'https://x.org' } }]), t(' and '), t('https://y.org', [{ type: 'link', attrs: { href: 'https://y.org' } }])),
      p(),
      { type: 'bulletList', content: [li('one'), { type: 'listItem', content: [p(t('two')), { type: 'orderedList', content: [li('deep')] }] }] },
      { type: 'table', content: [{ type: 'tableRow', content: [{ type: 'tableCell', content: [p(t('A'))] }, { type: 'tableCell', content: [p(t('B'))] }] }] },
      p({ type: 'image', attrs: { src: 'x', alt: 'Plan' } }),
      { type: 'signature', content: [p(t('Dan'))] },
      { type: 'quoted', content: [p(t('On Monday, Ann wrote:')), { type: 'blockquote', content: [p(t('Hi')), p(t('there'))] }] },
    ))
    expect(text).toBe([
      'Hello space <https://x.org> and https://y.org', '',
      '- one', '- two', '  1. deep',
      'A | B',
      '[image: Plan]',
      '-- ', 'Dan',
      'On Monday, Ann wrote:', '> Hi', '> there',
    ].join('\n'))
  })
})
