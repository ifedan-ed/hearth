// What a comment box needs only while one writes: the formatting buttons
// with their keys and paste (ui/markdown/write) and dictation. A chunk of
// its own, fetched when a box first takes the focus, so that reading
// comments does not wait for it.
import type { RefObject } from 'react'
import { DictateButton } from '../dictate/Dictate'
import { FormatBar } from '../markdown/write/format'

export { attach, nextLine, put } from '../markdown/write/format'

export function Tools({ field }: { field: RefObject<HTMLTextAreaElement | null> }) {
  return <><FormatBar field={field} /><DictateButton target={field} /></>
}
