// The folder and the viewer agree on which files the general viewer can
// show. Asking the question must not load the viewer or any editor.
import { isPDF } from '../../modules/pdf'
import type { Item } from './fapi'
import { kindOf, TEXT_MAX } from './paths'

// Plain text can be shown at a larger size than Markdown and Typst.
export const PLAIN_TEXT_MAX = 10 * 1024 * 1024

// Web pages open working, with Source for their text. An end-to-end file
// can only be read here, never edited.
export function isPlainText(it: Item): boolean {
  const k = kindOf(it.mime, it.isDir)
  return (k === 'text' || k === 'code' || it.mime === 'text/csv') && !isPage(it) && !it.crypt && it.size <= PLAIN_TEXT_MAX
}

export function isPage(it: Item): boolean {
  return !it.isDir && !it.crypt && /\.(html?|xhtml)$/i.test(it.name)
}

// The general viewer also accepts unknown formats for download only.
// Those stay on Details when opened from Shared.
export function viewable(it: Item): boolean {
  const k = kindOf(it.mime, it.isDir)
  return k === 'image' || k === 'video' || k === 'audio' || (!it.isDir && isPDF(it.name, it.mime)) || isPage(it) || isPlainText(it) || ((k === 'text' || k === 'code' || it.mime === 'text/csv') && it.size <= TEXT_MAX)
}
