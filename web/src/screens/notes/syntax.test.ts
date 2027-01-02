// The editor holds the documents of the syntax specification as the
// server reads them (docs/notes-syntax/vectors): every vector's document
// goes into the editor's schema, through the co-editing state the browser
// keeps (Yjs, as @tiptap/y-tiptap maps it) and back out unchanged. If the
// editor dropped a node or an attribute here, a save would write the
// block anew (or lose a Markdown block), and the file would not stay as
// it was (docs/notes-v2.md, B3, P2).
import { describe, expect, it } from 'vitest'
import { getSchema } from '@tiptap/core'
import { Node as PMNode } from '@tiptap/pm/model'
import { prosemirrorJSONToYDoc, yDocToProsemirrorJSON, yXmlFragmentToProseMirrorRootNode } from '@tiptap/y-tiptap'
import { extensionsFor } from './extensions'
import { wikiTarget } from './links'

type J = { type: string; attrs?: Record<string, unknown>; content?: J[]; text?: string; marks?: { type: string; attrs?: Record<string, unknown> }[] }

// Every vector's expected document, read by the test runner (Vite's
// glob, so no file system code in the app's sources).
const files = import.meta.glob<J>('../../../../docs/notes-syntax/vectors/*.json', { eager: true, import: 'default' })
const vectors = Object.keys(files).sort()

// clean drops what the editor adds and no file holds: attributes left at
// their defaults (null, or a link's rel and target), so a document from
// the server and the same one back from the editor compare equal.
function clean(n: J): J {
  const out: J = { type: n.type }
  if (n.text !== undefined) out.text = n.text
  if (n.attrs) {
    const a: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(n.attrs)) if (v !== null && v !== undefined && v !== '') a[k] = v
    if (Object.keys(a).length) out.attrs = a
  }
  if (n.marks?.length) {
    out.marks = n.marks.map((m) => (m.type === 'link' ? { type: 'link', attrs: { href: m.attrs?.href } } : { type: m.type }))
      .sort((a, b) => a.type.localeCompare(b.type))
  }
  if (n.content?.length) out.content = n.content.map(clean)
  return out
}

const schema = getSchema(extensionsFor(null))

describe('the syntax vectors in the editor', () => {
  it('are there', () => expect(vectors.length).toBeGreaterThan(100))
  for (const name of vectors) {
    it(`keep ${name.split('/').pop()!.replace('.json', '')}`, () => {
      const json = files[name]
      const node = PMNode.fromJSON(schema, json)
      node.check()
      expect(clean(node.toJSON() as J)).toEqual(clean(json))
      const y = prosemirrorJSONToYDoc(schema, json, 'default')
      expect(clean(yDocToProsemirrorJSON(y, 'default') as J)).toEqual(clean(json))
      // Drawn from that state, as the page opens: a node the schema does
      // not take is deleted here, and that deletion saved.
      expect(clean(yXmlFragmentToProseMirrorRootNode(y.getXmlFragment('default'), schema).toJSON() as J)).toEqual(clean(json))
    })
  }
})

describe('wiki link targets', () => {
  it('read as the server reads them', () => {
    expect(wikiTarget('Page')).toBe('Page')
    expect(wikiTarget('Section/Page#Heading')).toBe('Section/Page')
    expect(wikiTarget('Page#^a1b2')).toBe('Page')
    expect(wikiTarget('a \\#hash page')).toBe('a #hash page')
    expect(wikiTarget(' spaced ')).toBe('spaced')
  })
})
