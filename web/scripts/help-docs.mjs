// The manual inside the web app (the Help screen, web/src/screens/help):
// a Vite plugin that packs docs/manual at build time into modules the
// screen imports, so Help is the same Markdown the repository and the
// static site have, and costs the first page nothing.
//
//   virtual:hearth-help        the contents: each part's pages in order,
//                              and loaders for a page and a part's search
//   .../page/help-<part>-<slug> one page (the name is the chunk's:
//                              help-user-notes, never a bare "notes"
//                              beside the Notes screen's chunk): its title, its Markdown and its
//                              pictures as built asset addresses
//   .../search/help-search-<part> one part's sections as plain text
//
// Each page and each part's search is a chunk of its own, fetched when
// it is opened: a person who opens Help loads the contents and one page,
// and the admin part's chunks are never fetched for anyone else. The
// Markdown is drawn by Hearth's own renderer (web/src/ui/markdown), the
// one that keeps the page's Trusted Types policy: no HTML string is made.
import { existsSync } from 'node:fs'
import { dirname, join, normalize } from 'node:path'
import { images, manualRoot, readManual, sections } from './manual.mjs'

const ID = 'virtual:hearth-help'
const R = '\0' + ID

export function helpDocs() {
  let manual = null
  const read = () => (manual ??= readManual())
  const partOf = (id) => read().find((p) => p.id === id)
  return {
    name: 'hearth-help',
    resolveId(id) {
      if (id === ID || id.startsWith(ID + '/')) return '\0' + id
      return null
    },
    // A change to the manual while `npm run dev` runs reads it again.
    configureServer(server) {
      server.watcher.add(manualRoot)
      server.watcher.on('change', (f) => {
        if (f.startsWith(manualRoot)) manual = null
      })
    },
    load(id) {
      if (!id.startsWith(R)) return null
      const rest = id.slice(R.length)
      if (rest === '') return contents(read())
      const page = /^\/page\/help-(\w+)-([a-z0-9-]+)$/.exec(rest)
      if (page) {
        const [, part, slugName] = page
        const found = slugName === 'index' ? partOf(part)?.index : partOf(part)?.pages.find((p) => p.slug === slugName)
        if (!found || found.md === null) this.error(`hearth-help: no page ${part}/${slugName}`)
        this.addWatchFile(found.file)
        return pageModule(found)
      }
      const search = /^\/search\/help-search-(\w+)$/.exec(rest)
      if (search) {
        const part = partOf(search[1])
        return `export default ${JSON.stringify(part.pages.filter((p) => p.md !== null).flatMap((p) => sections(p.md).map((s) => ({ slug: p.slug, page: p.title, ...s }))))}`
      }
      return null
    },
  }
}

// contents is the screen's one eager import: titles and loaders only.
function contents(manual) {
  const loaders = []
  for (const part of manual) {
    for (const p of [part.index, ...part.pages]) {
      if (p.md === null) continue
      loaders.push(`${JSON.stringify(`${part.id}/${p.slug}`)}: () => import(${JSON.stringify(`${ID}/page/help-${part.id}-${p.slug}`)})`)
    }
  }
  const parts = manual.map((part) => ({
    id: part.id,
    title: part.title,
    pages: part.pages.filter((p) => p.md !== null).map((p) => ({ slug: p.slug, title: p.title })),
  }))
  return [
    `export const parts = ${JSON.stringify(parts)}`,
    `const pages = {${loaders.join(',')}}`,
    `export const loadPage = (part, slug) => (pages[part + '/' + slug] ? pages[part + '/' + slug]().then((m) => m.default) : Promise.resolve(null))`,
    `const searches = {${manual.map((p) => `${JSON.stringify(p.id)}: () => import(${JSON.stringify(`${ID}/search/help-search-${p.id}`)})`).join(',')}}`,
    `export const loadSearch = (part) => searches[part]().then((m) => m.default)`,
  ].join('\n')
}

// pageModule is one page: its pictures imported as assets (Vite hashes
// and emits them), keyed by the path the Markdown writes.
function pageModule(p) {
  const imports = []
  const map = []
  images(p.md).forEach((src, i) => {
    const file = normalize(join(dirname(p.file), src))
    // A missing picture shows its alt text; the docs check fails on it.
    if (!existsSync(file)) return
    imports.push(`import i${i} from ${JSON.stringify(file)}`)
    map.push(`${JSON.stringify(src)}: i${i}`)
  })
  return `${imports.join('\n')}\nexport default { title: ${JSON.stringify(p.title)}, md: ${JSON.stringify(p.md)}, images: {${map.join(',')}} }`
}
