// A message's text: the shortcuts people type, links only for http,
// https and mailto:, and nothing a sender writes becoming markup.
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { MessageText, plainText } from './text'

const html = (t: string) => renderToStaticMarkup(<MessageText text={t} />)

describe('MessageText', () => {
  it('draws the shortcuts', () => {
    expect(html('**bold** *it* _it_ ~~gone~~ `code`')).toBe('<strong>bold</strong> <em>it</em> <em>it</em> <s>gone</s> <code>code</code>')
    expect(html('a\nb')).toBe('a<br/>b')
    expect(html('```\nx = 1\n```')).toBe('<pre><code>x = 1</code></pre>')
  })
  it('links http and https only, without the trailing stop', () => {
    expect(html('see https://example.org/a.')).toBe('see <a href="https://example.org/a" target="_blank" rel="noopener noreferrer">https://example.org/a</a>.')
    expect(html('javascript:alert(1)')).toBe('javascript:alert(1)')
  })
  it('links a whole mailto: link, for the composer', () => {
    const link = 'mailto:a@x.org,b@y.org?cc=c@z.org&subject=Caf%C3%A9%20%26%20more&body=1+1%0D%0A2'
    expect(html(`write ${link}.`)).toBe(`write <a href="${link.replace(/&/g, '&amp;')}" rel="noopener noreferrer">${link.replace(/&/g, '&amp;')}</a>.`)
  })
  it('gives a list line without the marks', () => {
    expect(plainText('Hi **Bold** _it_ ~~x~~ `c`\nnext')).toBe('Hi Bold it x c next')
  })
  it('never turns text into markup', () => {
    expect(html('<img src=x onerror=alert(1)>')).toBe('&lt;img src=x onerror=alert(1)&gt;')
  })
})
