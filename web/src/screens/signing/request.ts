// Sign and Request signatures for a PDF, from wherever it is shown: whether
// they are offered, and the way there.
import { currentBoot } from '../../lib/boot'
import { isPDF } from '../../modules/pdf'
import { can, P, type Item } from '../files/fapi'

// requests: this person sends signing requests at all (the server has the
// PDF engine; a guest sends none).
export const requests = () => !!currentBoot()?.pdf && currentBoot()?.user?.kind !== 'guest'

// maySign: a PDF the server can read is signed over the file, or as a copy
// where one may only view it. Not one encrypted end to end.
export const maySign = (it: Item) => !!currentBoot()?.pdf && !it.isDir && !it.crypt && !it.virus && isPDF(it.name)

// mayRequest: others are asked to sign what one may share (the server holds
// to it, internal/signing Create).
export const mayRequest = (it: Item) => requests() && maySign(it) && can(it, P.share)

// requestHref is Request signatures with the file chosen. Back, Send and
// Delete draft lead to where it was asked (lib/router.tsx, goBack).
export const requestHref = (file: number) => `/pdf/signing/new?file=${file}`
