// Citation formatting: citeproc-js (the processor Zotero and Mendeley use)
// with the Citation Style Language's own styles and locales, bundled in
// web/public/csl (scripts/csl-styles.mjs). Hearth formats in the browser:
// the Office editor's Citations tab asks this page (screens/office/
// bridge.ts), Notes and Spaces call it directly, so every place formats a
// citation the same way. Measured: a 100-item bibliography in 150 to 550 ms
// (APA the slowest), citations again in 20 to 60 ms; a JavaScript engine on
// the server would be 10 to 20 times slower (decisions.md, "References:
// citations in documents").
//
// citeproc-js and the style files load only when something is first
// formatted, never on the first page.
import type { CSL } from '../../screens/references/rapi'
import { htmlRuns, type Para } from './runs'

/** One cited item: its key (what makes it the same paper everywhere,
 * its URI), its CSL record, and the cite's own details. */
export type CiteItem = {
  key: string
  itemData: CSL
  locator?: string
  label?: string
  prefix?: string
  suffix?: string
  'suppress-author'?: boolean
  'author-only'?: boolean
}

/** A citation: one or more items cited together, with its own id. */
export type Cluster = { citationID: string; citationItems: CiteItem[] }

export type Formatted = {
  /** In the order given: each citation as HTML, plain text and paragraphs. */
  citations: { html: string; plain: string; paragraphs: Para[] }[]
  /** The bibliography, when asked for and the style has one. */
  bibliography: { html: string; plain: string; paragraphs: Para[] } | null
  hasBibliography: boolean
  kind: StyleKind
}

export type StyleKind = 'numeric' | 'author-date' | 'note'
export type StyleInfo = { id: string; file: string; title: string; kind: StyleKind; parent?: string }

const BASE = '/csl/'

// Every document needs a style, but only old documents need the
// renamed-style table. A transient failure must leave Refresh usable.
let indexP: Promise<StyleInfo[]> | undefined
let aliasesP: Promise<Record<string, string>> | undefined

async function styleList<T>(name: string): Promise<T> {
  const r = await fetch(BASE + 'styles/' + name + '.json')
  if (!r.ok) throw new Error('Could not load citation styles. Try Refresh.')
  return r.json()
}

/** styles lists the bundled styles (title, kind, id). */
export function styles(): Promise<StyleInfo[]> {
  indexP ??= styleList<StyleInfo[]>('index').catch((err) => {
    indexP = undefined
    throw err
  })
  return indexP
}

function aliases(): Promise<Record<string, string>> {
  aliasesP ??= styleList<Record<string, string>>('renamed').catch((err) => {
    aliasesP = undefined
    throw err
  })
  return aliasesP
}

/** resolveStyle finds a style by its id, also by an old id the CSL
 * repository renamed (Zotero documents from before 2024 name Vancouver
 * http://www.zotero.org/styles/vancouver). */
export async function resolveStyle(id: string): Promise<StyleInfo | null> {
  const available = await styles()
  const found = available.find((s) => s.id === id)
  if (found) return found
  const short = id.replace(/^https?:\/\/www\.zotero\.org\/styles\//, '')
  const to = (await aliases())[short]
  return to ? available.find((s) => s.id === 'http://www.zotero.org/styles/' + to) ?? null : null
}

type CiteprocEngine = {
  updateItems(ids: string[]): void
  rebuildProcessorState(citations: unknown[], mode: string): [string, number, string][]
  makeBibliography(): false | [{ hangingindent?: number; 'second-field-align'?: string | false; maxoffset?: number; entryspacing?: number; linespacing?: number }, string[]]
  opt: { xclass: string }
}

let citeprocP: Promise<{ Engine: new (sys: unknown, style: string, lang?: string) => CiteprocEngine }> | null = null
function citeproc() {
  citeprocP ??= import('citeproc').then((m) => (m as unknown as { default: { Engine: new (sys: unknown, style: string, lang?: string) => CiteprocEngine } }).default ?? m).catch((err) => {
    citeprocP = null
    throw err
  })
  return citeprocP
}

const xmlCache = new Map<string, Promise<string>>()
function text(path: string) {
  let p = xmlCache.get(path)
  if (!p) {
    p = fetch(BASE + path).then((r) => {
      if (!r.ok) throw new Error('A citation style file is missing: ' + path)
      return r.text()
    })
    p.catch(() => xmlCache.delete(path))
    xmlCache.set(path, p)
  }
  return p
}

const LOCALES = ['en-US', 'en-GB', 'fr-FR', 'de-DE', 'es-ES', 'pt-PT']

/** An engine per style, with the items it was last given: citeproc keeps
 * its parsed style and locale, so a refresh only re-formats. */
type Live = { engine: CiteprocEngine; items: Map<string, CSL>; kind: StyleKind }
const engines = new Map<string, Promise<Live>>()

/** styleRules reads a journal's own language and its parent's rules. */
async function styleRules(id: string, custom?: string): Promise<{ xml: string; kind: StyleKind }> {
  if (custom) {
    const kind = /citation-format="note"/.test(custom) ? 'note' : /citation-format="numeric"/.test(custom) ? 'numeric' : 'author-date'
    return { xml: custom, kind }
  }
  const info = await resolveStyle(id)
  if (!info) throw new Error('This citation style is not available in Hearth.')
  if (!info.parent) return { xml: await text('styles/' + info.file), kind: info.kind }
  const parent = await resolveStyle(info.parent)
  if (!parent) throw new Error('This citation style is not available in Hearth.')
  const [child, rules] = await Promise.all([text('styles/' + info.file), text('styles/' + parent.file)])
  const lang = /default-locale="([^"]+)"/.exec(child)?.[1]
  const xml = lang ? rules.replace(/<style\b/, `<style default-locale="${lang}"`).replace(/(<style\b[^>]*?) default-locale="[^"]*"([^>]*default-locale=)/, '$1$2') : rules
  return { xml, kind: info.kind }
}

async function engineFor(styleID: string, custom?: string): Promise<Live> {
  const key = custom ? 'custom:' + styleID : styleID
  let p = engines.get(key)
  if (!p) {
    p = (async () => {
      // The English fallback and the processor are needed for every
      // style. Neither needs to wait for the other or the style files.
      const [{ xml, kind }, english, { Engine }] = await Promise.all([
        styleRules(styleID, custom), text('locales/locales-en-US.xml'), citeproc(),
      ])
      const lang = /default-locale="([^"]+)"/.exec(xml)?.[1]
      const locales = new Map([['en-US', english]])
      if (lang && lang !== 'en-US' && LOCALES.includes(lang)) locales.set(lang, await text(`locales/locales-${lang}.xml`))
      const items = new Map<string, CSL>()
      const sys = {
        retrieveLocale: (l: string) => locales.get(l) ?? locales.get('en-US'),
        retrieveItem: (id: string) => items.get(id),
      }
      return { engine: new Engine(sys, xml, lang && LOCALES.includes(lang) ? lang : 'en-US'), items, kind }
    })()
    p.catch(() => engines.delete(key))
    engines.set(key, p)
  }
  return p
}

/**
 * format formats a document's citations in their order, and its
 * bibliography when asked: citation numbers, "et al." and "2019a" are
 * worked out across all of them, as a style requires.
 */
export async function format(styleID: string, clusters: Cluster[], bibliography: boolean, custom?: string): Promise<Formatted> {
  const live = await engineFor(styleID, custom)
  live.items.clear()
  for (const c of clusters) {
    for (const ci of c.citationItems) live.items.set(ci.key, { ...ci.itemData, id: ci.key } as CSL)
  }
  live.engine.updateItems([...live.items.keys()])
  const input = clusters.map((c) => ({
    citationID: c.citationID,
    properties: { noteIndex: 0 },
    citationItems: c.citationItems.map((ci) => {
      const { key, itemData: _, ...rest } = ci
      return { ...rest, id: key }
    }),
  }))
  const out = live.engine.rebuildProcessorState(input, 'html')
  const byID = new Map(out.map(([id, , html]) => [id, html]))
  const citations = clusters.map((c) => {
    const html = byID.get(c.citationID) ?? ''
    const runs = htmlRuns(html)
    return { html, plain: runs.plain, paragraphs: runs.paragraphs }
  })
  let bib: Formatted['bibliography'] = null
  let has = false
  const made = live.engine.makeBibliography()
  if (made) {
    has = true
    if (bibliography) {
      const [params, entries] = made
      const html = entries.join('')
      const runs = htmlRuns(html, {
        hanging: !!params.hangingindent,
        secondFieldAlign: !!params['second-field-align'],
        maxOffset: params.maxoffset ?? 0,
      })
      bib = { html, plain: runs.plain, paragraphs: runs.paragraphs }
    }
  }
  return { citations, bibliography: bib, hasBibliography: has, kind: live.kind }
}
