// A link's preview card from the message's own fields (Rich.tsx): drawn
// from what the sender's device read, nothing fetched from the page; a
// preview of anything but an https link is not drawn.
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { richOf } from '../store'
import Rich from './Rich'

describe('a link preview card', () => {
  it('draws the site, the title and the words, linking to the page', () => {
    const rich = richOf({ preview: { url: 'https://example.org/hike', title: 'Kinder Scout', text: 'The highest point', site: 'Example' } })
    const html = renderToStaticMarkup(<Rich room={1} rich={rich} />)
    expect(html).toContain('href="https://example.org/hike"')
    expect(html).toContain('rel="noopener noreferrer"')
    expect(html).toContain('>Example<')
    expect(html).toContain('>Kinder Scout<')
    expect(html).toContain('>The highest point<')
  })
  it('draws nothing for a preview of anything but https', () => {
    for (const url of ['javascript:alert(1)', 'http://example.org']) {
      expect(renderToStaticMarkup(<Rich room={1} rich={richOf({ preview: { url, title: 'x' } })} />)).toBe('')
    }
  })
})
