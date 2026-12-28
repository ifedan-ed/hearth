// Access that ends while a document is open (internal/office ended.go): the
// server says so, the editor closes, and what was typed before is kept.
import { sendChanges } from './closing'

// Ended is the server's word; view: the document can still be read.
export type Ended = { file: number; view: boolean }

export const VIEW_ONLY = 'You can now only view this document'

// WAIT_MS: the server has the engine let go of the person after two seconds.
const WAIT_MS = 2000

/** lastWords has the editor send what it still holds; it takes no typing
 * meanwhile. */
export const lastWords = () => Promise.race([sendChanges(), new Promise((r) => setTimeout(r, WAIT_MS))])
