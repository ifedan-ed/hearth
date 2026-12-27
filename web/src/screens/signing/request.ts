// Sign and Request signatures for a PDF, from wherever it is shown: whether
// they are offered, and the way there.
import { currentBoot } from '../../lib/boot'
import { isPDF } from '../../modules/pdf'
import { can, P, type Item } from '../files/fapi'

// requests: this person sends signing requests at all (the server has the
// PDF engine; a guest sends none).
export const requests = () => !!currentBoot()?.pdf && currentBoot()?.user?.kind !== 'guest'

// signable: a PDF the server can read. Not one encrypted end to end.
const signable = (it: Item) => !!currentBoot()?.pdf && !it.isDir && !it.crypt && !it.virus && isPDF(it.name)

// addsBeside: a file one may only view is signed as a copy next to it. Not
// inside a share one may only view (only its top stands in one's own
// folder), nor one not added to one's files, nor by a guest, who has none.
const addsBeside = (it: Item) => !it.foreign || (!!it.mount && !it.notInMyFiles && currentBoot()?.user?.kind !== 'guest')

// maySign: over the file, or as a copy.
export const maySign = (it: Item) => signable(it) && (can(it, P.update) || addsBeside(it))

// mayRequest: others are asked to sign what one may share (the server holds
// to it, internal/signing Create).
export const mayRequest = (it: Item) => requests() && signable(it) && can(it, P.share)

// requestHref is Request signatures with the file chosen. Back, Send and
// Delete draft lead to where it was asked (lib/router.tsx, goBack).
export const requestHref = (file: number) => `/pdf/signing/new?file=${file}`
