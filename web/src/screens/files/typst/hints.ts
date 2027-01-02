// The editor's help with Typst (docs/typst-v2.md, step 6): completion
// and hover documentation. typst.ts 0.7.0, the compiler in the browser,
// has none of typst's IDE functions, so the help comes from what Hearth
// knows itself:
//
//   - the library's names (functions, elements, types, modules) with the
//     first paragraph of their documentation and their parameters, read
//     from typst's own sources at the version Hearth runs
//     (completions.json, scripts/typst-docs/completions.mjs);
//   - the document's own labels (<intro>) after @ and in ref(<...>), and
//     the citation keys of the bibliographies Hearth keeps (Cite.tsx);
//   - the files of the document's folder inside strings ("img/" lists
//     what is in img).
//
// A chunk of its own, loaded after the editor is on screen: typing never
// waits for it.
import { autocompletion, type Completion, type CompletionContext, type CompletionResult } from '@codemirror/autocomplete'
import type { Extension } from '@codemirror/state'
import { hoverTooltip } from '@codemirror/view'
import names from './completions.json'

// scope: a name that does not stand at the top: 'math', known by itself
// inside $...$ only, or 'inner', a module's or an element's own (calc.pow).
type Entry = { name: string; scope?: string; kind: string; doc: string; params: { name: string; doc: string }[] }
const library = names as Entry[]
const byName = new Map(library.map((e) => [e.name, e]))

// Sources are what the screen knows beyond the library.
export type HintSources = {
  // keys: the citation keys of the folder's kept bibliographies.
  keys: () => Promise<string[]>
  // files: the names in a folder of the document's (path inside it).
  files: (dir: string) => Promise<{ name: string; dir: boolean }[]>
}

const kinds: Record<string, string> = { function: 'function', element: 'function', type: 'type', module: 'namespace' }

// The library's names as completions: after #, only what typst knows there.
const options = (list: Entry[]): Completion[] => list.map((e) => ({
  label: e.name, type: kinds[e.kind] ?? 'variable', info: e.doc, detail: e.kind,
  apply: e.kind === 'function' || e.kind === 'element' ? e.name + '(' : e.name,
}))
const topOptions = options(library.filter((e) => !e.scope))
const wordOptions = options(library.filter((e) => e.scope !== 'inner'))

// callAt finds the function whose argument list the position is in
// ("#heading(lev|" is in heading), when it is a library name.
function callAt(text: string): Entry | undefined {
  let depth = 0
  for (let i = text.length - 1; i >= 0 && i > text.length - 2000; i--) {
    const c = text[i]
    if (c === ')' || c === ']') depth++
    else if (c === '(' || c === '[') {
      if (depth === 0) {
        if (c === '[') return undefined
        const m = /([a-z][a-z0-9-]*(?:\.[a-z][a-z0-9-]*)*)$/.exec(text.slice(0, i))
        return m ? byName.get(m[1].split('.').pop()!) : undefined
      }
      depth--
    } else if (c === '\n' && depth === 0 && text[i - 1] === '\n') return undefined
  }
  return undefined
}

// inCode: the text goes on in code or maths, not in plain sentences, where
// the library's names are ordinary words.
function inCode(text: string): boolean {
  const para = text.slice(text.lastIndexOf('\n\n') + 1)
  const line = text.slice(text.lastIndexOf('\n') + 1)
  const count = (c: string) => para.split(c).length
  return !!callAt(text) || count('{') > count('}') || para.replaceAll('\\$', '').split('$').length % 2 === 0
    || /#(let|set|show|if|for|while|return|import|include|context)\b[^[\]]*$/.test(line)
}

// complete is the completion source (exported for its test).
export function complete(src: HintSources) {
  return async (ctx: CompletionContext): Promise<CompletionResult | null> => {
    const before = ctx.state.sliceDoc(Math.max(0, ctx.pos - 2000), ctx.pos)
    // A path in a string: the folder's files.
    const str = /"([^"\n]*)$/.exec(before)
    if (str && (before.length - str[0].length) >= 0 && /(image|read|include|bibliography|json|csv|yaml|toml|xml|cbor|plugin|import)\(?\s*"[^"\n]*$|#(include|import)\s+"[^"\n]*$/.test(before)) {
      const typed = str[1]
      const dir = typed.includes('/') ? typed.slice(0, typed.lastIndexOf('/')) : ''
      const list = await src.files(dir).catch(() => [])
      return {
        from: ctx.pos - (typed.length - (dir ? dir.length + 1 : 0)),
        options: list.filter((f) => !f.name.startsWith('.')).map((f) => ({ label: f.name + (f.dir ? '/' : ''), type: f.dir ? 'namespace' : 'text' })),
        validFor: /^[^"/\n]*$/,
      }
    }
    // A reference or citation: labels in the document, kept keys.
    const at = /@([\w:.-]*)$/.exec(before)
    if (at) {
      const doc = ctx.state.doc.toString()
      const labels = [...new Set([...doc.matchAll(/<([\w:.-]+)>/g)].map((m) => m[1]))]
      const keys = await src.keys().catch(() => [] as string[])
      return {
        from: ctx.pos - at[1].length,
        options: [...labels.map((l) => ({ label: l, type: 'variable', detail: 'label' })), ...keys.map((k) => ({ label: k, type: 'constant', detail: 'citation' }))],
        validFor: /^[\w:.-]*$/,
      }
    }
    // A named argument: the function's parameters.
    const call = callAt(before)
    const word = ctx.matchBefore(/[a-z][a-z0-9-]*/)
    if (call && /[(,]\s*[a-z-]*$/.test(before)) {
      return {
        from: word ? word.from : ctx.pos,
        options: call.params.map((p) => ({ label: p.name, type: 'property', info: p.doc, apply: p.name + ': ' })),
        validFor: /^[a-z-]*$/,
      }
    }
    // A name after # (markup) or in code.
    const hash = ctx.matchBefore(/#[a-z][a-z0-9-]*|#/)
    if (hash) return { from: hash.from + 1, options: topOptions, validFor: /^[a-z0-9-]*$/ }
    if (word && (ctx.explicit || word.to - word.from >= 2 && inCode(before)) && /[\s(=:,{]$|^$/.test(before.slice(0, word.from - ctx.pos + before.length).slice(-1))) {
      return { from: word.from, options: wordOptions, validFor: /^[a-z0-9-]*$/ }
    }
    return null
  }
}

// hover explains a library name under the pointer.
const hover = hoverTooltip((view, pos) => {
  const line = view.state.doc.lineAt(pos)
  const text = line.text
  let s = pos - line.from
  let e = s
  while (s > 0 && /[a-z0-9-]/.test(text[s - 1])) s--
  while (e < text.length && /[a-z0-9-]/.test(text[e])) e++
  const entry = byName.get(text.slice(s, e))
  if (!entry || s === e) return null
  return {
    pos: line.from + s, end: line.from + e, above: true,
    create() {
      const dom = document.createElement('div')
      dom.className = 'ty-hint'
      const head = document.createElement('strong')
      head.textContent = entry.name
      const kind = document.createElement('span')
      kind.className = 'ty-hint-kind'
      kind.textContent = entry.kind
      const body = document.createElement('p')
      body.textContent = entry.doc
      dom.append(head, kind, body)
      if (entry.params.length) {
        const ps = document.createElement('p')
        ps.className = 'ty-hint-params'
        ps.textContent = entry.params.map((p) => p.name).join(', ')
        dom.append(ps)
      }
      return { dom }
    },
  }
})

// hints is the extension: completion and hover.
export function hints(src: HintSources): Extension {
  return [autocompletion({ override: [complete(src)], icons: false }), hover]
}
