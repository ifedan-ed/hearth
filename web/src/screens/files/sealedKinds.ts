// How a file of an end-to-end folder (or link) opens in the browser. The
// server never learns its name or type, so both come from the sealed
// metadata: the name first, since a browser gives no type, or a wrong one
// (.ts is a video to it), to much of what is only text.
import { isPDF } from '../../modules/pdf'
import { isMarkdown, kindOf, TEXT_MAX } from './paths'
import { PLAIN_TEXT_MAX } from './viewerKinds'

export type SealedKind = 'image' | 'video' | 'audio' | 'pdf' | 'markdown' | 'text'

// WHOLE_MAX is the largest picture, PDF, sound or video opened whole, in
// the browser's memory. Sound and video usually play in parts instead
// (crypt/stream.ts), at any size.
export const WHOLE_MAX = 100 * 1024 * 1024

const TEXT = new RegExp('\\.(' + [
  'txt|text|log|csv|tsv|json|jsonc|json5|jsonl|ndjson|geojson|xml|yaml|yml|toml|ini|cfg|conf|config|properties|env|diff|patch|rst|adoc|tex|bib|typ|srt|vtt|ics|vcf',
  'html?|xhtml|css|scss|sass|less|js|mjs|cjs|jsx|ts|mts|cts|tsx|vue|svelte|py|rb|php|pl|lua|r|jl|go|rs|c|h|cc|cpp|cxx|hpp|cs|java|kt|kts|swift|scala|dart|ex|exs|erl|hs|clj|sql|graphql|proto',
  'sh|bash|zsh|fish|ps1|bat|cmd|tf|hcl|nix|gradle|cmake|mk',
].join('|') + ')$|^(\\.?(env|gitignore|gitattributes|editorconfig|dockerignore)|dockerfile|makefile|readme|licen[cs]e|caddyfile)$', 'i')

// sealedKind is the viewer for a file; null when it is only downloaded.
export function sealedKind(name: string, mime: string): SealedKind | null {
  if (isPDF(name, mime)) return 'pdf'
  if (isMarkdown(name)) return 'markdown'
  if (TEXT.test(name)) return 'text'
  const k = kindOf(mime)
  if (k === 'image' || k === 'video' || k === 'audio') return k
  return k === 'text' || k === 'code' || mime === 'text/csv' ? 'text' : null
}

// sealedLimit is the largest file of a kind that is opened whole. Markdown
// past its own limit is shown as plain text.
export const sealedLimit = (k: SealedKind) => (k === 'text' || k === 'markdown' ? PLAIN_TEXT_MAX : WHOLE_MAX)
export const drawsMarkdown = (k: SealedKind, size: number) => k === 'markdown' && size <= TEXT_MAX
